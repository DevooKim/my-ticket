package mutate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"

	"my-ticket/server/internal/ade"
	"my-ticket/server/internal/trust"
)

// TrustRequest asks a runner to register a repository path as trusted in its
// ADEs (SPEC §8.4). Request is the project.repo mutation that asked for it.
type TrustRequest struct {
	Request string
	Path    string
}

// PendingTrust lists the trust requests a runner has not answered.
func PendingTrust(ctx context.Context, q rowsQuerier, runner string) ([]TrustRequest, error) {
	rows, err := q.QueryContext(ctx, `SELECT trust_request, path FROM project_repos
		WHERE runner_id = ? AND trust_request IS NOT NULL AND deleted_at IS NULL ORDER BY trust_request`, runner)
	if err != nil {
		return nil, fmt.Errorf("read trust requests: %w", err)
	}
	defer rows.Close()
	var out []TrustRequest
	for rows.Next() {
		var r TrustRequest
		if err := rows.Scan(&r.Request, &r.Path); err != nil {
			return nil, fmt.Errorf("scan trust request: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate trust requests: %w", err)
	}
	return out, nil
}

// RunnerTrust stores a runner's answer to a trust request on its repository
// row, where the settings screen shows it. An answer to a request that was
// replaced since (a new path, or the button pressed again) is dropped.
func (s *Service) RunnerTrust(ctx context.Context, runner, request string, results []trust.Result) error {
	if !isID(request) {
		return rejected("trust answer needs its request")
	}
	if results == nil {
		results = []trust.Result{}
	}
	for _, r := range results {
		known := r.Result == trust.Registered || r.Result == trust.Trusted || r.Result == trust.Failed || r.Result == trust.Unsupported
		if !slices.Contains(ade.Names(), r.ADE) || !known || !utf8.ValidString(r.Reason) || len(r.Reason) > 500 {
			return rejected("invalid trust result")
		}
	}
	data, err := json.Marshal(results)
	if err != nil {
		return fmt.Errorf("encode trust results: %w", err)
	}
	return s.runWrite(ctx, func(m *mutation) error {
		ids, err := m.ids(`SELECT id FROM project_repos WHERE runner_id = ? AND trust_request = ? AND deleted_at IS NULL`, runner, request)
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := m.update("project_repos", ids[0], map[string]any{"trust": string(data), "trust_at": m.now, "trust_request": nil}); err != nil {
			return err
		}
		return m.record("project_repos", ids[0], "put")
	})
}

// BranchCheck is a repository whose default branch the runner should look for.
type BranchCheck struct {
	Repo   string
	Path   string
	Branch string
}

// PendingBranchChecks lists a runner's repositories whose project's default
// branch was not checked there yet: a new path, or a default branch changed
// by the project's owner since (SPEC §8.4).
func PendingBranchChecks(ctx context.Context, q rowsQuerier, runner string) ([]BranchCheck, error) {
	rows, err := q.QueryContext(ctx, `SELECT pr.id, pr.path, p.default_branch FROM project_repos pr JOIN projects p ON p.id = pr.project_id
		WHERE pr.runner_id = ? AND pr.deleted_at IS NULL AND p.deleted_at IS NULL
		AND (pr.branch_checked IS NULL OR pr.branch_checked != p.default_branch) ORDER BY pr.id`, runner)
	if err != nil {
		return nil, fmt.Errorf("read default branch checks: %w", err)
	}
	defer rows.Close()
	var out []BranchCheck
	for rows.Next() {
		var c BranchCheck
		if err := rows.Scan(&c.Repo, &c.Path, &c.Branch); err != nil {
			return nil, fmt.Errorf("scan default branch check: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate default branch checks: %w", err)
	}
	return out, nil
}

// RunnerBranch stores whether a runner found the default branch in one of its
// repositories. An answer about a path or branch that changed since is
// dropped; the next pass asks again.
func (s *Service) RunnerBranch(ctx context.Context, runner, repo, path, branch, state string) error {
	if !isID(repo) || branch == "" || (state != "found" && state != "missing") {
		return rejected("invalid branch check")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		ids, err := m.ids(`SELECT pr.id FROM project_repos pr JOIN projects p ON p.id = pr.project_id
			WHERE pr.id = ? AND pr.runner_id = ? AND pr.path = ? AND p.default_branch = ? AND pr.deleted_at IS NULL`, repo, runner, path, branch)
		if err != nil || len(ids) == 0 {
			return err
		}
		if err := m.update("project_repos", repo, map[string]any{"branch_checked": branch, "branch_found": state == "found"}); err != nil {
			return err
		}
		return m.record("project_repos", repo, "put")
	})
}
