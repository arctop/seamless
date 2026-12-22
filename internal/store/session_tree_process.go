package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SessionTreeProcess is the process tree the session id was recorded against
// when no conversation held it (SetSessionTreeProcess), or "" when none was,
// and for an unknown id. It reads through the read pool (readHandle), as
// SessionAgentProcesses does: a caller asks it whether a session is its own
// tree's.
func SessionTreeProcess(ctx context.Context, db *sql.DB, id string) (string, error) {
	var proc string
	err := readHandle(db).QueryRowContext(ctx, `SELECT tree_process FROM sessions WHERE id = ?`, id).Scan(&proc)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("store.SessionTreeProcess: %w", err)
	}
	return proc, nil
}
