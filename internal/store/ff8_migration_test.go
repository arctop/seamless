package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// FF8 (plan family-fences-board-warrants): a database written before family
// fences -- open families in the project_families setting, standalone
// confidential and sealed projects, a parent link, tasks in every state,
// sessions and a recorded flow -- upgrades through migrations 064 to 068
// unchanged, and today's judgments of it are exactly the previous release's.
//
// TestFF8Migration_RowsUpgradeUnchanged compares every pre-064 table's rows,
// column by column, before and after the upgrade.
// TestFF8Migration_JudgmentsMatchThePreviousRelease runs the same judgments
// the previous release could run (the matrix, the isolation reads, the open
// families, the queues, a claim, a record's destination) on the upgraded
// database and compares them with testdata/ff8_upgrade_judgments.golden,
// which that release's code wrote over the same seed: the before/after is a
// real one. The seed is raw SQL, so the same file runs on both trees; record
// the golden again only from a tree without migration 064, with
// FF8_RECORD_GOLDEN=1.

const ff8GoldenPath = "testdata/ff8_upgrade_judgments.golden"

// ff8Projects is the seed's projects: an open family of two plus a child of
// one, an open standalone project, a confidential and a sealed standalone
// project; and the global scope, last.
var ff8Projects = []string{"example-app", "example-web", "example-child", "example-docs", "example-conf", "example-seal", ""}

// ff8OpenPre064 opens a database migrated up to the last migration before
// 064 (all of them on a tree that has none), and returns it with the full
// list and where the cut fell.
func ff8OpenPre064(t *testing.T) (*sql.DB, []Migration, int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "seam.db")+"?_pragma=foreign_keys(1)")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	all := migrationList()
	cut := len(all)
	for i, m := range all {
		if m.Version == 64 {
			cut = i
		}
	}
	require.NoError(t, migrate(db, all[:cut]))
	return db, all, cut
}

// ff8Seed writes today's world with raw SQL, as the previous release left
// it: fixed ids and times, so both trees seed byte for byte alike.
func ff8Seed(t *testing.T, db *sql.DB) {
	t.Helper()
	const at = "2026-12-01T10:00:00.000000000Z"
	stmts := []string{
		`INSERT INTO projects (id, slug, name, created_at, updated_at, isolation, parent_slug) VALUES
			('01KP0000000000000000000APP', 'example-app', 'App', '` + at + `', '` + at + `', 'open', ''),
			('01KP0000000000000000000WEB', 'example-web', 'Web', '` + at + `', '` + at + `', 'open', ''),
			('01KP000000000000000000CHLD', 'example-child', 'Child', '` + at + `', '` + at + `', 'open', 'example-app'),
			('01KP0000000000000000000DOC', 'example-docs', 'Docs', '` + at + `', '` + at + `', 'open', ''),
			('01KP000000000000000000CONF', 'example-conf', 'Conf', '` + at + `', '` + at + `', 'confidential', ''),
			('01KP000000000000000000SEAL', 'example-seal', 'Seal', '` + at + `', '` + at + `', 'sealed', '')`,
		`INSERT INTO settings (key, value) VALUES ('project_families', '{"example-team":["example-app","example-web"]}')`,
		`INSERT INTO sessions (id, name, project_slug, status, findings, claude_session_id, external_client, ambient, account,
			created_at, updated_at) VALUES
			('01KS00000000000000000000A1', 'cc/app', 'example-app', 'completed', 'APP-FINDINGS', 'conv-1', 'claude-code', 1, '',
				'` + at + `', '` + at + `'),
			('01KS00000000000000000000A2', 'link-conf', 'example-conf', 'completed', 'CONF-FINDINGS', 'conv-1', 'claude-code', 0, '',
				'` + at + `', '2026-12-01T10:05:00.000000000Z'),
			('01KS00000000000000000000A3', 'cc/web', 'example-web', 'active', '', 'conv-2', 'claude-code', 1, '_example_agent',
				'` + at + `', '` + at + `'),
			('01KS00000000000000000000A4', 'cc/seal', 'example-seal', 'active', '', 'conv-3', 'claude-code', 1, '',
				'` + at + `', '` + at + `')`,
		`INSERT INTO tasks (id, project_slug, title, body, status, created_at, updated_at, plan_slug, claimed_by,
			lease_expires_at, kind, gate_who, gate_what) VALUES
			('01KT000000000000000000APP1', 'example-app', 'app ready', 'b', 'open', '` + at + `', '` + at + `', '', '', NULL, 'step', '', ''),
			('01KT000000000000000000APP2', 'example-app', 'app blocked', 'b', 'open', '` + at + `', '` + at + `', '', '', NULL, 'step', '', ''),
			('01KT000000000000000000APP3', 'example-app', 'app gated', 'b', 'open', '` + at + `', '` + at + `', '', '', NULL, 'step', 'owner', 'sign'),
			('01KT000000000000000000APP4', 'example-app', 'app step', 'b', 'open', '` + at + `', '` + at + `', 'example-plan', '', NULL, 'step', '', ''),
			('01KT000000000000000000APP5', 'example-app', 'app held', 'b', 'in_progress', '` + at + `', '` + at + `', '', '01KS00000000000000000000A1',
				'2099-01-01T00:00:00.000000000Z', 'step', '', ''),
			('01KT000000000000000000CNF1', 'example-conf', 'conf ready', 'b', 'open', '` + at + `', '` + at + `', '', '', NULL, 'step', '', ''),
			('01KT000000000000000000SEL1', 'example-seal', 'seal ready', 'b', 'open', '` + at + `', '` + at + `', '', '', NULL, 'step', '', ''),
			('01KT000000000000000000WEB1', 'example-web', 'web done', 'b', 'done', '` + at + `', '` + at + `', '', '', NULL, 'step', '', '')`,
		`INSERT INTO task_deps (task_id, depends_on) VALUES ('01KT000000000000000000APP2', '01KT000000000000000000CNF1')`,
		`INSERT INTO access_approvals (id, project_slug, kind, challenge, status, requested_at, expires_at, lease_seconds,
			peer_uid, peer_pid, process_key, from_project) VALUES
			('01KA0000000000000000000001', 'example-conf', 'grant', zeroblob(32), 'approved', '` + at + `', '` + at + `', 3600,
				501, 10, 'k', 'example-app')`,
		`INSERT INTO access_flows (id, approval_id, holder, from_project, to_project, created_at) VALUES
			('01KF0000000000000000000001', '01KA0000000000000000000001', 'claude-code/conv-1', 'example-conf', 'example-app', '` + at + `')`,
	}
	for _, s := range stmts {
		_, err := db.Exec(s)
		require.NoError(t, err, s)
	}
}

// ff8Tables lists the database's tables, the FTS shadow tables aside.
func ff8Tables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'fts%'
		AND name <> 'schema_migrations' ORDER BY name`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		out = append(out, name)
	}
	require.NoError(t, rows.Err())
	return out
}

// ff8Columns lists table's columns in order.
func ff8Columns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		out = append(out, name)
	}
	require.NoError(t, rows.Err())
	return out
}

// ff8Dump renders table's rows over cols, ordered by every column (some
// tables have no rowid).
func ff8Dump(t *testing.T, db *sql.DB, table string, cols []string) string {
	t.Helper()
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = `"` + c + `"`
	}
	rows, err := db.Query(`SELECT ` + strings.Join(quoted, ", ") + ` FROM "` + table + `" ORDER BY ` + strings.Join(quoted, ", "))
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		require.NoError(t, rows.Scan(ptrs...))
		for i, v := range vals {
			if raw, ok := v.([]byte); ok {
				vals[i] = fmt.Sprintf("%x", raw)
			}
		}
		fmt.Fprintln(&b, vals...)
	}
	require.NoError(t, rows.Err())
	return b.String()
}

func TestFF8Migration_RowsUpgradeUnchanged(t *testing.T) {
	db, all, cut := ff8OpenPre064(t)
	if cut == len(all) {
		t.Skip("this tree has no migration 064: nothing to upgrade through")
	}
	ff8Seed(t, db)
	before := map[string]string{}
	cols := map[string][]string{}
	tables := ff8Tables(t, db)
	for _, table := range tables {
		cols[table] = ff8Columns(t, db, table)
		before[table] = ff8Dump(t, db, table, cols[table])
	}

	require.NoError(t, migrate(db, all))
	var versions []int
	for _, m := range all[cut:] {
		versions = append(versions, m.Version)
	}
	require.Equal(t, []int{64, 65, 66, 67, 68}, versions[:min(5, len(versions))], "the wave's migrations, then any later ones")

	for _, table := range tables {
		require.Subset(t, ff8Columns(t, db, table), cols[table], "%s keeps every column", table)
		require.Equal(t, before[table], ff8Dump(t, db, table, cols[table]), "%s's rows read exactly as before", table)
	}
	for _, table := range ff8Tables(t, db) {
		if slices.Contains(tables, table) {
			continue
		}
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM "`+table+`"`).Scan(&n))
		require.Zero(t, n, "new table %s starts empty", table)
	}
	var native int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM tasks WHERE approval_state = '' AND approved_hash = ''
		AND approved_at IS NULL AND approved_by = ''`).Scan(&native))
	require.Equal(t, 8, native, "every task reads as native: written where it lives")
}

// ff8Judgments is what the previous release could judge of the seeded
// database, rendered deterministically: titles and slugs, never ids or times.
func ff8Judgments(t *testing.T, db *sql.DB) string {
	t.Helper()
	ctx := context.Background()
	var b strings.Builder
	word := func(p string) string {
		if p == "" {
			return "global"
		}
		return p
	}
	fmt.Fprintln(&b, "# the matrix: caller -> target  read write session")
	for _, caller := range ff8Projects {
		for _, target := range ff8Projects {
			r, err := CanRead(ctx, db, caller, target)
			require.NoError(t, err)
			w, err := CanWrite(ctx, db, caller, target)
			require.NoError(t, err)
			s, err := CanReadSession(ctx, db, caller, target)
			require.NoError(t, err)
			fmt.Fprintf(&b, "%s -> %s  %v %v %v\n", word(caller), word(target), r, w, s)
		}
	}
	fmt.Fprintln(&b, "# isolation")
	for _, p := range ff8Projects[:len(ff8Projects)-1] {
		iso, err := IsolationOf(ctx, db, p)
		require.NoError(t, err)
		fmt.Fprintf(&b, "%s %s\n", p, iso)
	}
	isolated, err := IsolatedSlugs(ctx, db, ff8Projects[:len(ff8Projects)-1])
	require.NoError(t, err)
	for _, i := range isolated {
		fmt.Fprintf(&b, "isolated %s %s\n", i.Slug, i.State)
	}
	fmt.Fprintln(&b, "# open families")
	families, err := ProjectFamilies(ctx, db)
	require.NoError(t, err)
	names := make([]string, 0, len(families))
	for name := range families {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Fprintf(&b, "%s %v\n", name, families[name])
	}
	for _, p := range ff8Projects[:len(ff8Projects)-1] {
		sibs, err := SiblingProjects(ctx, db, p)
		require.NoError(t, err)
		fmt.Fprintf(&b, "siblings of %s %v\n", p, sibs)
	}
	fmt.Fprintln(&b, "# queues")
	titles := func(ts []core.Task) []string {
		out := make([]string, 0, len(ts))
		for _, task := range ts {
			out = append(out, task.Title)
		}
		return out
	}
	for _, p := range ff8Projects[:len(ff8Projects)-1] {
		ready, err := ReadyTasks(ctx, db, p)
		require.NoError(t, err)
		blocked, err := BlockedTasks(ctx, db, p)
		require.NoError(t, err)
		var bl []string
		for _, bt := range blocked {
			bl = append(bl, bt.Task.Title+" <- "+strings.Join(titles(bt.Blockers), ","))
		}
		listed, err := ListTasks(ctx, db, p, "")
		require.NoError(t, err)
		plan, err := ReadyTasksForPlan(ctx, db, p, "example-plan")
		require.NoError(t, err)
		fmt.Fprintf(&b, "%s ready %v blocked %v listed %v plan %v\n", p, titles(ready), bl, titles(listed), titles(plan))
	}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	_, err = ClaimTask(ctx, db, "01KT000000000000000000APP1", "01KS00000000000000000000A3", 15*time.Minute, now)
	fmt.Fprintf(&b, "claim ready: %v\n", err == nil)
	_, err = ClaimTask(ctx, db, "01KT000000000000000000APP2", "01KS00000000000000000000A3", 15*time.Minute, now)
	fmt.Fprintf(&b, "claim blocked: blocked=%v\n", errors.Is(err, ErrTaskBlocked))
	_, err = ClaimTask(ctx, db, "01KT000000000000000000APP3", "01KS00000000000000000000A3", 15*time.Minute, now)
	fmt.Fprintf(&b, "claim gated: gated=%v\n", errors.Is(err, ErrTaskGated))
	fmt.Fprintln(&b, "# record destinations")
	for _, conv := range []string{"conv-1", "conv-2", "conv-3"} {
		d, err := RecordDestinationOf(ctx, db, "claude-code", conv)
		require.NoError(t, err)
		home, ok := d.Home()
		fmt.Fprintf(&b, "%s kind=%v fenced=%v home=%q,%v\n", conv, d.Kind, d.Fenced, home, ok)
	}
	return b.String()
}

func TestFF8Migration_JudgmentsMatchThePreviousRelease(t *testing.T) {
	db, all, _ := ff8OpenPre064(t)
	ff8Seed(t, db)
	require.NoError(t, migrate(db, all))
	got := ff8Judgments(t, db)
	if os.Getenv("FF8_RECORD_GOLDEN") == "1" {
		require.NoError(t, os.MkdirAll(filepath.Dir(ff8GoldenPath), 0o755))
		require.NoError(t, os.WriteFile(ff8GoldenPath, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(ff8GoldenPath)
	require.NoError(t, err)
	require.Equal(t, string(want), got, "today's judgments of an upgraded database are the previous release's")
}
