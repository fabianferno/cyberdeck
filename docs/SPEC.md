# SPEC — architecture

## Goal

A pocket device that lets you watch and steer your AI agents, approve or deny their risky actions,
and get a usable shell on your server, all from a PSP over a slow, flaky hotspot link.

## Components

```
┌──────────── PSP (C) ────────────┐        ┌──────────────── EC2 hub (Go) ────────────────┐
│ input  → line editor / raw keys │        │ session mgr ── resumes on reconnect          │
│ net    → TCP + Monocypher       │ <────> │ proto      ── handshake, framing, AEAD       │
│ render → 60×34 cell grid        │        │ channels:                                     │
│ tabs   → AGENTS TERM CHAT LOGS  │        │   term   PTY → VT emu → grid → diff encoder   │
└─────────────────────────────────┘        │   agents adapters → compact status/approvals  │
                                           │   chat   LLM API → word-wrapped 60-col text   │
                                           │   logs   tail + server-side summarise         │
                                           │   bench  throughput / RTT test                │
                                           │ audit log                                     │
                                           └───────────────────────────────────────────────┘
```

## Design principles

1. **Server-side rendering.** The hub keeps an authoritative cell grid per view, plus a copy of
   what it believes the PSP is showing. It sends the difference.
2. **Frame coalescing.** The hub emits at most `fps` frames per second (start at 10; tune from M3 bench numbers),
   and only when the grid is dirty. One unacked frame in flight at a time. Frames are never queued;
   the next frame is always diffed against the last *acked* state.
3. **Input is local where possible.** Line mode: editing and echo happen on the PSP, and a line is sent on ENTER.
   Raw mode (vim etc.): each keypress is a 1–2 byte message.
4. **Summaries over streams.** Agents report a state enum and a ≤40-char summary line. Logs and chat
   are summarised or wrapped on the hub. Full output is opt-in (drill-down).
5. **Survive drops.** Sessions live on the hub with an ID. Reconnect → RESUME(session_id) → hub sends one
   SCREEN_FULL, then diffs continue. Shell processes keep running.
6. **Measure, then tune.** Bench before UI work. Frame rate, max diff size and keepalive interval
   are config values, not constants.

## Hub agent adapter interface (Go sketch)

```go
type AgentState uint8 // RUN, IDLE, WAIT(approval), FAIL, DONE

type AgentStatus struct {
    ID      uint8
    Name    string // ≤14 chars shown
    State   AgentState
    Summary string // ≤40 chars
    Since   time.Time
}

type ApprovalRequest struct {
    ID       uint16
    AgentID  uint8
    Title    string   // ≤48 chars, e.g. "Run migration on prod-db?"
    Lines    []KV     // ≤4 key/value detail lines (CHANGES, WHY, ROLLBACK …)
    Prod     bool     // device requires hold-✕ to confirm
    Detail   string   // full text, fetched only on △
    Expires  time.Time
}

type Adapter interface {
    Name() string
    Statuses(ctx context.Context) <-chan AgentStatus
    Approvals(ctx context.Context) <-chan ApprovalRequest
    Resolve(ctx context.Context, approvalID uint16, approve bool, note string) error
    Command(ctx context.Context, agentID uint8, cmd string) error // restart, pause, "free text"
    Detail(ctx context.Context, agentID uint8) (string, error)    // drill-down text
}
```

## Security model

- Mutual auth via a pre-shared key stored on the PSP memory stick (`ms0:/PSP/GAME/DECK/deck.key`)
  and in hub config. Ephemeral X25519 per connection gives forward secrecy (see PROTOCOL.md).
- Hub runs as an unprivileged `deck` user. The shell channel runs as that user. No passwordless sudo.
- EC2 security group: only the hub port open (plus SSH restricted to the user's IP).
- Handshake rate limit per IP; unauthenticated connections are dropped after 3 s.
- Approvals expire. `Prod` approvals need hold-to-confirm on device. Every resolve is audit-logged.
- Losing the PSP: rotate the PSK in hub config. Document this in the README.

## Milestones

See AGENTS.md "Build order".
