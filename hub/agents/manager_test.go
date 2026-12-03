package agents

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

// fake records what the manager asks of it.
type fake struct {
	mu       sync.Mutex
	resolved []string
	commands []string
	fail     bool
}

func (f *fake) Name() string                          { return "fake" }
func (f *fake) Run(ctx context.Context, s Sink) error { <-ctx.Done(); return nil }
func (f *fake) Resolve(_ context.Context, key string, approve bool, note string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("agent unreachable")
	}
	f.resolved = append(f.resolved, key+":"+map[bool]string{true: "yes", false: "no"}[approve]+":"+note)
	return nil
}
func (f *fake) Command(_ context.Context, agent, cmd string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, agent+":"+cmd)
	return nil
}
func (f *fake) Detail(_ context.Context, agent string) (string, error) {
	return "detail of " + agent, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTest() (*Manager, *fake, Sink, *clock) {
	f := &fake{}
	m := NewManager(f)
	c := &clock{time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	m.now = c.now
	return m, f, &sink{m, "fake"}, c
}

func TestAgentsGetStableIDsAndFittedText(t *testing.T) {
	m, _, s, _ := newTest()
	s.Agent("a", "alpha", Run, "ok")
	s.Agent("b", "a-very-long-agent-name", Fail, strings.Repeat("x", 60)+" → done")
	s.Agent("a", "alpha", Idle, "resting")
	snap := m.Snapshot()
	if len(snap.Agents) != 2 || snap.Agents[0].ID != 1 || snap.Agents[1].ID != 2 {
		t.Fatalf("agents %+v", snap.Agents)
	}
	if snap.Agents[0].State != uint8(Idle) || snap.Agents[0].Summary != "resting" {
		t.Errorf("update not applied: %+v", snap.Agents[0])
	}
	b := snap.Agents[1]
	if len(b.Name) != proto.MaxAgentName || b.Name[len(b.Name)-1] != 0xA3 || len(b.Summary) != proto.MaxAgentSummary {
		t.Errorf("not truncated with an ellipsis: %q / %q", b.Name, b.Summary)
	}
	// Every snapshot must encode: the codec enforces the same limits.
	if _, err := proto.Append(nil, 2, proto.AgentList{Agents: snap.Agents}); err != nil {
		t.Error(err)
	}
}

func TestAgentLimit(t *testing.T) {
	m, _, s, _ := newTest()
	for i := 0; i < proto.MaxAgents+5; i++ {
		s.Agent(string(rune('A'+i)), "x", Run, "")
	}
	if n := len(m.Snapshot().Agents); n != proto.MaxAgents {
		t.Errorf("%d agents, want the cap %d", n, proto.MaxAgents)
	}
}

func TestApprovalLifecycle(t *testing.T) {
	m, f, s, _ := newTest()
	ctx := context.Background()
	s.Agent("deploy", "deploy", Wait, "")
	s.Approve(Approval{Key: "k1", Agent: "deploy", Title: "Go?", Prod: true,
		Lines: []KV{{"A", "1"}, {"B", "2"}, {"C", "3"}, {"D", "4"}, {"E", "5"}}})
	s.Approve(Approval{Key: "k2", Agent: "nobody", Title: "Other?"})
	snap := m.Snapshot()
	if len(snap.Approvals) != 2 {
		t.Fatalf("approvals %+v", snap.Approvals)
	}
	a1, a2 := snap.Approvals[0], snap.Approvals[1]
	if a1.ID != 1 || a1.Agent != 1 || !a1.Prod || len(a1.KV) != proto.MaxApprovalKV || a2.Agent != 0 {
		t.Errorf("approvals %+v %+v", a1, a2)
	}
	if err := m.Resolve(ctx, a1.ID, proto.DecisionApprove, "ship it"); err != nil {
		t.Fatal(err)
	}
	if err := m.Resolve(ctx, a2.ID, proto.DecisionDeny, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.resolved, ",") != "k1:yes:ship it,k2:no:" {
		t.Errorf("adapter saw %v", f.resolved)
	}
	if m.Outcome(a1.ID) != proto.OutcomeApproved || m.Outcome(a2.ID) != proto.OutcomeDenied {
		t.Error("outcomes not recorded")
	}
	if len(m.Snapshot().Approvals) != 0 {
		t.Error("resolved approvals still pending")
	}
	if err := m.Resolve(ctx, a1.ID, proto.DecisionApprove, ""); !errors.Is(err, ErrUnknownApproval) {
		t.Errorf("second resolve: %v", err)
	}
}

func TestFailedResolveKeepsTheApproval(t *testing.T) {
	m, f, s, _ := newTest()
	f.fail = true
	s.Approve(Approval{Key: "k", Title: "Go?"})
	if err := m.Resolve(context.Background(), 1, proto.DecisionApprove, ""); err == nil {
		t.Fatal("adapter error swallowed")
	}
	if len(m.Snapshot().Approvals) != 1 {
		t.Error("approval dropped although the agent never got the decision")
	}
}

func TestSnoozeHidesThenReturns(t *testing.T) {
	m, f, s, c := newTest()
	s.Approve(Approval{Key: "k", Title: "Later?"})
	changes, stop := m.Subscribe()
	defer stop()
	<-changes
	if err := m.Resolve(context.Background(), 1, proto.DecisionSnooze, ""); err != nil {
		t.Fatal(err)
	}
	if len(m.Snapshot().Approvals) != 0 || m.Outcome(1) != proto.OutcomeSnoozed {
		t.Fatal("snoozed approval still shown")
	}
	if len(f.resolved) != 0 {
		t.Error("snooze reached the adapter")
	}
	<-changes
	c.t = c.t.Add(DefaultSnooze + time.Second)
	m.sweep()
	select {
	case <-changes:
	default:
		t.Error("no change signalled when the snooze ended")
	}
	if len(m.Snapshot().Approvals) != 1 {
		t.Error("approval did not come back after the snooze")
	}
}

func TestExpiryAndWithdraw(t *testing.T) {
	m, _, s, c := newTest()
	s.Approve(Approval{Key: "old", Title: "Old?", Expires: c.t.Add(time.Minute)})
	s.Approve(Approval{Key: "gone", Title: "Gone?"})
	s.Withdraw("gone")
	c.t = c.t.Add(2 * time.Minute)
	m.sweep()
	if len(m.Snapshot().Approvals) != 0 {
		t.Fatal("approvals left")
	}
	if m.Outcome(1) != proto.OutcomeExpired || m.Outcome(2) != proto.OutcomeWithdrawn {
		t.Errorf("outcomes %d %d", m.Outcome(1), m.Outcome(2))
	}
}

func TestCommandsAndDetail(t *testing.T) {
	m, f, s, _ := newTest()
	ctx := context.Background()
	s.Agent("qm", "qm", Run, "")
	if err := m.Command(ctx, 1, "restart"); err != nil || f.commands[0] != "qm:restart" {
		t.Errorf("command: %v %v", err, f.commands)
	}
	if err := m.Command(ctx, 9, "x"); !errors.Is(err, ErrUnknownAgent) {
		t.Errorf("unknown agent: %v", err)
	}
	if d, err := m.Detail(ctx, proto.DetailAgent, 1); err != nil || d != "detail of qm" {
		t.Errorf("detail %q %v", d, err)
	}
	s.Approve(Approval{Key: "k", Title: "Go?", Lines: []KV{{"WHY", "because"}}, Detail: "long text"})
	d, err := m.Detail(ctx, proto.DetailApproval, 1)
	if err != nil || !strings.Contains(d, "WHY: because") || !strings.Contains(d, "long text") {
		t.Errorf("approval detail %q %v", d, err)
	}
}

func TestDemoRaisesAndReactsToApprovals(t *testing.T) {
	d := &Demo{Start: 10 * time.Millisecond, Every: 50 * time.Millisecond, Tick: 20 * time.Millisecond}
	m := NewManager(d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	wait := func(cond func(Snapshot) bool, what string) Snapshot {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if s := m.Snapshot(); cond(s) {
				return s
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s: %+v", what, m.Snapshot())
		return Snapshot{}
	}
	snap := wait(func(s Snapshot) bool { return len(s.Approvals) == 2 }, "two approvals")
	if !snap.Approvals[0].Prod || snap.Approvals[1].Prod {
		t.Errorf("want the prod migration first: %+v", snap.Approvals)
	}
	for _, a := range snap.Approvals {
		if err := m.Resolve(ctx, a.ID, proto.DecisionApprove, ""); err != nil {
			t.Fatal(err)
		}
	}
	wait(func(s Snapshot) bool {
		return s.Agents[2].State == uint8(Done) && s.Agents[1].State == uint8(Done)
	}, "deploy and ci done")
	wait(func(s Snapshot) bool { return len(s.Approvals) == 2 && s.Approvals[0].ID > 2 }, "the next round")
	if err := m.Command(ctx, 4, "restart"); err != nil {
		t.Fatal(err)
	}
	wait(func(s Snapshot) bool { return s.Agents[3].State == uint8(Run) }, "scraper restarted")
	if d, _ := m.Detail(ctx, proto.DetailAgent, 1); !strings.Contains(d, "recent events") {
		t.Errorf("detail %q", d)
	}
}

func TestDemoRaisesANewRoundAfterItsApprovalsExpire(t *testing.T) {
	// The manager sweeps once a second; the demo must notice the expiry too,
	// or it waits forever for answers (seen on the device: an empty AGENTS
	// tab hours after the hub started).
	d := &Demo{Start: 10 * time.Millisecond, Every: 50 * time.Millisecond, Tick: 20 * time.Millisecond, TTL: 100 * time.Millisecond}
	m := NewManager(d)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	sawFirst := false
	for time.Now().Before(deadline) {
		s := m.Snapshot()
		if len(s.Approvals) == 2 && s.Approvals[0].ID <= 2 {
			sawFirst = true
		}
		if sawFirst && len(s.Approvals) > 0 && s.Approvals[0].ID > 2 {
			return // round 2 after round 1 expired unanswered
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no new round after expiry (saw first round: %v): %+v", sawFirst, m.Snapshot())
}
