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
