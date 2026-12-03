package sync

import (
	"context"
	"database/sql"
	"fmt"
)

// The resync functions mark the accounts whose view changes in a write
// (SPEC §7.7). Their devices drop their rows and bootstrap again: Changes
// answers Resync to a cursor before the mark, and a live WebSocket sends
// {"t":"resync"} and closes. Call them inside the writing transaction after
// its changes are recorded, since the mark is the last seq so far.

// Resync marks the given accounts. 0.3.0 calls it for the account that a
// member removal or a leave takes out of a project.
func Resync(ctx context.Context, tx *sql.Tx, accounts ...string) error {
	for _, account := range accounts {
		if err := mark(ctx, tx, `SELECT ?`, account); err != nil {
			return err
		}
	}
	return nil
}

// ResyncMembers marks every member of a project: when it is deleted, and
// (0.3.0) when a member joins, since the others must get the newcomer's
// name and bots.
func ResyncMembers(ctx context.Context, tx *sql.Tx, project string) error {
	return mark(ctx, tx, `SELECT actor_id FROM project_members WHERE project_id = ? AND deleted_at IS NULL`, project)
}

// ResyncMove marks the accounts that are members of only one of two
// projects, after an issue moved between them.
func ResyncMove(ctx context.Context, tx *sql.Tx, from, to string) error {
	return mark(ctx, tx, `SELECT actor_id FROM project_members WHERE deleted_at IS NULL AND project_id IN (?1, ?2)
		GROUP BY actor_id HAVING count(*) = 1`, from, to)
}

func mark(ctx context.Context, tx *sql.Tx, accounts string, args ...any) error {
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET resync_seq = (SELECT COALESCE(MAX(seq), 0) FROM changes)
		WHERE actor_id IN (`+accounts+`)`, args...); err != nil {
		return fmt.Errorf("mark accounts to resync: %w", err)
	}
	return nil
}
