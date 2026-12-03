package mutate

import (
	"context"
	"fmt"
)

// RecordTerminalInput audits a confirmed input even if the run has already
// resumed. A late screen must not reopen or overwrite a newer dialog.
func (s *Service) RecordTerminalInput(ctx context.Context, run, notice, prior, screen, line string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		if err := m.appendRunEvent(run, "action", line); err != nil {
			return err
		}
		if screen == "" || screen == prior {
			return nil
		}
		result, err := m.tx.ExecContext(ctx, `UPDATE notices SET body = ? WHERE id = ? AND run_id = ? AND body = ?
			AND resolved_at IS NULL AND deleted_at IS NULL AND EXISTS (SELECT 1 FROM runs WHERE id = ? AND state = 'waiting' AND deleted_at IS NULL)`,
			screen, notice, run, prior, run)
		if err != nil {
			return fmt.Errorf("refresh terminal notice: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("count refreshed notices: %w", err)
		}
		if n == 0 {
			return nil
		}
		return m.record("notices", notice, "put")
	})
}
