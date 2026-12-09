package runner

import (
	"context"
	"hash/fnv"
	"time"

	"my-ticket/server/internal/adapter"
)

// screenPoller reads a terminal's screen and reports it to the server only
// when it changed since the last report (SPEC §8.4).
type screenPoller struct {
	s        *session
	screener adapter.Screener
	run      string
	terminal string
	last     uint64
	sent     bool
}

// newScreenPoller is nil for an adapter that cannot read a screen or a server
// that does not take screens.
func (s *session) newScreenPoller(run, terminal string) *screenPoller {
	screener, ok := s.r.Adapter.(adapter.Screener)
	if !ok || s.noScreen.Load() {
		return nil
	}
	return &screenPoller{s: s, screener: screener, run: run, terminal: terminal}
}

func (p *screenPoller) poll(ctx context.Context) {
	if p == nil || p.s.noScreen.Load() {
		return
	}
	body, err := p.screener.Screen(ctx, p.terminal)
	if err != nil || body == "" {
		return
	}
	sum := fnv.New64a()
	_, _ = sum.Write([]byte(body))
	if p.sent && sum.Sum64() == p.last {
		return
	}
	p.last, p.sent = sum.Sum64(), true
	p.s.report(Message{T: TypeScreen, Run: p.run, Body: body})
}

// every is the poll interval while the agent works.
func (r *Runner) screenEvery() time.Duration {
	if r.ScreenEvery > 0 {
		return r.ScreenEvery
	}
	return 3 * time.Second
}
