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
	// Project is the project whose text is about to be answered; "" when
	// nothing is, and only what Conversation or Unknown carries is recorded.
	Project string
	// Client and Conversation name the conversation the processes speak as,
	// as a session row names it; both "" for none. What it already holds is
	// carried to Processes (conversationMarkProjectsTx).
	Client, Conversation string
	// Started is the process -- the agent, by its whole key -- a SessionStart
	// named Conversation from, recorded for TreeOrigin; "" for none.
	Started string
	// Unknown says the process may hold the text of a conversation no record
	// names: every project the account's record names is carried to
	// Processes, since any of them may be where that text came from.
	Unknown bool
}

// MarkTree records m at now in one transaction: each process is marked with
// m.Project and, when m names a conversation, with every project that
// conversation already holds -- what every process that spoke as it is marked
// with, and the projects of its sessions -- so a conversation resumed in
// another process carries its label there. Naming a conversation can only add
// to a label, the caller's and the conversation's. A mark that exists stays as
// it was, and nothing is ever updated or deleted: a label never shrinks
// (migration 080).
//
// It must succeed before a fenced family member's text is answered to the
// tree. A mark with no account or no process, or with neither a project nor a
// conversation nor Unknown, is an error: the caller would answer text nothing
// recorded.
func MarkTree(ctx context.Context, db *sql.DB, m TreeMark, now time.Time) error {
	const op = "store.MarkTree"
	procs := markKeys(m.Processes)
	named := m.Client != "" && m.Conversation != ""
	if m.Account == "" || len(procs) == 0 || (m.Project == "" && !named && !m.Unknown) {
		return fmt.Errorf("%s: account %q, project %q, %d processes: nothing to mark", op, m.Account, m.Project, len(procs))
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }()
	client, conversation := m.Client, m.Conversation
	if !named {
		client, conversation = "", ""
	}
	insert := func(proc, project string) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO tree_marks (account, process, project, client, conversation, created_at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, m.Account, proc, project, client, conversation, core.FormatTime(now))
		return err
	}
	var projects []string
	if m.Project != "" {
		projects = append(projects, m.Project)
	}
	if named {
		held, err := conversationMarkProjectsTx(ctx, tx, m.Account, m.Client, m.Conversation)
		if err != nil {
			return fmt.Errorf("%s: the conversation's projects: %w", op, err)
		}
		projects = append(projects, held...)
	}
	if m.Unknown {
		recorded, err := accountRecordProjectsTx(ctx, tx, m.Account)
		if err != nil {
			return fmt.Errorf("%s: the account's projects: %w", op, err)
		}
		projects = append(projects, recorded...)
	}
	slices.Sort(projects)
	projects = slices.Compact(projects)
	for _, proc := range procs {
		for _, project := range projects {
			if err := insert(proc, project); err != nil {
				return fmt.Errorf("%s: %w", op, err)
			}
		}
	}
	if named && m.Started != "" {
		if err := insert(m.Started, ""); err != nil {
			return fmt.Errorf("%s: %w", op, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: commit: %w", op, err)
	}
	return nil
}

// Origin is what the record says of where a restricted account's conversation
// and the agent process running it come from (TreeOrigin).
type Origin struct {
	// Known: a session row or a SessionStart's mark names the conversation,
	// so what it holds is on record.
	Known bool
	// Started: a SessionStart named some conversation from the process, or an
	// ambient session names it as its agent process, so what the process
	// holds is on record.
	Started bool
	// Speaks: the process is marked with this conversation already, so what
	// the conversation held was carried to it.
	Speaks bool
}

// TreeOrigin reads the Origin of account's conversation (client and
// conversation, as a session row names it) in process, an agent's whole key,
// which session rows name stamp. A conversation that is neither Known nor
// Started may carry another one's text: a fork, or a resume no start recorded.
func TreeOrigin(ctx context.Context, db *sql.DB, account, client, conversation, process, stamp string) (Origin, error) {
	var o Origin
	err := readHandle(db).QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM sessions WHERE external_client = ?2 AND claude_session_id = ?3 AND claude_session_id <> '' AND account = ?1)
		OR EXISTS (SELECT 1 FROM tree_marks WHERE account = ?1 AND client = ?2 AND conversation = ?3 AND conversation <> '' AND project = ''),
		EXISTS (SELECT 1 FROM tree_marks WHERE account = ?1 AND process = ?4 AND project = '')
		OR EXISTS (SELECT 1 FROM sessions WHERE ambient = 1 AND account = ?1 AND agent_process = ?5 AND agent_process <> ''),
		EXISTS (SELECT 1 FROM tree_marks WHERE account = ?1 AND process = ?4 AND client = ?2 AND conversation = ?3 AND conversation <> '')`,
		account, client, conversation, process, stamp).Scan(&o.Known, &o.Started, &o.Speaks)
	if err != nil {
		return Origin{}, fmt.Errorf("store.TreeOrigin: %w", err)
	}
	return o, nil
}

// accountRecordProjectsTx returns every project account's record names: those
// of its sessions, in any status, and of its trees' marks.
func accountRecordProjectsTx(ctx context.Context, tx *sql.Tx, account string) ([]string, error) {
	return markProjectsTx(ctx, tx, `SELECT project FROM tree_marks WHERE account = ? AND project <> ''
		UNION SELECT project_slug FROM sessions WHERE account = ? AND project_slug <> ''
		ORDER BY 1`, account, account)
}

// conversationMarkProjectsTx returns the projects account's conversation
// holds: those of every mark on a process that spoke as it -- a process may
// have read under another conversation, or under none, what its agent then
// wrote into this one -- the targets of every grant such a process was given,
// and the projects of its sessions, in any status. A process
// a session row names that was never marked (an agent of a release before
// migration 080) counts by the row: the sessions of every conversation it ran,
// and the sessions its tree started with no conversation.
func conversationMarkProjectsTx(ctx context.Context, tx *sql.Tx, account, client, conversation string) ([]string, error) {
	return markProjectsTx(ctx, tx, `SELECT project FROM tree_marks
		WHERE account = ?1 AND project <> '' AND process IN (
			SELECT process FROM tree_marks WHERE account = ?1 AND client = ?2 AND conversation = ?3 AND conversation <> '')
		UNION SELECT project_slug FROM access_grants WHERE process_key IN (
			SELECT process FROM tree_marks WHERE account = ?1 AND client = ?2 AND conversation = ?3 AND conversation <> '')
		UNION SELECT project_slug FROM sessions
		WHERE account = ?1 AND external_client = ?2 AND claude_session_id = ?3 AND project_slug <> ''
		UNION SELECT s.project_slug FROM sessions x
		JOIN sessions a ON a.ambient = 1 AND a.account = ?1 AND a.agent_process = x.agent_process
		JOIN sessions s ON s.external_client = a.external_client AND s.claude_session_id = a.claude_session_id AND s.account = ?1
		WHERE x.ambient = 1 AND x.account = ?1 AND x.external_client = ?2 AND x.claude_session_id = ?3
		AND x.agent_process <> '' AND s.project_slug <> ''
		UNION SELECT s.project_slug FROM sessions x
		JOIN sessions s ON s.account = ?1 AND s.tree_process <> '' AND s.tree_process LIKE '%:' || replace(x.agent_process, '.', ':')
		WHERE x.ambient = 1 AND x.account = ?1 AND x.external_client = ?2 AND x.claude_session_id = ?3
		AND x.agent_process <> '' AND s.project_slug <> ''
		ORDER BY 1`, account, client, conversation)
}

// markProjectsTx reads one column of project slugs.
func markProjectsTx(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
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
	if err := readHandle(db).QueryRowContext(ctx, `SELECT COUNT(DISTINCT process) FROM tree_marks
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
