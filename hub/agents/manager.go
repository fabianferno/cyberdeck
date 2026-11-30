package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/fabianferno/cyberdeck/hub/proto"
)

// DefaultSnooze is how long START hides an approval (UI.md).
const DefaultSnooze = 10 * time.Minute

var (
	ErrUnknownApproval = errors.New("no such approval (already resolved or expired?)")
	ErrUnknownAgent    = errors.New("no such agent")
)

type agentRec struct {
	id            uint8
	adapter, key  string
	name, summary string
	state         State
}

type approvalRec struct {
	id           uint16
	adapter      string
	a            Approval
	agentID      uint8
	snoozedUntil time.Time
}

// Manager merges adapters into one numbered view. Safe for concurrent use.
type Manager struct {
	Snooze time.Duration // DefaultSnooze if zero
	Logger *slog.Logger

	adapters map[string]Adapter
	now      func() time.Time

	mu         sync.Mutex
	agents     []*agentRec // index = id-1
	agentByKey map[string]*agentRec
	approvals  map[uint16]*approvalRec
	apprByKey  map[string]uint16
	nextAppr   uint16
	outcomes   map[uint16]uint8 // recently finished approvals
	outcomeLog []uint16
	subs       map[chan struct{}]struct{}
}

func NewManager(adapters ...Adapter) *Manager {
	m := &Manager{
		adapters:   map[string]Adapter{},
		now:        time.Now,
		agentByKey: map[string]*agentRec{},
		approvals:  map[uint16]*approvalRec{},
		apprByKey:  map[string]uint16{},
		outcomes:   map[uint16]uint8{},
		subs:       map[chan struct{}]struct{}{},
	}
	for _, a := range adapters {
		m.adapters[a.Name()] = a
	}
	return m
}

func (m *Manager) log() *slog.Logger {
	if m.Logger != nil {
		return m.Logger
	}
	return slog.Default()
}

// Run runs every adapter and the expiry/snooze sweeper until ctx ends.
func (m *Manager) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for name, a := range m.adapters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := a.Run(ctx, &sink{m, name}); err != nil && ctx.Err() == nil {
				m.log().Error("agent adapter stopped", "adapter", name, "err", err)
			}
		}()
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case <-t.C:
			m.sweep()
		}
	}
}

// Subscribe returns a channel that receives a value after any change, and a
// function to unsubscribe. One pending value stands for any number of changes.
func (m *Manager) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	ch <- struct{}{} // the subscriber has seen nothing yet
	m.mu.Lock()
	m.subs[ch] = struct{}{}
	m.mu.Unlock()
	return ch, func() {
		m.mu.Lock()
		delete(m.subs, ch)
		m.mu.Unlock()
	}
}

// changed must be called with m.mu held.
func (m *Manager) changed() {
	for ch := range m.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// finish records an outcome and forgets the approval. m.mu must be held.
func (m *Manager) finish(id uint16, outcome uint8) {
	r := m.approvals[id]
	if r == nil {
		return
	}
	delete(m.approvals, id)
	delete(m.apprByKey, r.adapter+"\x00"+r.a.Key)
	m.outcomes[id] = outcome
	m.outcomeLog = append(m.outcomeLog, id)
	if len(m.outcomeLog) > 256 {
		delete(m.outcomes, m.outcomeLog[0])
		m.outcomeLog = m.outcomeLog[1:]
	}
	m.changed()
}

// sweep expires approvals and brings back snoozed ones.
func (m *Manager) sweep() {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, r := range m.approvals {
		if !r.a.Expires.IsZero() && now.After(r.a.Expires) {
			m.log().Info("approval expired", "id", id, "title", r.a.Title)
			m.finish(id, proto.OutcomeExpired)
			continue
		}
		if !r.snoozedUntil.IsZero() && !now.Before(r.snoozedUntil) {
			r.snoozedUntil = time.Time{}
			m.changed()
		}
	}
}

// Snapshot is the state the PSP should show.
type Snapshot struct {
	Agents    []proto.AgentEntry
	Approvals []proto.ApprovalReq // pending and not snoozed, oldest first
}

func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	var s Snapshot
	for _, a := range m.agents {
		s.Agents = append(s.Agents, proto.AgentEntry{ID: a.id, State: uint8(a.state),
			Name: fit(a.name, proto.MaxAgentName), Summary: fit(a.summary, proto.MaxAgentSummary)})
	}
	now := m.now()
	for id, r := range m.approvals {
		if now.Before(r.snoozedUntil) {
			continue
		}
		req := proto.ApprovalReq{ID: id, Agent: r.agentID, Prod: r.a.Prod, Title: fit(r.a.Title, proto.MaxApprovalTitle)}
		for i, kv := range r.a.Lines {
			if i == proto.MaxApprovalKV {
				break
			}
			req.KV = append(req.KV, proto.KV{K: fit(kv.K, proto.MaxKVKey), V: fit(kv.V, proto.MaxKVValue)})
		}
		s.Approvals = append(s.Approvals, req)
	}
	sort.Slice(s.Approvals, func(i, j int) bool { return s.Approvals[i].ID < s.Approvals[j].ID })
	return s
}

// Outcome reports how a finished approval ended (OutcomeWithdrawn if unknown).
func (m *Manager) Outcome(id uint16) uint8 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o, ok := m.outcomes[id]; ok {
		return o
	}
	if r, ok := m.approvals[id]; ok && m.now().Before(r.snoozedUntil) {
		return proto.OutcomeSnoozed
	}
	return proto.OutcomeWithdrawn
}

// Resolve applies a decision from the PSP. Snooze hides the approval for
// m.Snooze; approve and deny go to the adapter.
func (m *Manager) Resolve(ctx context.Context, id uint16, decision uint8, note string) error {
	m.mu.Lock()
	r := m.approvals[id]
	if r == nil {
		m.mu.Unlock()
		return ErrUnknownApproval
	}
	if decision == proto.DecisionSnooze {
		d := m.Snooze
		if d == 0 {
			d = DefaultSnooze
		}
		r.snoozedUntil = m.now().Add(d)
		m.changed()
		m.mu.Unlock()
		return nil
	}
	if decision != proto.DecisionApprove && decision != proto.DecisionDeny {
		m.mu.Unlock()
		return fmt.Errorf("unknown decision %d", decision)
	}
	adapter, key := m.adapters[r.adapter], r.a.Key
	m.mu.Unlock()

	approve := decision == proto.DecisionApprove
	if err := adapter.Resolve(ctx, key, approve, note); err != nil {
		return err
	}
	outcome := uint8(proto.OutcomeDenied)
	if approve {
		outcome = proto.OutcomeApproved
	}
	m.mu.Lock()
	m.finish(id, outcome)
	m.mu.Unlock()
	return nil
}

// Command sends a free-text command ("restart", "pause", …) to an agent.
func (m *Manager) Command(ctx context.Context, agentID uint8, cmd string) error {
	m.mu.Lock()
	if agentID == 0 || int(agentID) > len(m.agents) {
		m.mu.Unlock()
		return ErrUnknownAgent
	}
	a := m.agents[agentID-1]
	adapter := m.adapters[a.adapter]
	m.mu.Unlock()
	return adapter.Command(ctx, a.key, cmd)
}

// AgentName returns an agent's name for logs ("" if unknown).
func (m *Manager) AgentName(agentID uint8) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if agentID == 0 || int(agentID) > len(m.agents) {
		return ""
	}
	return m.agents[agentID-1].name
}

// ApprovalTitle returns an approval's title for logs ("" if unknown).
func (m *Manager) ApprovalTitle(id uint16) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.approvals[id]; r != nil {
		return r.a.Title
	}
	return ""
}

// Detail returns the full text behind △: an agent's detail from its
// adapter, or an approval's full description.
func (m *Manager) Detail(ctx context.Context, what uint8, id uint16) (string, error) {
	switch what {
	case proto.DetailAgent:
		m.mu.Lock()
		if id == 0 || int(id) > len(m.agents) {
			m.mu.Unlock()
			return "", ErrUnknownAgent
		}
		a := m.agents[id-1]
		adapter := m.adapters[a.adapter]
		m.mu.Unlock()
		return adapter.Detail(ctx, a.key)
	case proto.DetailApproval:
		m.mu.Lock()
		defer m.mu.Unlock()
		r := m.approvals[uint16(id)]
		if r == nil {
			return "", ErrUnknownApproval
		}
		text := r.a.Title + "\n\n"
		for _, kv := range r.a.Lines {
			text += kv.K + ": " + kv.V + "\n"
		}
		if r.a.Detail != "" {
			text += "\n" + r.a.Detail
		}
		return text, nil
	}
	return "", fmt.Errorf("unknown detail subject %d", what)
}

// sink is one adapter's view of the manager.
type sink struct {
	m       *Manager
	adapter string
}

func (s *sink) Agent(key, name string, state State, summary string) {
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	k := s.adapter + "\x00" + key
	a := m.agentByKey[k]
	if a == nil {
		if len(m.agents) >= proto.MaxAgents {
			m.log().Warn("agent limit reached; ignoring agent", "adapter", s.adapter, "agent", key)
			return
		}
		a = &agentRec{id: uint8(len(m.agents) + 1), adapter: s.adapter, key: key}
		m.agents = append(m.agents, a)
		m.agentByKey[k] = a
	} else if a.name == name && a.state == state && a.summary == summary {
		return
	}
	a.name, a.state, a.summary = name, state, summary
	m.changed()
}

func (s *sink) Approve(ap Approval) {
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	k := s.adapter + "\x00" + ap.Key
	if id, ok := m.apprByKey[k]; ok { // an update of a pending approval
		m.approvals[id].a = ap
		m.changed()
		return
	}
	var agentID uint8
	if a := m.agentByKey[s.adapter+"\x00"+ap.Agent]; a != nil {
		agentID = a.id
	}
	// IDs wrap at 65535 and skip 0 and any still pending.
	for {
		m.nextAppr++
		if _, busy := m.approvals[m.nextAppr]; m.nextAppr != 0 && !busy {
			break
		}
	}
	id := m.nextAppr
	delete(m.outcomes, id)
	m.approvals[id] = &approvalRec{id: id, adapter: s.adapter, a: ap, agentID: agentID}
	m.apprByKey[k] = id
	m.changed()
}

func (s *sink) Withdraw(key string) {
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, ok := m.apprByKey[s.adapter+"\x00"+key]; ok {
		m.finish(id, proto.OutcomeWithdrawn)
	}
}

// fit converts to atlas bytes and truncates to n, ending in "…" if cut.
func fit(s string, n int) string {
	b := proto.AtlasString(s)
	if len(b) <= n {
		return string(b)
	}
	b = b[:n]
	b[n-1] = 0xA3 // …
	return string(b)
}
