package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fabianferno/cyberdeck/hub/agents"
	"github.com/fabianferno/cyberdeck/hub/audit"
	"github.com/fabianferno/cyberdeck/hub/proto"
)

func startAgentsServer(t *testing.T) (string, *syncBuffer) {
	t.Helper()
	d := &agents.Demo{Start: 20 * time.Millisecond, Every: time.Hour, Tick: 50 * time.Millisecond}
	m := agents.NewManager(d)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go m.Run(ctx)
	sink := &syncBuffer{}
	addr := startServer(t, func(c *Config) {
		c.Agents = m
		c.Audit = audit.New(sink)
	})
	return addr, sink
}

// agentsView mimics the PSP's agents client.
type agentsView struct {
	agents    map[uint8]proto.AgentEntry
	approvals map[uint16]proto.ApprovalReq
	done      map[uint16]uint8
	notes     []string
	detail    *proto.ScreenFull
}

func (v *agentsView) step(t *testing.T, c *client) {
	t.Helper()
	c.raw.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, p := c.next()
	switch m := p.(type) {
	case proto.AgentList:
		for _, a := range m.Agents {
			v.agents[a.ID] = a
		}
	case proto.AgentUpdate:
		v.agents[m.ID] = m.AgentEntry
	case proto.ApprovalReq:
		v.approvals[m.ID] = m
	case proto.ApprovalDone:
		delete(v.approvals, m.ID)
		v.done[m.ID] = m.Outcome
	case proto.Notify:
		v.notes = append(v.notes, m.Text)
	case proto.ScreenFull:
		v.detail = &m
	default:
		t.Fatalf("unexpected %#v", p)
	}
}

func (v *agentsView) until(t *testing.T, c *client, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		v.step(t, c)
	}
}

func newAgentsView() *agentsView {
	return &agentsView{agents: map[uint8]proto.AgentEntry{}, approvals: map[uint16]proto.ApprovalReq{}, done: map[uint16]uint8{}}
}

func TestAgentsChannelListApproveSnoozeDetailCommand(t *testing.T) {
	addr, sink := startAgentsServer(t)
	c := dial(t, addr)
	c.send(2, proto.Open{Kind: proto.KindAgents})
	v := newAgentsView()
	v.until(t, c, "the agent list and two approvals", func() bool { return len(v.agents) == 5 && len(v.approvals) == 2 })
	if v.agents[1].Name != "qm" || v.agents[4].State != proto.StateFail {
		t.Errorf("agents %+v", v.agents)
	}
	var prod, other proto.ApprovalReq
	for _, a := range v.approvals {
		if a.Prod {
			prod = a
		} else {
			other = a
		}
	}
	if prod.Title != "Run migration on prod-db?" || len(prod.KV) != 4 || other.ID == 0 {
		t.Fatalf("approvals %+v", v.approvals)
	}

	// Approve the production one, with a note.
	c.send(2, proto.ApprovalResp{ID: prod.ID, Decision: proto.DecisionApprove, Note: "go"})
	v.until(t, c, "APPROVAL_DONE approved", func() bool { _, ok := v.done[prod.ID]; return ok })
	if v.done[prod.ID] != proto.OutcomeApproved {
		t.Errorf("outcome %d", v.done[prod.ID])
	}
	v.until(t, c, "deploy done", func() bool { return v.agents[3].State == proto.StateDone })

	// Snooze the other.
	c.send(2, proto.ApprovalResp{ID: other.ID, Decision: proto.DecisionSnooze})
	v.until(t, c, "APPROVAL_DONE snoozed", func() bool { _, ok := v.done[other.ID]; return ok })
	if v.done[other.ID] != proto.OutcomeSnoozed {
		t.Errorf("snooze outcome %d", v.done[other.ID])
	}

	// Detail for an agent arrives as a SCREEN_FULL on the agents channel.
	c.send(2, proto.DetailReq{What: proto.DetailAgent, ID: 1})
	v.until(t, c, "detail", func() bool { return v.detail != nil })
	if v.detail.Cols != 60 || !strings.HasPrefix(string(cellText(v.detail.Cells[:60])), "qm") {
		t.Errorf("detail %dx%d %q", v.detail.Cols, v.detail.Rows, cellText(v.detail.Cells[:60]))
	}

	// A command reaches the adapter and is acknowledged.
	c.send(2, proto.AgentCmd{Agent: 4, Cmd: "restart"})
	v.until(t, c, "scraper restarting", func() bool { return v.agents[4].State == proto.StateRun })

	// Unknown approval: an error NOTIFY, connection stays up.
	c.send(2, proto.ApprovalResp{ID: 999, Decision: proto.DecisionDeny})
	v.until(t, c, "error notice", func() bool {
		return len(v.notes) > 0 && strings.HasPrefix(v.notes[len(v.notes)-1], "approval:")
	})

	var got []string
	for _, e := range sink.events(t) {
		got = append(got, e.Action)
	}
	want := "agent.approve agent.snooze agent.cmd agent.deny"
	if strings.Join(got, " ") != want {
		t.Errorf("audit %v, want %s", got, want)
	}
}

func cellText(cells []proto.Cell) []byte {
	b := make([]byte, len(cells))
	for i, c := range cells {
		b[i] = c.Ch
	}
	return b
}

func TestAgentsNeedConfigAndOpenChannel(t *testing.T) {
	c := dial(t, startServer(t, nil))
	c.send(2, proto.Open{Kind: proto.KindAgents})
	if _, p := c.next(); p.(proto.Notify).Level != proto.LevelErr {
		t.Fatalf("got %#v", p)
	}
	addr, _ := startAgentsServer(t)
	c2 := dial(t, addr)
	c2.send(2, proto.ApprovalResp{ID: 1, Decision: proto.DecisionApprove})
	if _, p := c2.next(); p.(proto.Notify).Level != proto.LevelErr {
		t.Fatalf("decision on an unopened channel: %#v", p)
	}
}

func TestWrapText(t *testing.T) {
	got := wrapText("aaa bbb ccc\n\nddddddddddddd", 8)
	want := []string{"aaa bbb", "ccc", "", "dddddddd", "ddddd"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q", got)
	}
}
