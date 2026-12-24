// Package fake is an in-memory execution tool for tests. Its terminals live
// in the Adapter value, so they survive a runner restart that reuses it.
package fake

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"my-ticket/server/internal/adapter"
)

type terminal struct {
	job       adapter.Job
	alive     bool
	removed   bool
	delivered []string
	last      adapter.EventKind
	screen    string
	events    chan adapter.Event
	done      chan struct{}
}

type Adapter struct {
	mu        sync.Mutex
	terminals map[string]*terminal
	// StartErr, when set, makes Start fail.
	StartErr error
	// deliverErr and cancelErr make Deliver and Cancel fail, as a terminal
	// that refuses input or a tool that does not answer.
	deliverErr error
	cancelErr  error
	// crash makes Start open the terminal and then wait for ctx to end, as a
	// runner that dies before it saves the address.
	crash bool
}

// CrashAfterStart makes Start leave its terminal open and fail once ctx
// ends, until it is called with false.
func (a *Adapter) CrashAfterStart(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.crash = on
}

// FailDeliver makes Deliver fail with err until it is called with nil.
func (a *Adapter) FailDeliver(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.deliverErr = err
}

// FailCancel makes Cancel fail with err until it is called with nil.
func (a *Adapter) FailCancel(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cancelErr = err
}

func New() *Adapter { return &Adapter{terminals: map[string]*terminal{}} }

var _ adapter.Adapter = (*Adapter)(nil)

func (a *Adapter) Start(ctx context.Context, job adapter.Job) (string, error) {
	a.mu.Lock()
	if a.StartErr != nil {
		a.mu.Unlock()
		return "", a.StartErr
	}
	// As with Herdr, a name is taken while a terminal under it lives.
	for _, t := range a.terminals {
		if t.alive && t.job.Issue == job.Issue {
			a.mu.Unlock()
			return "", fmt.Errorf("name mt-%s is taken", job.Issue)
		}
	}
	address := fmt.Sprintf("fake/%s/%d", job.Run, len(a.terminals)+1)
	a.terminals[address] = &terminal{job: job, alive: true, events: make(chan adapter.Event, 16), done: make(chan struct{})}
	crash := a.crash
	a.mu.Unlock()
	if crash {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return address, nil
}

func (a *Adapter) get(address string) (*terminal, error) {
	t, ok := a.terminals[address]
	if !ok {
		return nil, errors.New("unknown terminal")
	}
	return t, nil
}

func (a *Adapter) Deliver(_ context.Context, address, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.deliverErr != nil {
		return a.deliverErr
	}
	t, err := a.get(address)
	if err != nil {
		return err
	}
	if !t.alive {
		return errors.New("terminal has exited")
	}
	t.delivered = append(t.delivered, text)
	return nil
}

func (a *Adapter) SendInput(_ context.Context, run, address string, input adapter.TerminalInput) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(address)
	if err != nil {
		return "", err
	}
	if !t.alive || t.job.Run != run || t.last != adapter.Blocked || !input.Valid() {
		return "", errors.New("cannot type into terminal")
	}
	return "터미널에서 확인 필요\n\n> " + input.Key, nil
}

func (a *Adapter) Adopt(_ context.Context, address, run string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(address)
	if err != nil {
		return err
	}
	if !t.alive {
		return errors.New("terminal has exited")
	}
	t.job.Run = run
	return nil
}

func (a *Adapter) Cancel(_ context.Context, address string) error {
	a.mu.Lock()
	err := a.cancelErr
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.Exit(address)
	return nil
}

// Evict ends and removes the live terminals of a run.
func (a *Adapter) Evict(_ context.Context, issue, run string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.terminals {
		if t.job.Issue == issue && t.job.Run == run && t.alive {
			t.alive = false
			close(t.done)
			t.removed = true
		}
	}
	return nil
}

// Remove marks the ended terminals of an issue (or of one run) removed; they
// stay listed.
func (a *Adapter) Remove(_ context.Context, issue, run string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.terminals {
		if t.job.Issue != issue || (run != "" && t.job.Run != run) {
			continue
		}
		if t.alive {
			if run != "" {
				return errors.New("terminal is still live")
			}
			continue
		}
		t.removed = true
	}
	return nil
}

func (a *Adapter) Watch(ctx context.Context, _, address string) (<-chan adapter.Event, error) {
	a.mu.Lock()
	t, ok := a.terminals[address]
	a.mu.Unlock()
	out := make(chan adapter.Event, 1)
	if !ok {
		out <- adapter.Event{Kind: adapter.Exited, Detail: "unknown terminal"}
		close(out)
		return out, nil
	}
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.done:
				select {
				case out <- adapter.Event{Kind: adapter.Exited}:
				case <-ctx.Done():
				}
				return
			case event := <-t.events:
				select {
				case out <- event:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// Exit ends a terminal as if the agent quit.
func (a *Adapter) Exit(address string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.terminals[address]; ok && t.alive {
		t.alive = false
		close(t.done)
	}
}

// Emit sends an event to the current watcher of a terminal.
func (a *Adapter) Emit(address string, event adapter.Event) {
	a.mu.Lock()
	t, ok := a.terminals[address]
	a.mu.Unlock()
	if ok {
		t.last = event.Kind
		t.events <- event
	}
}

// Terminal describes one started terminal.
type Terminal struct {
	Address   string
	Job       adapter.Job
	Alive     bool
	Removed   bool
	Delivered []string
}

// Terminals lists every terminal ever started, for assertions.
func (a *Adapter) Terminals() []Terminal {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Terminal, 0, len(a.terminals))
	for address, t := range a.terminals {
		out = append(out, Terminal{Address: address, Job: t.job, Alive: t.alive, Removed: t.removed, Delivered: append([]string(nil), t.delivered...)})
	}
	return out
}

// SetScreen sets what Screen returns for a terminal.
func (a *Adapter) SetScreen(address, text string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.terminals[address]; ok {
		t.screen = text
	}
}

// Screen reads the text set with SetScreen.
func (a *Adapter) Screen(_ context.Context, address string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, err := a.get(address)
	if err != nil {
		return "", err
	}
	return adapter.TailScreen(t.screen), nil
}
