// Package hub is the server side of runner connections (SPEC §8.4). Runners
// dial in; the hub hands them starting runs and relays cancel and finish.
package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/github"
	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/runner"
	mtsync "my-ticket/server/internal/sync"
)

// Hub tracks connected runners. Zero durations take the SPEC defaults.
type Hub struct {
	conn    *sql.DB
	store   *mtsync.Store
	service *mutate.Service
	hash    func(string) []byte
	// Timeout closes a runner that stays silent this long (90s).
	Timeout time.Duration
	// SeenEvery throttles last_seen_at writes from 30s heartbeats to one a
	// minute, which keeps it fresher than the 90s disconnect threshold.
	SeenEvery time.Duration
	// RetryAfter is how long an answer, news or approval a terminal refused
	// waits before it is handed to the runner again (30s), at most
	// RetryLimit times per connection (5); the next connection starts over.
	RetryAfter time.Duration
	RetryLimit int
	Log        *slog.Logger

	mu             sync.Mutex
	sessions       map[string]*session
	remotes        map[string]remoteQuery
	terminalInputs map[string]*terminalInputQuery
	detects        detectWaiters
	kick           chan struct{}
}

// New builds a hub that shares the API's store, so commits wake it.
func New(conn *sql.DB, store *mtsync.Store, hash func(string) []byte) *Hub {
	h := &Hub{
		conn: conn, store: store, hash: hash,
		Timeout: 90 * time.Second, SeenEvery: 45 * time.Second, RetryAfter: 30 * time.Second, RetryLimit: 5, Log: slog.Default(),
		sessions: map[string]*session{}, remotes: map[string]remoteQuery{},
		terminalInputs: map[string]*terminalInputQuery{}, kick: make(chan struct{}, 1),
	}
	h.service = mutate.New(store).WithPresence(h)
	return h
}

// Connected lists the runners that said hello on a live connection
// (mutate.Presence). It reads only the hub's own sessions.
func (h *Hub) Connected() []string {
	ids := []string{}
	for _, s := range h.ready() {
		ids = append(ids, s.runner)
	}
	return ids
}

type session struct {
	runner string
	ws     *websocket.Conn
	ctx    context.Context
	tool   string
	ades   []string

	mu       sync.Mutex
	ready    bool
	live     map[string]bool
	finished map[string]bool
	// answered holds answer and news events sent on this connection; the runner
	// confirms each one, and a new connection sends unconfirmed ones again.
	answered map[string]bool
	// approved holds approvals sent on this connection, confirmed the same way.
	approved map[string]bool
	// opened holds runs whose pull request was asked for on this connection;
	// a new connection asks again until the pr report arrives.
	opened map[string]bool
	// watching is the pull request list the runner was last sent, so it hears
	// of changes only; a new connection starts without one.
	watching string
	// trusting holds trust requests sent on this connection; a new
	// connection sends unanswered ones again.
	trusting map[string]bool
	// branching holds the default branch checks sent on this connection.
	branching map[string]bool
	// removing holds runs whose terminals were asked to be removed on this
	// connection; a new connection asks again until the runner confirms.
	removing map[string]bool
	// tidying holds succeeded runs whose leftover worktree and branch were
	// asked to be cleaned up on this connection, confirmed the same way.
	tidying map[string]bool
	seen    time.Time
	// retries counts the refused deliveries handed over again, by event.
	retries map[string]int
}

func (s *session) send(msg runner.Message) error {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	if err := wsjson.Write(ctx, s.ws, msg); err != nil {
		return fmt.Errorf("send %s to runner: %w", msg.T, err)
	}
	return nil
}

func (s *session) holds(run string, value bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value {
		s.live[run] = true
	} else {
		delete(s.live, run)
		delete(s.finished, run)
	}
}

func (h *Hub) wake() {
	select {
	case h.kick <- struct{}{}:
	default:
	}
}

// Run dispatches until ctx ends. It rescans after every committed write and
// whenever a runner connects.
func (h *Hub) Run(ctx context.Context) {
	for {
		changed := h.store.Subscribe()
		if err := h.pass(ctx); err != nil && ctx.Err() == nil {
			h.Log.ErrorContext(ctx, "runner dispatch", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-h.kick:
		}
	}
}

func (h *Hub) ready() []*session {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []*session
	for _, s := range h.sessions {
		s.mu.Lock()
		if s.ready {
			out = append(out, s)
		}
		s.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b *session) int {
		if a.runner < b.runner {
			return -1
		}
		return 1
	})
	return out
}

func (h *Hub) pass(ctx context.Context) error {
	// Any write may leave an orchestrator waiting on sub-issues that send no news.
	if err := h.service.CheckStalls(ctx, h.conn); err != nil && ctx.Err() == nil {
		// Starting, finishing and delivering go on regardless.
		h.Log.ErrorContext(ctx, "check waiting orchestrators", "error", err)
	}
	// A runner that came or went changes which queued runs may take a slot.
	if err := h.service.ResumeQueue(ctx); err != nil {
		return err
	}
	sessions := h.ready()
	for _, s := range sessions {
		if err := h.follow(ctx, s); err != nil {
			return err
		}
	}
	return h.dispatch(ctx, sessions)
}

// follow relays cancel, finish and answers for runs a runner holds.
func (h *Hub) follow(ctx context.Context, s *session) error {
	answers, err := mutate.PendingAnswers(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, a := range answers {
		s.mu.Lock()
		due := s.live[a.Run] && !s.answered[a.Event]
		if due {
			s.answered[a.Event] = true
		}
		s.mu.Unlock()
		if !due {
			continue
		}
		if err := s.send(runner.Message{T: runner.TypeDeliver, Run: a.Run, Body: brief.Answer(a.Body), Event: a.Event}); err != nil {
			h.Log.WarnContext(ctx, "deliver answer to runner", "run", a.Run, "error", err)
		}
	}
	news, err := mutate.PendingNews(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, n := range news {
		s.mu.Lock()
		due := s.live[n.Run] && !s.answered[n.ID]
		if due {
			s.answered[n.ID] = true
		}
		s.mu.Unlock()
		if !due {
			continue
		}
		if err := s.send(runner.Message{T: runner.TypeDeliver, Run: n.Run, Body: n.Body, Event: n.ID}); err != nil {
			h.Log.WarnContext(ctx, "deliver news to runner", "run", n.Run, "error", err)
		}
	}
	approvals, err := mutate.PendingApprovals(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, run := range approvals {
		s.mu.Lock()
		due := s.live[run] && !s.approved[run]
		if due {
			s.approved[run] = true
		}
		s.mu.Unlock()
		if !due {
			continue
		}
		job, err := mutate.LoadJob(ctx, h.conn, run)
		if err != nil {
			return err
		}
		if err := s.send(runner.Message{T: runner.TypeApprove, Run: run, Job: wireJob(job)}); err != nil {
			h.Log.WarnContext(ctx, "deliver approval to runner", "run", run, "error", err)
		}
	}
	pulls, err := mutate.PendingPullRequests(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, w := range pulls {
		s.mu.Lock()
		due := s.live[w.Run] && !s.opened[w.Run]
		if due {
			s.opened[w.Run] = true
		}
		s.mu.Unlock()
		if !due {
			continue
		}
		job, err := mutate.LoadJob(ctx, h.conn, w.Run)
		if err != nil {
			return err
		}
		if err := s.send(runner.Message{T: runner.TypeOpenPR, Run: w.Run, Job: wireJob(job), Body: w.Summary}); err != nil {
			h.Log.WarnContext(ctx, "ask runner for pull request", "run", w.Run, "error", err)
		}
	}
	if err := h.askTrust(ctx, s); err != nil {
		return err
	}
	if err := h.askBranches(ctx, s); err != nil {
		return err
	}
	watched, err := mutate.WatchedPullRequests(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	follows := make([]runner.WatchedPR, 0, len(watched))
	for _, w := range watched {
		// The pull request stays in the repository it was opened in, even
		// when the project's GitHub repository changed since.
		var url sql.NullString
		if err := h.conn.QueryRowContext(ctx, `SELECT pr_url FROM runs WHERE id = ?`, w.Run).Scan(&url); err != nil {
			return fmt.Errorf("read pull request address: %w", err)
		}
		if repo, number, ok := github.PullRepo(url.String); ok && int64(number) == w.Number {
			w.Repo = repo
		}
		follows = append(follows, runner.WatchedPR{Run: w.Run, Repo: w.Repo, Number: w.Number})
	}
	key := mustJSON2(follows)
	s.mu.Lock()
	changed := key != s.watching && (s.watching != "" || len(follows) > 0)
	if changed {
		s.watching = key
	}
	s.mu.Unlock()
	if changed {
		if err := s.send(runner.Message{T: runner.TypeWatchPRs, PRs: follows}); err != nil {
			h.Log.WarnContext(ctx, "send watched pull requests", "runner", s.runner, "error", err)
		}
	}
	rows, err := h.conn.QueryContext(ctx, `SELECT id, state FROM runs WHERE runner_id = ? AND deleted_at IS NULL
		AND state IN ('finishing', 'succeeded', 'failed', 'canceled')`, s.runner)
	if err != nil {
		return fmt.Errorf("read runner runs: %w", err)
	}
	type row struct{ id, state string }
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.state); err != nil {
			rows.Close()
			return fmt.Errorf("scan runner run: %w", err)
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate runner runs: %w", err)
	}
	for _, r := range list {
		s.mu.Lock()
		live, finished := s.live[r.id], s.finished[r.id]
		s.mu.Unlock()
		if !live {
			continue
		}
		if r.state == "canceled" {
			// A rework keeps the terminal; its start takes it over.
			kept, err := mutate.HandedOver(ctx, h.conn, r.id)
			if err != nil {
				return err
			}
			if kept {
				continue
			}
		}
		if r.state != "finishing" {
			_ = h.store.SetScreen(r.id, "")
			s.holds(r.id, false)
			if err := s.send(runner.Message{T: runner.TypeCancel, Run: r.id}); err != nil {
				h.Log.WarnContext(ctx, "cancel run on runner", "run", r.id, "error", err)
			}
			continue
		}
		if finished {
			continue
		}
		job, err := mutate.LoadJob(ctx, h.conn, r.id)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.finished[r.id] = true
		s.mu.Unlock()
		if err := s.send(runner.Message{T: runner.TypeFinish, Run: r.id, Job: wireJob(job)}); err != nil {
			h.Log.WarnContext(ctx, "finish run on runner", "run", r.id, "error", err)
		}
	}
	cleanups, err := mutate.PendingCleanups(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, c := range cleanups {
		s.mu.Lock()
		// A run the runner still holds hears its cancel first.
		due := !s.live[c.Run] && !s.removing[c.Run]
		if due {
			s.removing[c.Run] = true
		}
		s.mu.Unlock()
		if !due {
			continue
		}
		if err := s.send(runner.Message{T: runner.TypeRemove, Run: c.Run, Issue: c.Issue}); err != nil {
			h.Log.WarnContext(ctx, "remove terminals on runner", "run", c.Run, "error", err)
		}
	}
	leftovers, err := mutate.PendingLeftovers(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, item := range leftovers {
		s.mu.Lock()
		due := !s.live[item.Run] && !s.tidying[item.Run]
		if due {
			s.tidying[item.Run] = true
		}
		s.mu.Unlock()
		if !due {
			continue
		}
		job, err := mutate.LoadJob(ctx, h.conn, item.Run)
		if err != nil {
			return err
		}
		kind := runner.TypeCleanup
		if item.State != "succeeded" {
			kind = runner.TypeCleanupClosed
		}
		if err := s.send(runner.Message{T: kind, Run: item.Run, State: item.State, Job: wireJob(job)}); err != nil {
			h.Log.WarnContext(ctx, "clean up worktree on runner", "run", item.Run, "error", err)
		}
	}
	return nil
}

// dispatch hands each starting run to its bot's runner (SPEC §3). A bot runs
// on that one runner only: while it is away its runs wait in the queue
// (mutate's promote), and nothing moves them elsewhere. The runner is matched by its token, not by what it reports,
// so a runner from before bots had runners is routed the same way.
func (h *Hub) dispatch(ctx context.Context, sessions []*session) error {
	rows, err := h.conn.QueryContext(ctx, `SELECT r.id, r.ade, COALESCE(b.runner_id, ''),
		EXISTS (SELECT 1 FROM project_repos pr WHERE pr.project_id = i.project_id AND pr.runner_id = b.runner_id AND pr.deleted_at IS NULL)
		FROM runs r JOIN issues i ON i.id = r.issue_id JOIN bots b ON b.actor_id = r.bot_id
		WHERE r.state = 'starting' AND r.runner_id IS NULL AND r.deleted_at IS NULL ORDER BY r.created_at, r.id`)
	if err != nil {
		return fmt.Errorf("read starting runs: %w", err)
	}
	type pending struct {
		id, ade, runner string
		repo            bool
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.ade, &p.runner, &p.repo); err != nil {
			rows.Close()
			return fmt.Errorf("scan starting run: %w", err)
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate starting runs: %w", err)
	}
	for _, p := range list {
		if p.runner == "" {
			// No runner yet: the bot gets the first one registered.
			continue
		}
		if !p.repo {
			if err := h.service.FailWithoutRepo(ctx, p.id, p.runner); err != nil {
				return err
			}
			continue
		}
		i := slices.IndexFunc(sessions, func(s *session) bool { return s.runner == p.runner })
		if i < 0 {
			continue
		}
		target := sessions[i]
		if !slices.Contains(target.ades, p.ade) {
			if err := h.service.FailRun(ctx, p.id, mutate.ReasonNoADE+p.ade); err != nil {
				return err
			}
			continue
		}
		if err := h.start(ctx, target, p.id); err != nil {
			return err
		}
	}
	return nil
}

func (h *Hub) start(ctx context.Context, s *session, run string) error {
	token, err := auth.NewSecret()
	if err != nil {
		return fmt.Errorf("generate run token: %w", err)
	}
	tokenID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate run token ID: %w", err)
	}
	job, reason, err := h.service.AssignRun(ctx, mutate.AssignInput{
		Run: run, Runner: s.runner, Tool: s.tool, TokenID: tokenID.String(), TokenHash: h.hash(token),
	})
	if mutate.IsRejected(err) {
		// Another pass changed the run first.
		return nil
	}
	if err != nil {
		return err
	}
	if reason != "" {
		h.Log.InfoContext(ctx, "run failed before start", "run", run, "reason", reason)
		return nil
	}
	s.holds(run, true)
	if job.Resume != nil {
		// The new run owns the terminal from here; the old one needs no cancel.
		s.holds(job.Resume.Run, false)
	}
	// A lost start is recovered by the next hello, which reports what the runner holds.
	if err := s.send(runner.Message{T: runner.TypeStart, Run: run, Job: wireJob(job), Token: token}); err != nil {
		h.Log.WarnContext(ctx, "start run on runner", "run", run, "error", err)
	}
	return nil
}

func wireJob(job mutate.Job) *runner.Job {
	var resume *runner.Resume
	if job.Resume != nil {
		resume = &runner.Resume{Run: job.Resume.Run, Terminal: job.Resume.Terminal}
	}
	var pr *runner.PullRequest
	if job.PRNumber != 0 {
		pr = &runner.PullRequest{Number: job.PRNumber, URL: job.PRURL}
	}
	return &runner.Job{
		Run: job.Run, Issue: job.Issue, Title: job.Title, Description: job.Description,
		ADE: job.ADE, Model: job.Model, Effort: job.Effort, Mode: job.Mode, Attempt: job.Attempt,
		Branch: job.Branch, BaseBranch: job.BaseBranch, Repo: job.Repo, Brief: job.Brief,
		PR: pr, MergeMethod: job.MergeMethod, Resume: resume,
	}
}

// Deliver types text into the terminal of a run on its connected runner.
func (h *Hub) Deliver(ctx context.Context, run, body string) error {
	var owner sql.NullString
	if err := h.conn.QueryRowContext(ctx, `SELECT runner_id FROM runs WHERE id = ? AND deleted_at IS NULL`, run).Scan(&owner); err != nil {
		return fmt.Errorf("read run runner: %w", err)
	}
	h.mu.Lock()
	s := h.sessions[owner.String]
	h.mu.Unlock()
	if !owner.Valid || s == nil {
		return errors.New("runner is not connected")
	}
	return s.send(runner.Message{T: runner.TypeDeliver, Run: run, Body: body})
}

// ServeWS is /api/runner/ws. The auth middleware has already resolved the runner.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	id := auth.RunnerID(r.Context())
	if id == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s := &session{runner: id, ws: ws, ctx: ctx, live: map[string]bool{}, finished: map[string]bool{}, answered: map[string]bool{}, approved: map[string]bool{}, opened: map[string]bool{}, retries: map[string]int{}, trusting: map[string]bool{}, branching: map[string]bool{}, removing: map[string]bool{}, tidying: map[string]bool{}}

	h.mu.Lock()
	if old := h.sessions[id]; old != nil {
		// The newest connection wins; the old one is likely a dead socket.
		_ = old.ws.Close(websocket.StatusPolicyViolation, "replaced by a newer connection")
	}
	h.sessions[id] = s
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.sessions[id] == s {
			delete(h.sessions, id)
		}
		h.mu.Unlock()
		// Its runs that have not started give their slots back.
		h.wake()
	}()

	for {
		readCtx, cancelRead := context.WithTimeout(ctx, h.Timeout)
		var msg runner.Message
		err := wsjson.Read(readCtx, ws, &msg)
		cancelRead()
		if err != nil {
			return
		}
		if err := h.handle(ctx, s, msg); err != nil {
			if ctx.Err() == nil {
				h.Log.ErrorContext(ctx, "runner message", "runner", id, "type", msg.T, "error", err)
				_ = ws.Close(websocket.StatusInternalError, "could not handle message")
			}
			return
		}
	}
}

func (h *Hub) handle(ctx context.Context, s *session, msg runner.Message) error {
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if msg.T != runner.TypeHello && !ready {
		return errors.New("runner must say hello first")
	}
	switch msg.T {
	case runner.TypeHello:
		return h.hello(ctx, s, msg)
	case runner.TypePing:
		s.mu.Lock()
		due := time.Since(s.seen) >= h.SeenEvery
		if due {
			s.seen = time.Now()
		}
		s.mu.Unlock()
		if due {
			if err := h.service.RunnerSeen(ctx, s.runner, nil); err != nil {
				return err
			}
		}
		return s.send(runner.Message{T: runner.TypePong})
	case runner.TypeState, runner.TypeExited:
		state := msg.State
		if msg.T == runner.TypeExited {
			state = "exited"
		}
		result, err := h.service.ReportRun(ctx, s.runner, mutate.RunReport{Run: msg.Run, State: state, Terminal: msg.Terminal, Error: msg.Error, Body: msg.Body})
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		if err != nil {
			return err
		}
		if state == "failed" || state == "succeeded" || state == "exited" {
			_ = h.store.SetScreen(msg.Run, "")
		}
		if state == "failed" || state == "succeeded" {
			// The runner already cleaned up its side, but keeps the outcome
			// of a finish until it hears that the report arrived.
			s.holds(msg.Run, false)
			if err := s.send(runner.Message{T: runner.TypeCancel, Run: msg.Run}); err != nil {
				h.Log.WarnContext(ctx, "confirm ended run to runner", "run", msg.Run, "error", err)
			}
		} else {
			// follow sends cancel if the run ended meanwhile, e.g. canceled before it started.
			s.holds(msg.Run, true)
			if result == "canceled" || result == "failed" || result == "succeeded" {
				h.wake()
			}
		}
		return nil
	case runner.TypeIdle:
		outcome, err := h.service.RunIdle(ctx, s.runner, msg.Run)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		if err != nil {
			return err
		}
		switch outcome {
		case mutate.IdleNudge:
			return s.send(runner.Message{T: runner.TypeDeliver, Run: msg.Run, Body: brief.Nudge})
		case mutate.IdleFailed:
			// follow sends the cancel that closes the terminal.
			h.wake()
		}
		return nil
	case runner.TypeDelivered:
		news, err := mutate.IsNews(ctx, h.conn, msg.Event)
		if err != nil {
			return err
		}
		if news {
			err = h.service.NewsDelivered(ctx, s.runner, msg.Run, msg.Event)
		} else {
			err = h.service.AnswerDelivered(ctx, s.runner, msg.Run, msg.Event)
		}
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		return err
	case runner.TypeApproved:
		err := h.service.ApprovalDelivered(ctx, s.runner, msg.Run, msg.Terminal)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		return err
	case runner.TypeRemoved:
		err := h.service.TerminalRemoved(ctx, s.runner, msg.Run)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		return err
	case runner.TypeCleaned:
		err := h.service.LeftoverCleaned(ctx, s.runner, msg.Run, msg.Body)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		return err
	case runner.TypeScreen:
		return h.screen(ctx, s, msg)
	case runner.TypeOutput:
		err := h.service.RunnerOutput(ctx, s.runner, msg.Run, msg.Body)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		return err
	case runner.TypePR:
		if msg.PR == nil {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: "pr report needs a pull request"})
		}
		err := h.service.RunnerPullRequest(ctx, s.runner, msg.Run, msg.PR.Number, msg.PR.URL, msg.PR.State, msg.Body)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		return err
	case runner.TypePRStatus:
		if msg.PR == nil {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: "pr_status needs a pull request"})
		}
		result, err := h.service.RunnerPullRequestStatus(ctx, s.runner, msg.Run, msg.PR.Number, msg.PR.State, msg.PR.Checks)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
		}
		if err != nil {
			return err
		}
		if result == "finishing" || result == "failed" {
			// Finishing is for the runner to carry out, failing for it to clean up after.
			s.holds(msg.Run, true)
			h.wake()
		}
		return nil
	case runner.TypeRemote, runner.TypeDirectories:
		h.answerRemote(s, msg)
		return nil
	case runner.TypeTerminalInput:
		h.answerTerminalInput(ctx, s, msg)
		return nil
	case runner.TypeModels:
		return h.models(ctx, s, msg)
	case runner.TypeBranch:
		// Answered: the same question may be due again once the path or the
		// default branch changes and changes back.
		s.mu.Lock()
		delete(s.branching, msg.ID+"\x00"+msg.Body+"\x00"+msg.Name)
		s.mu.Unlock()
		err := h.service.RunnerBranch(ctx, s.runner, msg.ID, msg.Body, msg.Name, msg.State)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Error: err.Error()})
		}
		return err
	case runner.TypeTrusted:
		err := h.service.RunnerTrust(ctx, s.runner, msg.ID, msg.Trust)
		if mutate.IsRejected(err) {
			return s.send(runner.Message{T: runner.TypeError, Error: err.Error()})
		}
		return err
	case runner.TypeError:
		h.Log.WarnContext(ctx, "runner error", "runner", s.runner, "run", msg.Run, "error", msg.Error)
		if msg.Event != "" {
			h.retry(s, msg.Run, msg.Event)
		}
		if msg.Run != "" && msg.Error != "" {
			// Shown in the run's history, e.g. an answer the terminal refused.
			if err := h.service.RunnerError(ctx, s.runner, msg.Run, msg.Error); err != nil && !mutate.IsRejected(err) {
				return err
			}
		}
		return nil
	}
	return s.send(runner.Message{T: runner.TypeError, Error: "unknown message type"})
}

// retry hands a delivery the terminal refused to the runner again after
// RetryAfter. Waiting keeps a blocked terminal from turning every refusal
// into an immediate resend.
func (h *Hub) retry(s *session, run, event string) {
	key := event
	if event == runner.EventApproval {
		key += ":" + run
	}
	s.mu.Lock()
	s.retries[key]++
	n := s.retries[key]
	s.mu.Unlock()
	if n > h.RetryLimit {
		return
	}
	time.AfterFunc(h.RetryAfter, func() {
		s.mu.Lock()
		if event == runner.EventApproval {
			delete(s.approved, run)
		} else {
			delete(s.answered, event)
		}
		s.mu.Unlock()
		h.wake()
	})
}

// hello records what the runner offers and reconciles the runs it holds.
func (h *Hub) hello(ctx context.Context, s *session, msg runner.Message) error {
	s.mu.Lock()
	if s.ready {
		s.mu.Unlock()
		return errors.New("duplicate hello")
	}
	s.tool, s.ades = msg.Tool, msg.ADEs
	s.seen = time.Now()
	s.mu.Unlock()
	if err := h.service.RunnerSeen(ctx, s.runner, &mutate.RunnerInfo{Tool: msg.Tool, ADEs: msg.ADEs, Version: msg.Version}); err != nil {
		return err
	}
	reported := map[string]string{}
	for _, local := range msg.Runs {
		reported[local.Run] = local.Terminal
	}
	rows, err := h.conn.QueryContext(ctx, `SELECT id, state, runner_id FROM runs WHERE deleted_at IS NULL AND (runner_id = ?
		OR id IN (SELECT value FROM json_each(?)))`, s.runner, mustJSON(slices.Collect(maps.Keys(reported))))
	if err != nil {
		return fmt.Errorf("read runner runs: %w", err)
	}
	type row struct {
		id, state string
		owner     sql.NullString
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.state, &r.owner); err != nil {
			rows.Close()
			return fmt.Errorf("scan runner run: %w", err)
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate runner runs: %w", err)
	}
	kept := map[string]bool{}
	for _, r := range list {
		if r.state == "canceled" {
			if kept[r.id], err = mutate.HandedOver(ctx, h.conn, r.id); err != nil {
				return err
			}
		}
	}
	known := map[string]bool{}
	for _, r := range list {
		known[r.id] = true
		terminal, held := reported[r.id]
		mine := r.owner.String == s.runner
		switch {
		case held && mine && r.state == "canceled" && kept[r.id]:
			// Its terminal waits for the rework that takes it over.
			s.holds(r.id, true)
		case held && (!mine || r.state == "succeeded" || r.state == "failed" || r.state == "canceled"):
			// Ended (or moved) while the runner was away: let it clean up.
			if err := s.send(runner.Message{T: runner.TypeCancel, Run: r.id}); err != nil {
				return err
			}
		case held && r.state == "starting" && terminal == "":
			// It never got as far as a terminal; start it again.
			if err := h.service.ReleaseRun(ctx, r.id, s.runner); err != nil {
				return err
			}
		case held:
			s.holds(r.id, true)
			if terminal != "" {
				// A question may still stand on the terminal of a run that waits. The runner watches it anew and says so.
				state := "running"
				if r.state == "waiting" {
					state = ""
				}
				if _, err := h.service.ReportRun(ctx, s.runner, mutate.RunReport{Run: r.id, State: state, Terminal: terminal}); err != nil && !mutate.IsRejected(err) {
					return err
				}
			}
		case r.state == "starting":
			if err := h.service.ReleaseRun(ctx, r.id, s.runner); err != nil {
				return err
			}
		case r.state == "running" || r.state == "waiting" || r.state == "waiting_children":
			if err := h.service.FailRun(ctx, r.id, mutate.ReasonRunnerLost); err != nil {
				return err
			}
		case r.state == "finishing":
			// Finish carries the whole job, so it does not need the local run file.
			s.holds(r.id, true)
		}
	}
	for run := range reported {
		if !known[run] {
			if err := s.send(runner.Message{T: runner.TypeCancel, Run: run}); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	h.wake()
	return nil
}

func mustJSON2(v []runner.WatchedPR) string {
	data, _ := json.Marshal(v)
	return string(data)
}

func mustJSON(v []string) string {
	if v == nil {
		v = []string{}
	}
	data, _ := json.Marshal(v)
	return string(data)
}
