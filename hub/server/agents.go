package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/fabianferno/cyberdeck/hub/agents"
	"github.com/fabianferno/cyberdeck/hub/proto"
)

// agentsMinInterval spaces AGENTS frames: changes in between are merged,
// so a chatty adapter costs the PSP at most 4 frames a second.
const agentsMinInterval = 250 * time.Millisecond

// detailMaxRows is the height of a DETAIL_REQ answer (content rows 1-32,
// less the PSP's title and hint rows).
const detailMaxRows = 30

func (s *session) openAgents(ctx context.Context, ch uint8) error {
	m := s.srv.cfg.Agents
	if m == nil {
		return s.fail(ch, "agents: none configured on the hub")
	}
	s.mu.Lock()
	if s.agentsOpen {
		s.mu.Unlock()
		return s.fail(ch, "agents: already open")
	}
	s.agentsOpen, s.agentsChan = true, ch
	s.channels[ch] = proto.KindAgents
	actx, cancel := context.WithCancel(ctx)
	s.agentsCancel = cancel
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.streamAgents(actx, ch, m)
	}()
	return nil
}

func (s *session) closeAgents(ch uint8) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.agentsOpen || s.agentsChan != ch {
		return false
	}
	s.agentsOpen = false
	s.agentsCancel()
	return true
}

func (s *session) agentsOn(ch uint8) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agentsOpen && s.agentsChan == ch
}

// streamAgents keeps the PSP's agent list and approval queue equal to the
// manager's latest state: the full list first, then only what changed.
func (s *session) streamAgents(ctx context.Context, ch uint8, m *agents.Manager) {
	changes, stop := m.Subscribe()
	defer stop()
	sentAgents := map[uint8]proto.AgentEntry{}
	sentAppr := map[uint16]bool{}
	first := true
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-changes:
		}
		if d := agentsMinInterval - time.Since(last); d > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(d):
			}
		}
		snap := m.Snapshot()
		var msgs []proto.Payload
		names := map[uint8]string{}
		for _, a := range snap.Agents {
			names[a.ID] = a.Name
		}
		if first {
			msgs = append(msgs, proto.AgentList{Agents: snap.Agents})
			for _, a := range snap.Agents {
				sentAgents[a.ID] = a
			}
		} else {
			for _, a := range snap.Agents {
				old, seen := sentAgents[a.ID]
				if seen && old == a {
					continue
				}
				msgs = append(msgs, proto.AgentUpdate{AgentEntry: a})
				sentAgents[a.ID] = a
				if seen && old.State != a.State {
					switch a.State {
					case uint8(agents.Fail):
						msgs = append(msgs, notify(proto.LevelWarn, a.Name+" failed: "+a.Summary))
					case uint8(agents.Done):
						msgs = append(msgs, notify(proto.LevelInfo, a.Name+" done: "+a.Summary))
					}
				}
			}
		}
		now := map[uint16]bool{}
		for _, a := range snap.Approvals {
			now[a.ID] = true
			if sentAppr[a.ID] {
				continue
			}
			msgs = append(msgs, a)
			sentAppr[a.ID] = true
			if !first {
				who := names[a.Agent]
				if who == "" {
					who = "agent"
				}
				msgs = append(msgs, notify(proto.LevelWarn, who+" needs approval"))
			}
		}
		for id := range sentAppr {
			if !now[id] {
				msgs = append(msgs, proto.ApprovalDone{ID: id, Outcome: m.Outcome(id)})
				delete(sentAppr, id)
			}
		}
		first = false
		if len(msgs) == 0 {
			continue
		}
		if err := s.send(ch, msgs...); err != nil {
			return
		}
		last = time.Now()
	}
}

func notify(level uint8, text string) proto.Notify {
	b := proto.AtlasString(text)
	if len(b) > proto.MaxNotify {
		b = b[:proto.MaxNotify]
		b[proto.MaxNotify-1] = 0xA3
	}
	return proto.Notify{Level: level, Text: string(b)}
}

func decisionName(d uint8) string {
	switch d {
	case proto.DecisionApprove:
		return "approve"
	case proto.DecisionDeny:
		return "deny"
	case proto.DecisionSnooze:
		return "snooze"
	}
	return fmt.Sprintf("decision-%d", d)
}

func (s *session) approvalResp(ctx context.Context, ch uint8, m proto.ApprovalResp) error {
	mgr := s.srv.cfg.Agents
	detail := fmt.Sprintf("#%d %q", m.ID, mgr.ApprovalTitle(m.ID))
	if m.Note != "" {
		detail += " note: " + m.Note
	}
	if err := s.srv.cfg.Audit.Record(s.remote, "agent."+decisionName(m.Decision), ch, detail); err != nil {
		s.log.Error("audit log write failed; decision refused", "err", err)
		return s.fail(ch, "audit log unavailable: decision refused")
	}
	if err := mgr.Resolve(ctx, m.ID, m.Decision, m.Note); err != nil {
		s.log.Warn("approval failed", "id", m.ID, "err", err)
		return s.send(ch, notify(proto.LevelErr, "approval: "+err.Error()))
	}
	s.log.Info("approval resolved", "id", m.ID, "decision", decisionName(m.Decision))
	return nil
}

func (s *session) agentCmd(ctx context.Context, ch uint8, m proto.AgentCmd) error {
	mgr := s.srv.cfg.Agents
	if err := s.srv.cfg.Audit.Record(s.remote, "agent.cmd", ch, mgr.AgentName(m.Agent)+": "+m.Cmd); err != nil {
		s.log.Error("audit log write failed; command refused", "err", err)
		return s.fail(ch, "audit log unavailable: command refused")
	}
	if err := mgr.Command(ctx, m.Agent, m.Cmd); err != nil {
		return s.send(ch, notify(proto.LevelErr, "command: "+err.Error()))
	}
	return s.send(ch, notify(proto.LevelInfo, "sent to "+mgr.AgentName(m.Agent)+": "+m.Cmd))
}

// detail answers DETAIL_REQ with the text drawn as a SCREEN_FULL (seq 0,
// not ACKed) on the agents channel: word-wrapped to 60 columns, at most
// detailMaxRows rows. The PSP shows it until the user goes back.
func (s *session) detail(ctx context.Context, ch uint8, m proto.DetailReq) error {
	text, err := s.srv.cfg.Agents.Detail(ctx, m.What, m.ID)
	if err != nil {
		return s.send(ch, notify(proto.LevelErr, "detail: "+err.Error()))
	}
	cols := 60
	lines := wrapText(text, cols)
	if len(lines) > detailMaxRows {
		lines = append(lines[:detailMaxRows-1], "…")
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	cells := make([]proto.Cell, cols*len(lines))
	for r, line := range lines {
		b := proto.AtlasString(line)
		attr := proto.Attr(1, 0, false)
		if r == 0 {
			attr = proto.Attr(4, 0, true) // first line: accent, bold
		}
		for c := 0; c < cols; c++ {
			cell := proto.Cell{Ch: ' ', Attr: attr}
			if c < len(b) {
				cell.Ch = b[c]
			}
			cells[r*cols+c] = cell
		}
	}
	return s.send(ch, proto.ScreenFull{Seq: 0, Cols: uint8(cols), Rows: uint8(len(lines)), Cells: cells})
}

// wrapText splits text into lines of at most width runes, breaking at spaces
// where it can.
func wrapText(text string, width int) []string {
	var out []string
	for _, para := range strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n") {
		r := []rune(strings.TrimRight(para, " "))
		if len(r) == 0 {
			out = append(out, "")
			continue
		}
		for len(r) > width {
			cut := width
			for i := width; i > width/2; i-- {
				if r[i] == ' ' {
					cut = i
					break
				}
			}
			out = append(out, string(r[:cut]))
			r = []rune(strings.TrimLeft(string(r[cut:]), " "))
		}
		out = append(out, string(r))
	}
	return out
}
