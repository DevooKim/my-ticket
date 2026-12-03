package mutate

import (
	"encoding/json"
	"fmt"

	"my-ticket/server/internal/auth"
)

// account renames the requesting person (account.update, SPEC §13.1). A bot
// or run token has no name of a person to change.
func (m *mutation) renameAccount(args object) error {
	var name string
	if len(args) != 1 || json.Unmarshal(args["name"], &name) != nil {
		return rejected("account.update takes only name")
	}
	name, ok := auth.CleanName(name)
	if !ok {
		return rejected("invalid name")
	}
	result, err := m.tx.ExecContext(m.ctx, `UPDATE actors SET name = ? WHERE id = ? AND kind = 'human' AND deleted_at IS NULL`, name, m.actor)
	if err != nil {
		return fmt.Errorf("rename account: %w", err)
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return rejected("account not found")
	}
	return m.record("actors", m.actor, "put")
}
