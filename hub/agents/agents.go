// Package agents is the hub's view of the user's AI agents (SPEC.md, M7):
// adapters report agent status and approval requests, the Manager gives them
// the small wire IDs the PSP uses, keeps the latest state, expires and
// snoozes approvals, and routes decisions and commands back to the adapter.
//
// The PSP channel (hub/server) syncs the latest state rather than replaying
// events, so a slow link sees fewer, newer updates, never a backlog.
package agents

import (
	"context"
	"time"
)

// State is an agent's state as the PSP shows it (●RUN ○IDLE !WAIT ×FAIL ✓DONE).
type State uint8

const (
	Run  State = 0
	Idle State = 1
	Wait State = 2 // waiting for an approval
	Fail State = 3
	Done State = 4
)

func (s State) String() string {
	switch s {
	case Run:
		return "RUN"
	case Idle:
		return "IDLE"
	case Wait:
		return "WAIT"
	case Fail:
		return "FAIL"
	case Done:
		return "DONE"
	}
	return "?"
}

// KV is one detail line of an approval (CHANGES, WHY, ROLLBACK …).
type KV struct{ K, V string }

// Approval is a request for a decision. Key is the adapter's own ID.
type Approval struct {
	Key     string
	Agent   string // the agent's key
	Title   string // ≤48 shown
	Lines   []KV   // ≤4 shown
	Prod    bool   // the PSP requires a 1 s hold to approve
	Detail  string // full text, fetched only on △
	Expires time.Time
}

// Sink receives an adapter's reports. Safe for concurrent use.
type Sink interface {
	// Agent creates or updates an agent. Strings are UTF-8; the hub
	// converts and truncates them for the PSP.
	Agent(key, name string, state State, summary string)
	// Approve asks the user for a decision.
	Approve(a Approval)
	// Withdraw removes an approval the agent no longer needs.
	Withdraw(key string)
}

// Adapter connects one agent system (an API, a CLI, a webhook …).
type Adapter interface {
	Name() string
	// Run reports to sink until ctx is cancelled.
	Run(ctx context.Context, sink Sink) error
	Resolve(ctx context.Context, approvalKey string, approve bool, note string) error
	Command(ctx context.Context, agentKey, cmd string) error
	Detail(ctx context.Context, agentKey string) (string, error)
}
