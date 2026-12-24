package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/ade"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/github"
	"my-ticket/server/internal/trust"
)

// Runner holds one runner's settings. Zero durations take the SPEC defaults.
type Runner struct {
	URL   string
	Token string
	Name  string
	Tool  string
	ADEs  []string
	// Workspace is the runner workspace, "" for the default runner, which owns
	// the branches made before branch owners were recorded.
	Workspace string
	// Env is runner.toml's [env] with ~ expanded. The agents, model
	// detection, trust registration, git, gh and the project commands of this
	// runner see it; it never reaches the server or the log.
	Env ade.Env
	// Version is this binary's build version, reported to the server on connect (SPEC §19).
	Version string
	State   State
	Adapter adapter.Adapter
	Finish  FinishFunc
	// GitHub runs gh for pull requests; the zero value uses the gh in PATH.
	GitHub *github.Client
	// Trust names the ADE settings files a repository is trusted in; the zero
	// value registers nothing.
	Trust trust.Files
	Log   *slog.Logger
	// PingEvery is the heartbeat interval (30s); Timeout is how long the
	// server may stay silent before the runner reconnects (90s).
	PingEvery time.Duration
	Timeout   time.Duration
	// Backoff is the first reconnect delay; it doubles up to MaxBackoff.
	Backoff    time.Duration
	MaxBackoff time.Duration
	// IdleAfter is how long an agent may sit idle before the server hears
	// of it (30s), so a pause between steps is not taken for a stop.
	IdleAfter time.Duration
	// ScreenEvery is how often a working agent's terminal screen is read for
	// the live view (3s).
	ScreenEvery time.Duration
	HTTPClient  *http.Client
	// HomeDir overrides the home folder for directory browsing.
	HomeDir string

	// Commands is runner.toml's command.<ade>; model detection asks an ADE the
	// way a run starts it. ModelExec replaces running them, for tests.
	Commands  map[string][]string
	ModelExec ade.Exec
	// detecting keeps two model detections from running at once.
	detecting sync.Mutex

	listDirectories func(context.Context, string, string) (*DirectoryListing, error)
	mu              sync.Mutex
	directoryReads  map[string]*directoryRead
	// live is the connected session, which finish steps report through
	// when they end after a reconnect.
	live *session
	// finishing holds runs whose finish steps are under way, so a finish
	// sent again after a reconnect does not run them twice at once, and a
	// cancel can stop steps before the merge.
	finishing map[string]context.CancelFunc
	// publishing is the same for runs whose pull request is being opened.
	publishing map[string]bool
	// repos serializes the finish steps of runs that share a repository:
	// they merge into, push and deploy from the same checkout.
	repos map[string]*sync.Mutex
	// trusting serializes trust registrations, which edit the same files.
	trusting sync.Mutex
	// removing keeps terminal removals one at a time: a reconnect may bring
	// many at once.
	removing sync.Mutex
	// PollEvery is how often open pull requests are checked on GitHub (60s);
	// it grows up to MaxPollEvery while GitHub limits the calls.
	PollEvery    time.Duration
	MaxPollEvery time.Duration
}

func (r *Runner) defaults() {
	if r.PingEvery == 0 {
		r.PingEvery = 30 * time.Second
	}
	if r.Timeout == 0 {
		r.Timeout = 90 * time.Second
	}
	if r.Backoff == 0 {
		r.Backoff = time.Second
	}
	if r.MaxBackoff == 0 {
		r.MaxBackoff = 30 * time.Second
	}
	if r.IdleAfter == 0 {
		r.IdleAfter = 30 * time.Second
	}
	if r.PollEvery == 0 {
		r.PollEvery = time.Minute
	}
	if r.MaxPollEvery == 0 {
		r.MaxPollEvery = 15 * time.Minute
	}
	if r.Log == nil {
		r.Log = slog.Default()
	}
	if len(r.Env) > 0 {
		r.Log = slog.New(redactHandler{r.Log.Handler(), r.Env})
	}
	if r.Finish == nil {
		r.Finish = Finish
	}
	if r.GitHub == nil {
		r.GitHub = &github.Client{Env: r.Env}
	}
}

func (r *Runner) branchOwner(job Job) branchOwner {
	return branchOwner{server: r.URL, legacy: r.Workspace == "", prior: job.Brief.Previous != nil, githubRepo: job.Brief.GithubRepo, wait: 10 * time.Second}
}

// WebSocketURL turns the server URL into the runner socket address.
func WebSocketURL(server string) (string, error) {
	server = strings.TrimRight(server, "/")
	switch {
	case strings.HasPrefix(server, "https://"):
		return "wss://" + strings.TrimPrefix(server, "https://") + "/api/runner/ws", nil
	case strings.HasPrefix(server, "http://"):
		return "ws://" + strings.TrimPrefix(server, "http://") + "/api/runner/ws", nil
	}
	return "", errors.New("server URL must start with http:// or https://")
}

// Run keeps a connection to the server until ctx ends. Agents keep running
// while it is disconnected; the next hello reconciles their state.
func (r *Runner) Run(ctx context.Context) error {
	r.defaults()
	if r.Adapter == nil {
		return errors.New("runner has no adapter")
	}
	// Every git and project command below runs under this context.
	ctx = withEnv(ctx, r.Env)
	delay := r.Backoff
	for {
		connected, err := r.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if connected {
			delay = r.Backoff
		}
		r.Log.Warn("runner disconnected", "error", err, "retry", delay)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay = min(delay*2, r.MaxBackoff)
	}
}

type session struct {
	r  *Runner
	ws *websocket.Conn
	// base outlives the connection; finish steps run under it.
	base    context.Context
	ctx     context.Context
	mu      sync.Mutex
	watches map[string]context.CancelFunc
	// inputMu orders idle reports against delivered events: an idle stretch
	// that began before news or an answer reached the terminal must not
	// reach the server after it, or it undoes the run's resume.
	inputMu sync.Mutex
	inputs  map[string]uint64
	// pulls are the pull requests the server asked to check; pullKick says the
	// list changed, so the next check need not wait for the timer.
	pulls    []WatchedPR
	pullKick chan struct{}
	// noScreen is set once the server answered a screen with "unknown message
	// type": it is older than the live view.
	noScreen atomic.Bool
}

func (r *Runner) session(ctx context.Context) (bool, error) {
	address, err := WebSocketURL(r.URL)
	if err != nil {
		return false, err
	}
	header := http.Header{}
	header.Set("Authorization", "Bearer "+r.Token)
	dialCtx, cancelDial := context.WithTimeout(ctx, r.Timeout)
	ws, resp, err := websocket.Dial(dialCtx, address, &websocket.DialOptions{HTTPHeader: header, HTTPClient: r.HTTPClient})
	cancelDial()
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			// A disabled account is refused like a deleted runner (SPEC §13.1); registering again does not help then.
			return false, errors.New("runner token rejected: the runner was deleted or its account is disabled; if it was deleted, run mt runner register")
		}
		return false, fmt.Errorf("connect to server: %w", err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &session{r: r, ws: ws, base: ctx, ctx: sctx, watches: map[string]context.CancelFunc{}, inputs: map[string]uint64{}, pullKick: make(chan struct{}, 1)}
	r.mu.Lock()
	r.live = s
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		if r.live == s {
			r.live = nil
		}
		r.mu.Unlock()
	}()

	files, err := r.State.List()
	if err != nil {
		return true, err
	}
	hello := Message{T: TypeHello, Name: r.Name, Tool: r.Tool, ADEs: r.ADEs, Version: r.Version}
	for _, file := range files {
		hello.Runs = append(hello.Runs, LocalRun{Run: file.Run, Terminal: file.Terminal})
	}
	if err := s.send(hello); err != nil {
		return true, err
	}
	r.Log.Info("runner connected", "server", r.URL, "runs", len(files))
	go s.reportModels()
	for _, file := range files {
		if file.Terminal != "" && !file.Ended {
			s.watch(file.Run, file.Terminal, false)
		}
	}
	go s.pollPullRequests()
	go func() {
		ticker := time.NewTicker(r.PingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-ticker.C:
				if err := s.send(Message{T: TypePing}); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		readCtx, cancelRead := context.WithTimeout(sctx, r.Timeout)
		var msg Message
		err := wsjson.Read(readCtx, ws, &msg)
		cancelRead()
		if err != nil {
			return true, fmt.Errorf("read from server: %w", err)
		}
		s.handle(msg)
	}
}

func (s *session) send(msg Message) error {
	s.r.redact(&msg)
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, s.ws, msg); err != nil {
		return fmt.Errorf("send %s: %w", msg.T, err)
	}
	return nil
}

func (s *session) report(msg Message) {
	if err := s.send(msg); err != nil {
		s.r.Log.Warn("report to server", "run", msg.Run, "error", err)
	}
}

// report sends through whichever session is connected now. Without one the
// message is lost; the next hello and the server's finish recover from that.
func (r *Runner) report(msg Message) {
	r.mu.Lock()
	s := r.live
	r.mu.Unlock()
	if s == nil {
		r.Log.Warn("report to server: not connected", "run", msg.Run, "type", msg.T)
		return
	}
	s.report(msg)
}

func (s *session) handle(msg Message) {
	switch msg.T {
	case TypePong:
	case TypeStart:
		if !validJob(msg.Job) {
			s.r.Log.Warn("ignore invalid start")
			return
		}
		s.start(*msg.Job, msg.Token)
	case TypeCancel:
		s.cancel(msg.Run)
	case TypeDeliver:
		s.deliver(msg.Run, msg.Body, msg.Event)
	case TypeTerminalInput:
		s.sendInput(msg)
	case TypeFinish:
		if !validJob(msg.Job) {
			s.r.Log.Warn("ignore invalid finish")
			return
		}
		s.finish(*msg.Job)
	case TypeApprove:
		if !validJob(msg.Job) {
			s.r.Log.Warn("ignore invalid approve")
			return
		}
		s.approve(*msg.Job)
	case TypeOpenPR:
		if !validJob(msg.Job) {
			s.r.Log.Warn("ignore invalid open_pr")
			return
		}
		s.openPR(*msg.Job, msg.Body)
	case TypeRemove:
		if !runID.MatchString(msg.Run) || !issueKey.MatchString(msg.Issue) {
			s.r.Log.Warn("ignore invalid remove")
			return
		}
		go s.remove(msg.Run, msg.Issue)
	case TypeCleanup:
		if !validJob(msg.Job) {
			s.r.Log.Warn("ignore invalid cleanup")
			return
		}
		go s.tidy(*msg.Job, "")
	case TypeCleanupClosed:
		if !validJob(msg.Job) || (msg.State != "canceled" && msg.State != "failed") {
			s.r.Log.Warn("ignore invalid closed cleanup")
			return
		}
		go s.tidy(*msg.Job, msg.State)
	case TypeWatchPRs:
		s.watchPullRequests(msg.PRs)
	case TypeRemote:
		go s.remote(msg)
	case TypeDirectories:
		go s.directories(msg)
	case TypeDetect:
		go s.reportModels()
	case TypeTrust:
		go s.trust(msg)
	case TypeBranch:
		go s.checkBranch(msg)
	case TypeError:
		if msg.Error == "unknown message type" {
			s.noScreen.Store(true)
		}
		s.r.Log.Warn("server error", "run", msg.Run, "error", msg.Error)
	default:
		s.r.Log.Warn("ignore unknown message", "type", msg.T)
	}
}

func (s *session) start(job Job, token string) {
	r := s.r
	fail := func(reason string) {
		// A disconnected start is reconciled on hello, including terminals not yet saved.
		if s.ctx.Err() != nil {
			return
		}
		r.Log.Warn("run failed to start", "run", job.Run, "issue", job.Issue, "reason", reason)
		if err := r.State.Remove(job.Run); err != nil {
			r.Log.Warn("remove run file", "run", job.Run, "error", err)
		}
		s.report(Message{T: TypeState, Run: job.Run, State: "failed", Error: reason})
	}
	worktree := r.State.Worktree(job.Issue)
	if job.Resume != nil && s.resume(job, token, worktree) {
		return
	}
	if file, err := r.State.Load(job.Run); err == nil && file.Terminal != "" {
		// The server re-sent a start it could not confirm; keep the live terminal.
		file.Token, file.URL = token, r.URL
		if err := r.State.Save(file); err != nil {
			fail("상태 파일 쓰기 실패: " + err.Error())
			return
		}
		s.report(Message{T: TypeState, Run: job.Run, State: "running", Terminal: file.Terminal})
		s.watch(job.Run, file.Terminal, false)
		return
	}
	if reason := checkRepo(s.ctx, job.Repo, worktree); reason != "" {
		fail(reason)
		return
	}
	carriedOver, reason := prepareWorktree(s.ctx, job.Repo, worktree, job.Branch, job.BaseBranch, r.branchOwner(job))
	if reason != "" {
		fail(reason)
		return
	}
	if job.Brief.Previous != nil && !carriedOver {
		job.Brief.CodeMissing = true
	}
	file := RunFile{
		Run: job.Run, Issue: job.Issue, URL: r.URL, Token: token, Repo: job.Repo,
		Worktree: worktree, Branch: job.Branch, BaseBranch: job.BaseBranch,
	}
	if err := r.State.Save(file); err != nil {
		fail("상태 파일 쓰기 실패: " + err.Error())
		return
	}
	// A runner that died after the tool started the terminal and before its
	// address was saved leaves an agent with a revoked token under this name.
	if err := r.Adapter.Evict(s.ctx, job.Issue, job.Run); err != nil {
		fail("남은 터미널 닫기 실패: " + err.Error())
		return
	}
	terminal, err := r.Adapter.Start(s.ctx, adapter.Job{
		Run: job.Run, Issue: job.Issue, ADE: job.ADE, Model: job.Model, Effort: job.Effort, Mode: job.Mode,
		Title: job.title(), Attempt: job.Attempt, Worktree: worktree, Message: FirstMessage(job),
		TrustFolder: s.trustRun(job, worktree),
	})
	if err != nil {
		fail("실행 도구 시작 실패: " + err.Error())
		return
	}
	file.Terminal = terminal
	if err := r.State.Save(file); err != nil {
		r.Log.Warn("save terminal", "run", job.Run, "error", err)
	}
	r.Log.Info("run started", "run", job.Run, "issue", job.Issue, "terminal", terminal)
	s.report(Message{T: TypeState, Run: job.Run, State: "running", Terminal: terminal})
	s.watch(job.Run, terminal, true)
}

// resume continues a rework in the previous attempt's terminal (SPEC §8.6):
// the new run takes over the terminal and the change request is typed into
// it. It returns false when the terminal is gone and a new one must start.
func (s *session) resume(job Job, token, worktree string) bool {
	r := s.r
	old := job.Resume
	// The old run's token is revoked; mt must find only the new run's file.
	s.unwatch(old.Run)
	if err := r.State.Remove(old.Run); err != nil {
		r.Log.Warn("remove run file", "run", old.Run, "error", err)
	}
	if err := r.Adapter.Adopt(s.ctx, old.Terminal, job.Run); err != nil {
		r.Log.Info("previous terminal not reusable", "run", job.Run, "terminal", old.Terminal, "error", err)
		// Its name must be free for the new terminal.
		if err := r.Adapter.Cancel(s.ctx, old.Terminal); err != nil {
			r.Log.Warn("cancel previous terminal", "run", job.Run, "error", err)
		}
		return false
	}
	file := RunFile{
		Run: job.Run, Issue: job.Issue, URL: r.URL, Token: token, Repo: job.Repo,
		Worktree: worktree, Branch: job.Branch, BaseBranch: job.BaseBranch, Terminal: old.Terminal,
	}
	if err := r.State.Save(file); err != nil {
		s.report(Message{T: TypeState, Run: job.Run, State: "failed", Error: "상태 파일 쓰기 실패: " + err.Error()})
		return true
	}
	// Running first: the agent may call mt done as soon as it reads the request.
	s.report(Message{T: TypeState, Run: job.Run, State: "running", Terminal: old.Terminal})
	s.watch(job.Run, old.Terminal, false)
	if err := r.Adapter.Deliver(s.ctx, old.Terminal, brief.Rework(job.Brief.Feedback)); err != nil {
		s.report(Message{T: TypeState, Run: job.Run, State: "failed", Error: "전달 실패: " + err.Error()})
		s.cancel(job.Run)
		return true
	}
	r.Log.Info("run resumed", "run", job.Run, "issue", job.Issue, "terminal", old.Terminal)
	return true
}

func (job Job) title() string { return cmp.Or(job.Brief.Issue.Title, job.Title) }

// FirstMessage assembles the agent's first prompt; it is the same for every ADE.
func FirstMessage(job Job) string {
	b := job.Brief
	if b.Issue.Key == "" {
		b.Issue = brief.Issue{Key: job.Issue, Title: job.Title, Description: job.Description}
	}
	return brief.FirstMessage(b)
}

// watch follows a run's terminal. fresh is set for a terminal this session
// just started: its agent has not worked yet, so an idle before the first
// working state is the ADE starting up, not a stop.
func (s *session) watch(run, terminal string, fresh bool) {
	s.mu.Lock()
	if _, ok := s.watches[run]; ok {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.watches[run] = cancel
	s.mu.Unlock()
	events, err := s.r.Adapter.Watch(ctx, run, terminal)
	if err != nil {
		s.r.Log.Warn("watch terminal", "run", run, "error", err)
		s.unwatch(run)
		return
	}
	go s.follow(ctx, run, terminal, events, fresh)
}

// idleReports caps reports per idle stretch: one to get the reminder, one
// more to end a run whose agent did not react to it.
const idleReports = 2

func (s *session) follow(ctx context.Context, run, terminal string, events <-chan adapter.Event, fresh bool) {
	// The first status after (re)watching is always reported so the
	// server catches up with changes made while the runner was away.
	last := ""
	worked := !fresh
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var idle <-chan time.Time
	// While the agent works its screen is read every ScreenEvery; going idle or blocked sends one last look.
	screen := s.newScreenPoller(run, terminal)
	var screenTick <-chan time.Time
	var screenTicker *time.Ticker
	stopScreen := func() {
		if screenTicker != nil {
			screenTicker.Stop()
			screenTicker, screenTick = nil, nil
			screen.poll(ctx)
		}
	}
	defer func() {
		if screenTicker != nil {
			screenTicker.Stop()
		}
	}()
	reports := 0
	var since uint64
	stopIdle := func() {
		timer.Stop()
		idle = nil
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-screenTick:
			screen.poll(ctx)
		case <-idle:
			// The server decides: it ignores runs that wait for an answer
			// or have called mt done, reminds once, then fails the run.
			idle = nil
			if !s.reportIdle(run, since) {
				// Input arrived since the agent went idle; its next idle starts over.
				continue
			}
			if reports++; reports < idleReports {
				timer.Reset(s.r.IdleAfter)
				idle = timer.C
			}
		case event, ok := <-events:
			if !ok {
				return
			}
			switch event.Kind {
			case adapter.Exited:
				s.report(Message{T: TypeExited, Run: run})
				return
			case adapter.Failed:
				stopScreen()
				reason := event.Detail
				if strings.TrimSpace(reason) == "" {
					reason = "ADE 오류"
				}
				s.report(Message{T: TypeState, Run: run, State: "failed", Error: reason})
				// The server treats a failed report as cleaned up on this side.
				s.cancel(run)
				return
			case adapter.Blocked:
				stopScreen()
				stopIdle()
				// Each new ask is reported; a dialog can follow another.
				last = "waiting"
				s.report(Message{T: TypeState, Run: run, State: "waiting", Body: event.Detail})
			case adapter.Working, adapter.Idle:
				if last != "running" {
					last = "running"
					s.report(Message{T: TypeState, Run: run, State: "running"})
				}
				if event.Kind == adapter.Working {
					worked = true
					stopIdle()
					if screen != nil && screenTicker == nil {
						screenTicker = time.NewTicker(s.r.screenEvery())
						screenTick = screenTicker.C
						screen.poll(ctx)
					}
				} else {
					stopScreen()
				}
				if event.Kind == adapter.Idle && worked && idle == nil {
					reports = 0
					since = s.inputSeen(run)
					timer.Reset(s.r.IdleAfter)
					idle = timer.C
				}
			}
		}
	}
}

func (s *session) unwatch(run string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel, ok := s.watches[run]; ok {
		cancel()
		delete(s.watches, run)
	}
	s.inputMu.Lock()
	delete(s.inputs, run)
	s.inputMu.Unlock()
}

func (s *session) cancel(run string) {
	s.unwatch(run)
	s.r.mu.Lock()
	cancelFinish := s.r.finishing[run]
	s.r.mu.Unlock()
	if cancelFinish != nil {
		cancelFinish()
		return
	}
	s.r.end(s.ctx, run)
}

// end closes a run's terminal and forgets the run. A terminal that would not
// close keeps the run file, marked ended: the next hello reports it, and the
// server's cancel tries again. The worktree stays so the branch can be
// inspected or reworked.
func (r *Runner) end(ctx context.Context, run string) {
	file, err := r.State.Load(run)
	if err != nil {
		return
	}
	// Without an address the runner died between starting the terminal and
	// saving it; the terminal may still be there under the run's label.
	if file.Terminal != "" {
		err = r.Adapter.Cancel(ctx, file.Terminal)
	} else {
		err = r.Adapter.Evict(ctx, file.Issue, run)
	}
	if err != nil {
		r.Log.Warn("cancel terminal", "run", run, "error", err)
		file.Ended = true
		if err := r.State.Save(file); err != nil {
			r.Log.Warn("save run file", "run", run, "error", err)
		}
		return
	}
	if err := r.State.Remove(run); err != nil {
		r.Log.Warn("remove run file", "run", run, "error", err)
	}
	r.Log.Info("run ended", "run", run, "issue", file.Issue)
}

// remove deletes the ended terminals of a run nobody needs to read anymore
// (SPEC §8.6). A terminal that would not close before keeps its run file;
// it is closed first. Without the confirmation the server asks again on the
// next connection.
func (s *session) remove(run, issue string) {
	r := s.r
	r.removing.Lock()
	defer r.removing.Unlock()
	if _, err := r.State.Load(run); err == nil {
		s.cancel(run)
		if _, err := r.State.Load(run); err == nil {
			r.Log.Warn("remove terminals: terminal did not close", "run", run)
			return
		}
	}
	if err := r.Adapter.Remove(s.ctx, issue, run); err != nil {
		r.Log.Warn("remove terminals", "run", run, "issue", issue, "error", err)
		return
	}
	s.report(Message{T: TypeRemoved, Run: run})
}

// tidy removes the worktree and branch a succeeded run left behind when its
// cleanup failed, or the worktree of a canceled/failed run once its issue is
// closed (deleting the branch only if already merged, SPEC §8.4, §8.6).
func (s *session) tidy(job Job, state string) {
	r := s.r
	if job.Repo == "" || job.Branch == "" {
		r.Log.Warn("cleanup: no repository or branch", "run", job.Run)
		return
	}
	unlock := r.lockRepo(s.ctx, job.Repo)
	defer unlock()
	files, err := r.State.List()
	if err != nil {
		r.Log.Warn("cleanup: list runs", "run", job.Run, "error", err)
		return
	}
	for _, file := range files {
		if file.Issue == job.Issue && file.Run != job.Run && !file.Ended {
			r.Log.Warn("cleanup: another run of the issue works there", "run", job.Run, "other", file.Run)
			return
		}
	}
	worktree := r.State.Worktree(job.Issue)
	body := "" // the server words a plain success
	held, err := dirty(s.ctx, worktree)
	if err != nil {
		r.Log.Warn("cleanup", "run", job.Run, "error", err)
		return
	}
	if held {
		keep(worktree, func(line string) { body = line })
	} else if state == "canceled" || state == "failed" {
		body, err = cleanupClosed(s.ctx, job.Repo, worktree, job.Branch, job.BaseBranch)
		if err != nil {
			r.Log.Warn("cleanup", "run", job.Run, "error", err)
			return
		}
	} else if err := cleanup(s.ctx, job.Repo, worktree, job.Branch); err != nil {
		r.Log.Warn("cleanup", "run", job.Run, "error", err)
		return
	}
	s.report(Message{T: TypeCleaned, Run: job.Run, Body: body})
}

func (s *session) deliver(run, body, event string) {
	file, err := s.r.State.Load(run)
	if err == nil && file.Terminal == "" {
		err = errors.New("run has no terminal")
	}
	if err == nil {
		err = s.r.Adapter.Deliver(s.ctx, file.Terminal, body)
	}
	if err != nil {
		s.r.Log.Warn("deliver to terminal", "run", run, "error", err)
		// The event lets the server hand it over again later.
		s.report(Message{T: TypeError, Run: run, Error: "전달 실패: " + err.Error(), Event: event})
		return
	}
	if event != "" {
		// The runner's own nudge is not new input: the idle stretch it
		// belongs to must still end the run if the agent ignores it.
		s.inputMu.Lock()
		s.inputs[run]++
		s.report(Message{T: TypeDelivered, Run: run, Event: event})
		s.inputMu.Unlock()
	}
}

func (s *session) sendInput(msg Message) {
	deadline := time.UnixMilli(msg.Deadline)
	if limit := time.Now().Add(8 * time.Second); deadline.After(limit) {
		deadline = limit
	}
	ctx, cancel := context.WithDeadline(s.ctx, deadline)
	defer cancel()
	reply := Message{T: TypeTerminalInput, ID: msg.ID, Run: msg.Run}
	file, err := s.r.State.Load(msg.Run)
	if ctx.Err() != nil || err != nil || file.Ended || file.Terminal == "" || file.Terminal != msg.Terminal || msg.Input == nil || !msg.Input.Valid() {
		reply.Error = "terminal input unavailable"
	} else {
		reply.Body, err = s.r.Adapter.SendInput(ctx, msg.Run, file.Terminal, *msg.Input)
		if err != nil {
			reply.Error = "terminal refused input"
		}
	}
	s.report(reply)
}

// inputSeen counts the news and answers delivered to a run's terminal.
func (s *session) inputSeen(run string) uint64 {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	return s.inputs[run]
}

// reportIdle sends an idle report unless input was delivered after the idle
// stretch began.
func (s *session) reportIdle(run string, since uint64) bool {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.inputs[run] != since {
		return false
	}
	s.report(Message{T: TypeIdle, Run: run})
	return true
}

// finish ends the agent's part and runs the finish steps in the background:
// a test or deploy command may take minutes, and the socket must keep
// serving other runs meanwhile.
func (s *session) finish(job Job) {
	r := s.r
	r.mu.Lock()
	if r.finishing == nil {
		r.finishing = map[string]context.CancelFunc{}
	}
	_, busy := r.finishing[job.Run]
	var finishCtx context.Context
	var finishCancel context.CancelFunc
	if !busy {
		finishCtx, finishCancel = context.WithCancel(s.base)
		r.finishing[job.Run] = finishCancel
	}
	r.mu.Unlock()
	if busy {
		return
	}
	// Its terminal must not touch the worktree while it is merged and removed.
	s.unwatch(job.Run)
	go func() {
		defer func() {
			finishCancel()
			r.mu.Lock()
			delete(r.finishing, job.Run)
			r.mu.Unlock()
		}()
		ctx := finishCtx
		if file, err := r.State.Load(job.Run); err == nil && file.Terminal != "" && file.Failed == "" {
			if err := r.Adapter.Cancel(context.WithoutCancel(ctx), file.Terminal); err != nil {
				r.Log.Warn("cancel terminal", "run", job.Run, "error", err)
			}
		}
		output := func(body string) { r.report(Message{T: TypeOutput, Run: job.Run, Body: body}) }
		err := r.runFinish(ctx, job, output)
		if errors.Is(err, errFinishCanceled) {
			if err := r.State.Remove(job.Run); err != nil {
				r.Log.Warn("remove run file", "run", job.Run, "error", err)
			}
			return
		}
		left, ok := onlyLeftover(err)
		if err != nil && !ok {
			r.report(Message{T: TypeState, Run: job.Run, State: "failed", Error: "완료 단계 실패: " + err.Error()})
			return
		}
		// Done issues keep no terminals; a failed or canceled one stays
		// until then so its screen can be read.
		if err := r.Adapter.Remove(context.WithoutCancel(ctx), job.Issue, ""); err != nil {
			r.Log.Warn("remove terminals", "issue", job.Issue, "error", err)
		}
		// A failed cleanup rides on the success: the server asks for it again.
		done := Message{T: TypeState, Run: job.Run, State: "succeeded"}
		if left != nil {
			done.Error = left.Error()
		}
		r.report(done)
	}()
}

// runFinish runs the finish steps of a run, one run per repository at a
// time. The outcome is kept in the run file until the server confirms it
// with a cancel, so a finish sent again after a lost report repeats it: a
// failure, where by then the merge may be in and the branch gone, which
// would look like success; and a success, whose steps must not run twice.
// A leftover error is a success whose cleanup failed.
func (r *Runner) runFinish(ctx context.Context, job Job, output func(string)) error {
	if file, err := r.State.Load(job.Run); err == nil && file.Failed != "" {
		return errors.New(file.Failed)
	} else if err == nil && file.Succeeded {
		if file.Leftover != "" {
			return &leftover{errors.New(file.Leftover)}
		}
		return nil
	}
	unlock := r.lockRepo(ctx, job.Repo)
	defer unlock()
	if ctx.Err() != nil {
		return errFinishCanceled
	}
	worktree := r.State.Worktree(job.Issue)
	finish := r.Finish
	if job.Brief.PullRequest && !job.Brief.IntoParent {
		// A pull request is merged with gh, not with git.
		finish = r.finishPullRequest
	}
	err := sameRepo(ctx, job.Repo, worktree)
	if err == nil {
		err = finish(ctx, job, worktree, output)
	}
	if errors.Is(err, errFinishCanceled) {
		return err
	}
	file := r.runFile(job)
	file.Ended, file.Terminal = true, ""
	if left, ok := onlyLeftover(err); err == nil || ok {
		file.Succeeded = true
		if left != nil {
			file.Leftover = left.Error()
		}
	} else {
		file.Failed = err.Error()
	}
	if err := r.State.Save(file); err != nil {
		r.Log.Warn("save run file", "run", job.Run, "error", err)
	}
	return err
}

// runFile is a run's file, or a new one for a run the runner has no file of.
func (r *Runner) runFile(job Job) RunFile {
	if file, err := r.State.Load(job.Run); err == nil {
		return file
	}
	return RunFile{
		Run: job.Run, Issue: job.Issue, URL: r.URL, Repo: job.Repo,
		Worktree: r.State.Worktree(job.Issue), Branch: job.Branch, BaseBranch: job.BaseBranch,
	}
}

// lockRepo waits until no other finish works in repo's repository.
func (r *Runner) lockRepo(ctx context.Context, repo string) func() {
	key := resolved(repo)
	if dir, err := commonDir(ctx, repo); err == nil {
		key = dir
	}
	r.mu.Lock()
	if r.repos == nil {
		r.repos = map[string]*sync.Mutex{}
	}
	lock := r.repos[key]
	if lock == nil {
		lock = &sync.Mutex{}
		r.repos[key] = lock
	}
	r.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// approve hands an approval to a scope `deploy` bot, which merges by itself
// (SPEC §8.6): "승인됨" goes into its terminal, or a new terminal starts in
// the same worktree with the approval in its first message.
func (s *session) approve(job Job) {
	r := s.r
	file, err := r.State.Load(job.Run)
	if err != nil {
		s.report(Message{T: TypeState, Run: job.Run, State: "failed", Error: "러너에 실행 정보 없음"})
		return
	}
	if file.Terminal != "" && r.Adapter.Adopt(s.ctx, file.Terminal, job.Run) == nil {
		if err := r.Adapter.Deliver(s.ctx, file.Terminal, brief.Approval(job.Brief)); err != nil {
			// The server sends it again a little later.
			s.report(Message{T: TypeError, Run: job.Run, Error: "전달 실패: " + err.Error(), Event: EventApproval})
			return
		}
		s.report(Message{T: TypeApproved, Run: job.Run, Terminal: file.Terminal})
		return
	}
	s.unwatch(job.Run)
	if file.Terminal != "" {
		// Its name must be free for the new terminal.
		if err := r.Adapter.Cancel(s.ctx, file.Terminal); err != nil {
			r.Log.Warn("cancel previous terminal", "run", job.Run, "error", err)
		}
	}
	fail := func(reason string) {
		if err := r.State.Remove(job.Run); err != nil {
			r.Log.Warn("remove run file", "run", job.Run, "error", err)
		}
		s.report(Message{T: TypeState, Run: job.Run, State: "failed", Error: reason})
	}
	if _, reason := prepareWorktree(s.ctx, job.Repo, file.Worktree, job.Branch, job.BaseBranch, r.branchOwner(job)); reason != "" {
		fail(reason)
		return
	}
	terminal, err := r.Adapter.Start(s.ctx, adapter.Job{
		Run: job.Run, Issue: job.Issue, ADE: job.ADE, Model: job.Model, Effort: job.Effort, Mode: job.Mode,
		Title: job.title(), Attempt: job.Attempt, Worktree: file.Worktree, Message: FirstMessage(job),
	})
	if err != nil {
		fail("실행 도구 시작 실패: " + err.Error())
		return
	}
	file.Terminal = terminal
	if err := r.State.Save(file); err != nil {
		r.Log.Warn("save terminal", "run", job.Run, "error", err)
	}
	r.Log.Info("approved run restarted", "run", job.Run, "issue", job.Issue, "terminal", terminal)
	s.report(Message{T: TypeApproved, Run: job.Run, Terminal: terminal})
	s.watch(job.Run, terminal, true)
}
