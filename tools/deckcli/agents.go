package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

var stateWords = []string{"RUN", "IDLE", "WAIT", "FAIL", "DONE"}

func atlas(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		b.WriteRune(proto.AtlasRune(s[i]))
	}
	return b.String()
}

func stateWord(s uint8) string {
	if int(s) < len(stateWords) {
		return stateWords[s]
	}
	return "?"
}

// agents opens the AGENTS channel and prints what arrives. With decide set
// it sends that decision for approval id, waits for APPROVAL_DONE and
// returns; with once it returns after the first state.
func (l *link) agents(ctx context.Context, once bool, decide string, id uint, note string) error {
	const ch = 2
	if err := l.send(ch, proto.Open{Kind: proto.KindAgents}); err != nil {
		return err
	}
	l.timeout = 0
	decisions := map[string]uint8{"approve": proto.DecisionApprove, "deny": proto.DecisionDeny, "snooze": proto.DecisionSnooze}
	outcomes := []string{"denied", "approved", "snoozed", "expired", "withdrawn"}
	sentDecision := false
	for {
		_, p, err := l.next()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		switch m := p.(type) {
		case proto.AgentList:
			for _, a := range m.Agents {
				fmt.Fprintf(l.out, "agent %2d %-14s %-4s %s\n", a.ID, atlas(a.Name), stateWord(a.State), atlas(a.Summary))
			}
		case proto.AgentUpdate:
			fmt.Fprintf(l.out, "agent %2d %-14s %-4s %s\n", m.ID, atlas(m.Name), stateWord(m.State), atlas(m.Summary))
		case proto.ApprovalReq:
			prod := ""
			if m.Prod {
				prod = " [PROD]"
			}
			fmt.Fprintf(l.out, "approval #%d (agent %d)%s: %s\n", m.ID, m.Agent, prod, atlas(m.Title))
			for _, kv := range m.KV {
				fmt.Fprintf(l.out, "    %-10s %s\n", atlas(kv.K), atlas(kv.V))
			}
		case proto.ApprovalDone:
			fmt.Fprintf(l.out, "approval #%d %s\n", m.ID, outcomes[m.Outcome])
			if sentDecision && uint(m.ID) == id {
				return nil
			}
		case proto.Notify:
			fmt.Fprintf(l.out, "notice: %s\n", atlas(m.Text))
		}
		if decide != "" && !sentDecision {
			d, ok := decisions[decide]
			if !ok {
				return errors.New("decision must be approve, deny or snooze")
			}
			if err := l.send(ch, proto.ApprovalResp{ID: uint16(id), Decision: d, Note: note}); err != nil {
				return err
			}
			sentDecision = true
		} else if once && decide == "" {
			return nil
		}
	}
}
