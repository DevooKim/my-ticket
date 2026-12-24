package mutate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"my-ticket/server/internal/brief"
)

// Failure reasons are shown to the user, so they follow the UI language.
const (
	ReasonNoRepo     = "저장소 경로 없음"
	ReasonNoADE      = "러너에 ADE 없음: "
	ReasonExited     = "완료 보고 없이 터미널이 끝남"
	ReasonRunnerLost = "러너가 이 실행을 찾지 못함"
	// ReasonRunnerDeleted ends runs whose runner was removed.
	ReasonRunnerDeleted = "러너 삭제됨"
	// ReasonRequeued sends a run back to the queue when its issue stopped
	// meeting the start rule before a runner took it.
	ReasonRequeued = "시작 조건이 바뀌어 대기로 돌아감"
)

// Job is everything a runner needs to prepare and start a run.
type Job struct {
	Run         string
	IssueID     string
	Issue       string
	Title       string
	Description string
	ProjectID   string
	BotID       string
	ADE         string
	Model       string
	Effort      string
	Mode        string
	Attempt     int64
	Branch      string
	BaseBranch  string
	Repo        string
	Runner      string
	// Brief is what the first message is assembled from.
	Brief brief.Brief
	// PRNumber and PRURL are the run's pull request, when it has one; a
	// finish step merges it with MergeMethod.
	PRNumber    int64
	PRURL       string
	MergeMethod string
	// Resume is the live terminal of the previous attempt that this rework takes over.
	Resume *Resume
}

// Resume names the terminal a rework run continues in.
type Resume struct {
	Run      string
	Terminal string
}

// handover matches a canceled run whose next attempt is a rework that has not
// taken over its terminal yet; o is the canceled run.
const handover = `o.state = 'canceled' AND o.terminal IS NOT NULL AND EXISTS (SELECT 1 FROM runs n
	WHERE n.issue_id = o.issue_id AND n.attempt = o.attempt + 1 AND n.feedback IS NOT NULL
	AND n.deleted_at IS NULL AND n.state NOT IN ('succeeded', 'failed', 'canceled'))`

// HandedOver reports whether an ended run's terminal is kept for the rework
// that follows it, so the runner must not close it.
func HandedOver(ctx context.Context, q querier, run string) (bool, error) {
	var kept bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs o WHERE o.id = ? AND `+handover+`)`, run).Scan(&kept); err != nil {
		return false, fmt.Errorf("check terminal handover: %w", err)
	}
	return kept, nil
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// LoadJob reads the job of a run that a runner already owns.
func LoadJob(ctx context.Context, q rowsQuerier, run string) (Job, error) {
	var job Job
	var number sql.NullInt64
	var key string
	var model, effort, mode, branch, base, runner, repo, prURL, method sql.NullString
	var prNumber sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT r.id, r.issue_id, r.bot_id, r.ade, r.model, r.effort, r.attempt, r.branch,
		r.base_branch, r.runner_id, i.number, i.title, i.description, i.project_id, p.key,
		(SELECT pr.path FROM project_repos pr WHERE pr.project_id = i.project_id AND pr.runner_id = r.runner_id AND pr.deleted_at IS NULL),
		r.pr_number, r.pr_url, p.merge_method, b.run_mode
		FROM runs r JOIN issues i ON i.id = r.issue_id JOIN projects p ON p.id = i.project_id JOIN bots b ON b.actor_id = r.bot_id
		WHERE r.id = ? AND r.deleted_at IS NULL`, run).Scan(&job.Run, &job.IssueID, &job.BotID, &job.ADE, &model, &effort,
		&job.Attempt, &branch, &base, &runner, &number, &job.Title, &job.Description, &job.ProjectID, &key, &repo,
		&prNumber, &prURL, &method, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		return job, rejected("run not found")
	}
	if err != nil {
		return job, fmt.Errorf("read run job: %w", err)
	}
	if !number.Valid {
		return job, rejected("issue has no number")
	}
	job.Issue = fmt.Sprintf("%s-%d", key, number.Int64)
	job.Model, job.Effort, job.Mode, job.Branch, job.BaseBranch = model.String, effort.String, mode.String, branch.String, base.String
	job.Runner, job.Repo = runner.String, repo.String
	job.PRNumber, job.PRURL, job.MergeMethod = prNumber.Int64, prURL.String, method.String
	job.Brief, err = LoadBrief(ctx, q, run)
	if err != nil || job.Brief.Feedback == "" {
		return job, err
	}
	var resume Resume
	err = q.QueryRowContext(ctx, `SELECT o.id, o.terminal FROM runs o JOIN runs n ON n.id = ?
		WHERE o.issue_id = n.issue_id AND o.attempt = n.attempt - 1 AND o.runner_id = n.runner_id AND `+handover, run).Scan(&resume.Run, &resume.Terminal)
	if err == nil {
		job.Resume = &resume
	} else if !errors.Is(err, sql.ErrNoRows) {
		return job, fmt.Errorf("read previous terminal: %w", err)
	}
	return job, nil
}

// BranchName is the run branch for an issue key (SPEC §8.4).
func BranchName(issue string) string { return "mt/" + strings.ToLower(issue) }

type AssignInput struct {
	Run       string
	Runner    string
	Tool      string
	TokenID   string
	TokenHash []byte
}

// AssignRun hands a starting run to a runner and mints its run token. A run
// that cannot be started there fails in the same transaction, and the reason
// is returned instead of a job.
func (s *Service) AssignRun(ctx context.Context, in AssignInput) (Job, string, error) {
	var job Job
	var reason string
	err := s.runWrite(ctx, func(m *mutation) error {
		run, err := m.getRun(in.Run)
		if err != nil {
			return err
		}
		if run.State != "starting" || run.RunnerID.Valid {
			return rejected("run is not waiting for a runner")
		}
		// The bot may have been switched off or a blocker added while the
		// run waited for a runner; it gives its slot back and waits again.
		var startable bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM runs r JOIN issues i ON i.id = r.issue_id `+issueBotJoin+`
			WHERE r.id = ? AND `+startableRun+`)`, in.Run).Scan(&startable); err != nil {
			return fmt.Errorf("check start rule: %w", err)
		}
		if !startable {
			reason = ReasonRequeued
			if err := m.update("runs", in.Run, map[string]any{"state": "queued"}); err != nil {
				return err
			}
			if err := m.record("runs", in.Run, "put"); err != nil {
				return err
			}
			return m.promote()
		}
		var repo string
		err = m.tx.QueryRowContext(m.ctx, `SELECT pr.path FROM project_repos pr JOIN issues i ON i.project_id = pr.project_id
			WHERE i.id = ? AND pr.runner_id = ? AND pr.deleted_at IS NULL`, run.IssueID, in.Runner).Scan(&repo)
		if errors.Is(err, sql.ErrNoRows) {
			if reason, err = m.noRepo(in.Runner); err != nil {
				return err
			}
			if err := m.update("runs", in.Run, map[string]any{"runner_id": in.Runner, "tool": in.Tool}); err != nil {
				return err
			}
			if err := m.fail(in.Run, reason); err != nil {
				return err
			}
			return m.promote()
		}
		if err != nil {
			return fmt.Errorf("read project repository: %w", err)
		}
		var parent sql.NullString
		var key string
		var number sql.NullInt64
		var defaultBranch string
		err = m.tx.QueryRowContext(m.ctx, `SELECT i.parent_id, i.number, p.key, p.default_branch FROM issues i
			JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, run.IssueID).Scan(&parent, &number, &key, &defaultBranch)
		if err != nil {
			return fmt.Errorf("read run issue: %w", err)
		}
		if !number.Valid {
			return rejected("issue has no number")
		}
		base := defaultBranch
		if parent.Valid {
			// A child builds on its parent's branch when the parent has one.
			var parentBranch string
			err := m.tx.QueryRowContext(m.ctx, `SELECT branch FROM runs WHERE issue_id = ? AND branch IS NOT NULL
				AND deleted_at IS NULL ORDER BY attempt DESC LIMIT 1`, parent.String).Scan(&parentBranch)
			if err == nil {
				base = parentBranch
			} else if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("read parent branch: %w", err)
			}
		}
		branch := BranchName(fmt.Sprintf("%s-%d", key, number.Int64))
		if err := m.update("runs", in.Run, map[string]any{
			"runner_id": in.Runner, "tool": in.Tool, "branch": branch, "base_branch": base,
		}); err != nil {
			return err
		}
		if err := m.record("runs", in.Run, "put"); err != nil {
			return err
		}
		if err := m.revokeRunTokens(in.Run); err != nil {
			return err
		}
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO api_tokens (id, hash, actor_id, run_id) VALUES (?, ?, ?, ?)`,
			in.TokenID, in.TokenHash, run.BotID, in.Run); err != nil {
			return fmt.Errorf("create run token: %w", err)
		}
		job, err = LoadJob(m.ctx, m.tx, in.Run)
		return err
	})
	return job, reason, err
}

// noRepo is the failure for a project without a repository path on the
// runner; the name says which machine needs one.
func (m *mutation) noRepo(runner string) (string, error) {
	var name string
	if err := m.tx.QueryRowContext(m.ctx, `SELECT name FROM runners WHERE id = ?`, runner).Scan(&name); err != nil {
		return "", fmt.Errorf("read runner name: %w", err)
	}
	return ReasonNoRepo + ": " + name, nil
}

// FailWithoutRepo fails a starting run whose project has no repository path on
// the runner, whether or not that runner is connected.
func (s *Service) FailWithoutRepo(ctx context.Context, run, runner string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.State != "starting" || current.RunnerID.Valid {
			return nil
		}
		reason, err := m.noRepo(runner)
		if err != nil {
			return err
		}
		if err := m.fail(run, reason); err != nil {
			return err
		}
		return m.promote()
	})
}

// ReleaseRun returns a starting run to the dispatcher after its runner lost it.
func (s *Service) ReleaseRun(ctx context.Context, run, runner string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.State != "starting" || current.RunnerID.String != runner {
			return nil
		}
		if err := m.update("runs", run, map[string]any{"runner_id": nil}); err != nil {
			return err
		}
		if err := m.revokeRunTokens(run); err != nil {
			return err
		}
		return m.record("runs", run, "put")
	})
}

// FailRun ends an open run with a reason. Ended runs are left alone.
func (s *Service) FailRun(ctx context.Context, run, reason string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if terminal(current.State) {
			return nil
		}
		if err := m.fail(run, reason); err != nil {
			return err
		}
		return m.promote()
	})
}

// RunReport is a runner's report about a run it owns.
type RunReport struct {
	Run      string
	State    string
	Terminal string
	Error    string
	// Body is what the terminal waits on, for a waiting report.
	Body string
}

// ReportRun applies a runner report and returns the run's resulting state.
func (s *Service) ReportRun(ctx context.Context, runner string, report RunReport) (string, error) {
	var state string
	err := s.runWrite(ctx, func(m *mutation) error {
		run, err := m.getRun(report.Run)
		if err != nil {
			return err
		}
		if run.RunnerID.String != runner {
			return rejected("run not found")
		}
		state = run.State
		if terminal(run.State) {
			// If a run was canceled while finishing but the merge had already
			// completed on the runner, reconcile the record with reality.
			if run.State == "canceled" && report.State == "succeeded" {
				values := map[string]any{"state": "succeeded", "ended_at": m.now}
				if run.PrNumber.Valid {
					values["pr_state"] = "merged"
				}
				if err := m.update("runs", run.ID, values); err != nil {
					return err
				}
				if err := m.record("runs", run.ID, "put"); err != nil {
					return err
				}
				if err := m.resolveNotices(`run_id = ? AND type = 'canceled'`, run.ID); err != nil {
					return err
				}
				if reason := strings.TrimSpace(report.Error); reason != "" {
					if err := m.leftover(run.ID, reason); err != nil {
						return err
					}
				}
				m.actor = run.BotID
				if err := m.patchIssue(run.IssueID, map[string]any{"status": "done"}); err != nil {
					return err
				}
				state = "succeeded"
				return m.promote()
			}
			return nil
		}
		if report.Terminal != "" && report.Terminal != run.Terminal.String {
			if err := m.update("runs", run.ID, map[string]any{"terminal": report.Terminal}); err != nil {
				return err
			}
			if err := m.record("runs", run.ID, "put"); err != nil {
				return err
			}
		}
		switch report.State {
		case "":
		case "running":
			switch run.State {
			case "starting":
				if err := m.changeRunState(run.ID, "running"); err != nil {
					return err
				}
			case "waiting":
				// A working terminal ends a dialog wait, but an mt ask waits
				// until its answer has been delivered.
				open, err := m.openAsks(run.ID)
				if err != nil {
					return err
				}
				if open == 0 {
					if err := m.resume(run.ID); err != nil {
						return err
					}
				} else if err := m.resolveNotices(`run_id = ? AND type = 'question' AND in_terminal`, run.ID); err != nil {
					// The dialog is gone even though the ask still waits.
					return err
				}
			}
		case "waiting":
			// The terminal needs a person (a permission or trust dialog).
			if run.State == "running" || run.State == "waiting" {
				body := strings.TrimSpace(report.Body)
				if body == "" {
					body = "터미널에서 확인 필요"
				}
				if run.State == "running" {
					if err := m.changeRunState(run.ID, "waiting"); err != nil {
						return err
					}
				} else if same, err := m.ids(`SELECT id FROM notices WHERE run_id = ? AND type = 'question' AND in_terminal AND body = ?
					AND resolved_at IS NULL AND deleted_at IS NULL`, run.ID, body); err != nil || len(same) > 0 {
					// A runner that connects again reports the question that still stands. It is neither recorded nor pushed twice.
					return err
				}
				if err := m.appendRunEvent(run.ID, "question", body); err != nil {
					return err
				}
				if err := m.openNotice("question", run.ID, body, true, false); err != nil {
					return err
				}
			}
		case "succeeded":
			if err := m.changeRunState(run.ID, "succeeded"); err != nil {
				return err
			}
			// An error with a success is a cleanup that failed after the merge.
			if reason := strings.TrimSpace(report.Error); reason != "" {
				if err := m.leftover(run.ID, reason); err != nil {
					return err
				}
			}
		case "failed":
			if strings.TrimSpace(report.Error) == "" {
				return rejected("failed report needs a reason")
			}
			if err := m.fail(run.ID, report.Error); err != nil {
				return err
			}
		case "exited":
			switch run.State {
			case "starting", "running", "waiting", "waiting_children":
				if err := m.fail(run.ID, ReasonExited); err != nil {
					return err
				}
			}
		default:
			return rejected("unknown run report state")
		}
		if err := m.promote(); err != nil {
			return err
		}
		current, err := m.getRun(run.ID)
		state = current.State
		return err
	})
	return state, err
}

func (m *mutation) fail(run, reason string) error {
	if err := m.update("runs", run, map[string]any{"error": reason}); err != nil {
		return err
	}
	return m.changeRunState(run, "failed")
}

func (m *mutation) revokeRunTokens(run string) error {
	if _, err := m.tx.ExecContext(m.ctx, `UPDATE api_tokens SET deleted_at = ? WHERE run_id = ? AND deleted_at IS NULL`, m.now, run); err != nil {
		return fmt.Errorf("revoke run tokens: %w", err)
	}
	return nil
}

// CreateRunner adds a runner of the owner's that authenticates with the given token hash.
func (s *Service) CreateRunner(ctx context.Context, id, name, owner string, tokenHash []byte) error {
	if !isID(id) || strings.TrimSpace(name) == "" {
		return rejected("runner needs an ID and a name")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO runners (id, name, tool, ades, version, token_hash, owner_id) VALUES (?, ?, '', '[]', '', ?, ?)`,
			id, strings.TrimSpace(name), tokenHash, owner); err != nil {
			return fmt.Errorf("create runner: %w", err)
		}
		if err := m.record("runners", id, "put"); err != nil {
			return err
		}
		// The owner's bots made before any runner existed (the seed bots of a new account) run here.
		bots, err := m.ids(`SELECT b.actor_id FROM bots b JOIN actors a ON a.id = b.actor_id
			WHERE b.runner_id IS NULL AND b.deleted_at IS NULL AND a.owner_id = ? ORDER BY b.actor_id`, owner)
		if err != nil {
			return err
		}
		for _, bot := range bots {
			if err := m.updateBot(bot, map[string]any{"runner_id": id}); err != nil {
				return err
			}
			if err := m.record("bots", bot, "put"); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteRunner removes a runner and invalidates its token.
func (s *Service) DeleteRunner(ctx context.Context, id string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		if err := m.update("runners", id, map[string]any{"deleted_at": m.now, "token_hash": nil}); err != nil {
			return err
		}
		if err := m.record("runners", id, "delete"); err != nil {
			return err
		}
		// Its bots can run nowhere else (SPEC §3).
		bots, err := m.ids(`SELECT actor_id FROM bots WHERE runner_id = ? AND deleted_at IS NULL ORDER BY actor_id`, id)
		if err != nil {
			return err
		}
		for _, bot := range bots {
			if err := m.deleteBot(bot); err != nil {
				return err
			}
		}
		// Its runs can never report back, so they would hold run slots forever.
		runs, err := m.ids(`SELECT id FROM runs WHERE runner_id = ? AND `+openRun+` ORDER BY id`, id)
		if err != nil {
			return err
		}
		for _, run := range runs {
			if err := m.fail(run, ReasonRunnerDeleted); err != nil {
				return err
			}
		}
		return m.promote()
	})
}

// RunnerInfo is what a runner tells the server when it connects.
type RunnerInfo struct {
	Tool    string
	ADEs    []string
	Version string
}

// RunnerSeen stamps last_seen_at and, on connect, the runner's tool and ADEs.
func (s *Service) RunnerSeen(ctx context.Context, id string, info *RunnerInfo) error {
	return s.runWrite(ctx, func(m *mutation) error {
		values := map[string]any{"last_seen_at": m.now}
		if info != nil {
			list := info.ADEs
			if list == nil {
				list = []string{}
			}
			ades, err := json.Marshal(list)
			if err != nil {
				return fmt.Errorf("encode runner ADEs: %w", err)
			}
			values["tool"], values["ades"], values["version"] = info.Tool, string(ades), info.Version
		}
		if err := m.update("runners", id, values); err != nil {
			return err
		}
		return m.record("runners", id, "put")
	})
}

// IsRejected reports whether err is a validation rejection rather than a fault.
func IsRejected(err error) bool {
	_, ok := errors.AsType[rejected](err)
	return ok
}
