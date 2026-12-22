package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// TreeMark is what MarkTree records: the processes of a restricted account's
// tree (their whole keys, access.ProcessToken.Key, as approval.Tree.Keys
// picks them) and the project whose text they may hold from now on.
type TreeMark struct {
	Account   string
	Processes []string
	Project   string
	// Client and Conversation name the conversation whose hook or call reads,
	// as a session row names it; both "" for none.
	Client, Conversation string
}

// MarkTree records m at now in one transaction: each process is marked with
// m.Project and, when m names a conversation, with every project that
// conversation already holds -- the projects its earlier marks name and the
// projects of its sessions -- so a conversation resumed in another process
// carries its label there. A mark that exists stays as it was, and nothing
// is ever updated or deleted: a label never shrinks (migration 080).
//
// It must succeed before a fenced family member's text is answered to the
// tree. A mark with no account, no process or no project is an error: the
// caller would answer text nothing recorded.
func MarkTree(ctx context.Context, db *sql.DB, m TreeMark, now time.Time) error {
	const op = "store.MarkTree"
	procs := markKeys(m.Processes)
	if m.Account == "" || m.Project == "" || len(procs) == 0 {
		return fmt.Errorf("%s: account %q, project %q, %d processes: nothing to mark", op, m.Account, m.Project, len(procs))
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	projects := []string{m.Project}
	if m.Client != "" && m.Conversation != "" {
		held, err := conversationMarkProjectsTx(ctx, tx, m.Account, m.Client, m.Conversation)
		if err != nil {
			return fmt.Errorf("%s: the conversation's projects: %w", op, err)
		}
		for _, p := range held {
			if !slices.Contains(projects, p) {
				projects = append(projects, p)
			}
		}
	}
	client, conversation := m.Client, m.Conversation
	if client == "" || conversation == "" {
		client, conversation = "", ""
	}
	at := core.FormatTime(now)
	for _, proc := range procs {
		for _, project := range projects {
			if _, err := tx.ExecContext(ctx, `INSERT INTO tree_marks (account, process, project, client, conversation, created_at)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, m.Account, proc, project, client, conversation, at); err != nil {
				return fmt.Errorf("%s: %w", op, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", op, err)
	}
	return nil
}

// conversationMarkProjectsTx returns the projects account's conversation
// holds: those its marks name and those of its sessions, in any status.
func conversationMarkProjectsTx(ctx context.Context, tx *sql.Tx, account, client, conversation string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT project FROM tree_marks
		WHERE account = ? AND client = ? AND conversation = ?
		UNION SELECT project_slug FROM sessions
		WHERE account = ? AND external_client = ? AND claude_session_id = ? AND project_slug <> ''
		ORDER BY 1`, account, client, conversation, account, client, conversation)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TreeMarked reports whether every one of processes is marked with project
// for account, whatever conversation wrote each mark: nothing is left for
// MarkTree to add for that project. False for no process.
func TreeMarked(ctx context.Context, db *sql.DB, account string, processes []string, project string) (bool, error) {
	procs := markKeys(processes)
	if account == "" || project == "" || len(procs) == 0 {
		return false, nil
	}
	args := make([]any, 0, len(procs)+2)
	args = append(args, account, project)
	for _, p := range procs {
		args = append(args, p)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT process) FROM tree_marks
		WHERE account = ? AND project = ? AND process IN (`+placeholders(len(procs))+`)`, args...).Scan(&n); err != nil {
		return false, fmt.Errorf("store.TreeMarked: %w", err)
	}
	return n == len(procs), nil
}

// markKeys returns keys without blanks and repeats, sorted.
func markKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if strings.TrimSpace(k) != "" {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
