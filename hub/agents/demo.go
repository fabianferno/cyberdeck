package agents

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Demo is a fake adapter for trying the AGENTS tab before a real one exists
// (hub.toml: demo_agents = true). It runs five agents, raises a production
// approval and an ordinary one, reacts to decisions and commands, and raises
// new approvals a while after both are answered.
type Demo struct {
	Start time.Duration // before the first approvals (default 3s)
	Every time.Duration // after both are answered, new ones this much later (default 45s)
	Tick  time.Duration // progress and follow-up steps (default 5s)
	TTL   time.Duration // an unanswered approval expires after this (default 30m)

	mu       sync.Mutex
	sink     Sink
	round    int
	pending  map[string]string    // approval key -> agent key
	deadline map[string]time.Time // approval key -> when the manager expires it
	progress int
	later    []func() // follow-ups run on the next tick
	armed    bool     // the next round is scheduled
	events   map[string][]string
	summary  map[string]string
	state    map[string]State
}

func (d *Demo) Name() string { return "demo" }

func (d *Demo) defaults() {
	if d.Start == 0 {
		d.Start = 3 * time.Second
	}
	if d.Every == 0 {
		d.Every = 45 * time.Second
	}
	if d.Tick == 0 {
		d.Tick = 5 * time.Second
	}
	if d.TTL == 0 {
		d.TTL = 30 * time.Minute
	}
}

// set updates an agent and records the event for its detail page. d.mu held.
func (d *Demo) set(key string, st State, summary string) {
	d.summary[key] = summary
	d.state[key] = st
	d.sink.Agent(key, key, st, summary)
	ev := fmt.Sprintf("%s %-4s %s", time.Now().Format("15:04:05"), st, summary)
	d.events[key] = append(d.events[key], ev)
	if n := len(d.events[key]); n > 8 {
		d.events[key] = d.events[key][n-8:]
	}
}

func (d *Demo) Run(ctx context.Context, sink Sink) error {
	d.defaults()
	d.mu.Lock()
	d.sink = sink
	d.pending = map[string]string{}
	d.deadline = map[string]time.Time{}
	d.events = map[string][]string{}
	d.summary = map[string]string{}
	d.state = map[string]State{}
	d.set("qm", Run, "indexing repo 0%")
	d.set("ci", Idle, "last build #418 green")
	d.set("deploy", Idle, "release 1.4 staged")
	d.set("scraper", Fail, "timeout talking to api.example.com")
	d.set("docs", Done, "published 14 pages")
	d.mu.Unlock()

	raise := time.NewTimer(d.Start)
	defer raise.Stop()
	tick := time.NewTicker(d.Tick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-raise.C:
			d.raise()
		case <-tick.C:
			d.mu.Lock()
			d.progress = (d.progress + 7) % 100
			d.set("qm", Run, fmt.Sprintf("indexing repo %d%%", d.progress))
			d.dropExpired(time.Now())
			later := d.later
			d.later = nil
			rearm := len(d.pending) == 0 && d.round > 0 && !d.armed
			if rearm {
				d.armed = true
			}
			d.mu.Unlock()
			for _, f := range later {
				f()
			}
			if rearm {
				raise.Reset(d.Every)
			}
		}
	}
}

// dropExpired forgets approvals the manager has expired, so the next round
// is raised instead of waiting forever for answers that cannot come. d.mu held.
func (d *Demo) dropExpired(now time.Time) {
	for key, t := range d.deadline {
		if now.Before(t) {
			continue
		}
		delete(d.deadline, key)
		if agent, ok := d.pending[key]; ok {
			delete(d.pending, key)
			d.set(agent, Idle, "approval timed out")
		}
	}
}

func (d *Demo) raise() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.armed = false
	d.round++
	r := d.round
	mig, br := fmt.Sprintf("migration-%d", r), fmt.Sprintf("branches-%d", r)
	expires := time.Now().Add(d.TTL)
	d.pending[mig] = "deploy"
	d.pending[br] = "ci"
	d.deadline[mig], d.deadline[br] = expires, expires
	d.set("deploy", Wait, "waiting: approve prod migration")
	d.sink.Approve(Approval{
		Key: mig, Agent: "deploy", Prod: true,
		Title: "Run migration on prod-db?",
		Lines: []KV{
			{"CHANGES", "3 tables, +2 columns, 1 index"},
			{"WHY", "release 1.4 needs the new columns"},
			{"ROLLBACK", "down-migration tested on staging"},
			{"DOWNTIME", "none expected (online DDL)"},
		},
		Detail: "Migration 0042_release_1_4 on prod-db (eu-west-1).\n\n" +
			"ALTER TABLE orders ADD COLUMN fulfilled_at timestamptz;\n" +
			"ALTER TABLE orders ADD COLUMN carrier text;\n" +
			"CREATE INDEX CONCURRENTLY orders_fulfilled_at ON orders (fulfilled_at);\n\n" +
			"Staging run: 41 s, no locks over 200 ms.",
		Expires: expires,
	})
	d.set("ci", Wait, "waiting: approve branch cleanup")
	d.sink.Approve(Approval{
		Key: br, Agent: "ci",
		Title: "Delete 112 stale branches?",
		Lines: []KV{
			{"CHANGES", "112 branches older than 90 days"},
			{"WHY", "repo housekeeping"},
			{"ROLLBACK", "each branch archived as a tag"},
		},
		Detail:  "Branches with no commits for 90+ days and no open PR.\nOldest: feature/old-login (412 days).",
		Expires: expires,
	})
}

func (d *Demo) Resolve(ctx context.Context, key string, approve bool, note string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	agent, ok := d.pending[key]
	if !ok {
		return fmt.Errorf("demo: unknown approval %q", key)
	}
	delete(d.pending, key)
	delete(d.deadline, key)
	suffix := ""
	if note != "" {
		suffix = " (" + note + ")"
	}
	switch {
	case agent == "deploy" && approve:
		d.set("deploy", Run, "migrating prod-db")
		d.later = append(d.later, func() {
			d.mu.Lock()
			d.set("deploy", Done, "release 1.4 live")
			d.mu.Unlock()
		})
	case agent == "deploy":
		d.set("deploy", Idle, "migration denied, on hold"+suffix)
	case approve:
		d.set("ci", Run, "deleting 112 branches")
		d.later = append(d.later, func() {
			d.mu.Lock()
			d.set("ci", Done, "deleted 112 stale branches")
			d.mu.Unlock()
		})
	default:
		d.set("ci", Idle, "branch cleanup skipped"+suffix)
	}
	return nil
}

func (d *Demo) Command(ctx context.Context, agent, cmd string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.summary[agent]; !ok {
		return fmt.Errorf("demo: unknown agent %q", agent)
	}
	switch strings.TrimSpace(strings.ToLower(cmd)) {
	case "restart":
		d.set(agent, Run, "restarting")
		d.later = append(d.later, func() {
			d.mu.Lock()
			d.set(agent, Run, "back up after restart")
			d.mu.Unlock()
		})
	case "pause", "stop":
		d.set(agent, Idle, "paused by you")
	default:
		d.set(agent, d.state[agent], "got: "+cmd)
	}
	return nil
}

func (d *Demo) Detail(ctx context.Context, agent string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	evs, ok := d.events[agent]
	if !ok {
		return "", fmt.Errorf("demo: unknown agent %q", agent)
	}
	return fmt.Sprintf("%s  (demo adapter)\nhost: demo-%s.internal   uptime: 3d 4h\ntask: %s\n\nrecent events:\n%s",
		agent, agent, d.summary[agent], strings.Join(evs, "\n")), nil
}
