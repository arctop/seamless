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
	// Projects are the projects whose text is about to be answered; none when
	// nothing is, and only what Conversation or Unknown carries is recorded.
	Projects []string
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
// m.Projects and, when m names a conversation, with every project that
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
	projects := markKeys(m.Projects)
	if m.Account == "" || len(procs) == 0 || (len(projects) == 0 && !named && !m.Unknown) {
		return fmt.Errorf("%s: account %q, projects %q, %d processes: nothing to mark", op, m.Account, projects, len(procs))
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
// of its sessions, in any status, and of its trees' marks, and the label
// entries its sessions heard.
func accountRecordProjectsTx(ctx context.Context, tx *sql.Tx, account string) ([]string, error) {
	return markProjectsTx(ctx, tx, accountRecordQuery, account)
}

// accountRecordQuery walks from each project to the next by migration 081's
// indexes rather than read every row the account has: it has few projects, and
// a mark for every process it ever ran. A start waits for the answer. The
// indexes are partial, so each step states their condition, that an account is
// named; and it bounds the project once, since given two lower bounds SQLite
// may seek by the first and read on to the second.
const accountRecordQuery = `WITH RECURSIVE
	marked(project) AS (
		SELECT '' UNION ALL
		SELECT (SELECT t.project FROM tree_marks t WHERE t.account = ?1 AND t.account > '' AND t.project > marked.project
			ORDER BY t.project LIMIT 1)
		FROM marked WHERE marked.project IS NOT NULL),
	homed(project) AS (
		SELECT '' UNION ALL
		SELECT (SELECT s.project_slug FROM sessions s WHERE s.account = ?1 AND s.account > '' AND s.project_slug > homed.project
			ORDER BY s.project_slug LIMIT 1)
		FROM homed WHERE homed.project IS NOT NULL)
	SELECT project FROM marked WHERE project <> ''
	UNION SELECT project FROM homed WHERE project <> ''
	UNION SELECT h.entry FROM held_labels h JOIN sessions s ON s.id = h.session_id WHERE s.account = ?1
	ORDER BY 1`

// conversationMarkProjectsTx returns the projects account's conversation
// holds: those of every mark on a process that spoke as it -- a process may
// have read under another conversation, or under none, what its agent then
// wrote into this one -- the targets of every grant such a process was given,
// the label entries it or the conversation heard (held_labels), and the
// projects of the conversation's sessions, in any status. A process a session
// row names that was never marked (an agent of a release before migration
// 080) counts by the row: the sessions of every conversation it ran, and the
// sessions its tree started with no conversation.
func conversationMarkProjectsTx(ctx context.Context, tx *sql.Tx, account, client, conversation string) ([]string, error) {
	return markProjectsTx(ctx, tx, `SELECT project FROM tree_marks
		WHERE account = ?1 AND project <> '' AND process IN (
			SELECT process FROM tree_marks WHERE account = ?1 AND client = ?2 AND conversation = ?3 AND conversation <> '')
		UNION SELECT project_slug FROM access_grants WHERE process_key IN (
			SELECT process FROM tree_marks WHERE account = ?1 AND client = ?2 AND conversation = ?3 AND conversation <> '')
		UNION SELECT entry FROM held_labels WHERE holder = 'conversation:' || ?2 || '/' || ?3 OR holder IN (
			SELECT 'process:' || process FROM tree_marks WHERE account = ?1 AND client = ?2 AND conversation = ?3 AND conversation <> '')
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

// Unmarked returns those of projects that not every one of processes is
// marked with for account, whatever conversation wrote each mark, sorted: what
// is left for MarkTree to add. With no account or no process nothing is
// marked, so it is every project.
func Unmarked(ctx context.Context, db *sql.DB, account string, processes, projects []string) ([]string, error) {
	procs, want := markKeys(processes), markKeys(projects)
	if account == "" || len(procs) == 0 || len(want) == 0 {
		return want, nil
	}
	args := make([]any, 0, len(procs)+len(want)+1)
	args = append(args, account)
	for _, p := range procs {
		args = append(args, p)
	}
	for _, p := range want {
		args = append(args, p)
	}
	marked := map[string]bool{}
	if err := eachRow(ctx, readHandle(db), `SELECT project, COUNT(DISTINCT process) FROM tree_marks
		WHERE account = ? AND process IN (`+placeholders(len(procs))+`) AND project IN (`+placeholders(len(want))+`)
		GROUP BY project`, args, func(rows *sql.Rows) error {
		var project string
		var n int
		if err := rows.Scan(&project, &n); err != nil {
			return err
		}
		marked[project] = n == len(procs)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("store.Unmarked: %w", err)
	}
	return slices.DeleteFunc(want, func(p string) bool { return marked[p] }), nil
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

// treeMarksCountQuery counts the marks and the processes they name in one pass
// over the table's own order, which keeps a process's marks together.
const treeMarksCountQuery = `SELECT COALESCE(SUM(marks), 0), COUNT(*) FROM (
	SELECT COUNT(*) AS marks FROM tree_marks GROUP BY account, process)`

// CountTreeMarks returns how many marks there are and how many processes they
// name, each in its own account's record: how the table grows, for doctor.
func CountTreeMarks(ctx context.Context, db *sql.DB) (marks, processes int, err error) {
	if err := readHandle(db).QueryRowContext(ctx, treeMarksCountQuery).Scan(&marks, &processes); err != nil {
		return 0, 0, fmt.Errorf("store.CountTreeMarks: %w", err)
	}
	return marks, processes, nil
}
