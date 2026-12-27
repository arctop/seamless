package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// Every table in the schema is either shadowed by the filtered handle or listed
// as exempt with a reason. A migration that adds a table fails here until
// someone decides which: an unclassified table is one the owner's console would
// read unfiltered.
func TestViewCoversEveryTable(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%' AND name NOT LIKE 'fts_%'`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	shadowed := map[string]bool{}
	for _, v := range viewTables {
		shadowed[v.name] = true
	}
	n := 0
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		_, exempt := viewExempt[name]
		require.True(t, shadowed[name] || exempt,
			"table %q is neither shadowed by store.OpenView (viewTables) nor listed in viewExempt with a reason", name)
		require.False(t, shadowed[name] && exempt, "table %q is both shadowed and exempt", name)
		n++
	}
	require.NoError(t, rows.Err())
	require.Positive(t, n)
}

func seedViewFixture(t *testing.T, db *sql.DB) (hiddenMem, shownMem, hiddenTask, hiddenSession, hiddenProposal string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	for _, slug := range []string{"example-finance", "example-ops"} {
		_, err := EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	ins := func(q string, args ...any) {
		t.Helper()
		_, err := db.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	ts := core.FormatTime(now)
	ins(`INSERT INTO memories_index (id, kind, name, description, project, file_path, content_hash, created_at, updated_at)
		VALUES ('m-hidden','gotcha','fin','secret','example-finance','memory/example-finance/fin.md','h',?,?),
		       ('m-shown','gotcha','ops','open','example-ops','memory/example-ops/ops.md','h',?,?),
		       ('m-global','gotcha','glob','global','','memory/_global/glob.md','h',?,?)`, ts, ts, ts, ts, ts, ts)
	ins(`INSERT INTO notes_index (id, title, slug, project, file_path, content_hash, created_at, updated_at)
		VALUES ('n-hidden','fin note','fin-note','example-finance','notes/example-finance/fin-note.md','h',?,?)`, ts, ts)
	ins(`INSERT INTO sessions (id, name, project_slug, created_at, updated_at)
		VALUES ('s-hidden','fin-sess','example-finance',?,?), ('s-shown','ops-sess','example-ops',?,?)`, ts, ts, ts, ts)
	ins(`INSERT INTO tasks (id, project_slug, title, created_at, updated_at)
		VALUES ('t-hidden','example-finance','fin task',?,?), ('t-shown','example-ops','ops task',?,?)`, ts, ts, ts, ts)
	ins(`INSERT INTO task_deps (task_id, depends_on) VALUES ('t-shown','t-hidden')`)
	// A task's earlier bodies are its content (migration 054).
	ins(`INSERT INTO task_body_revisions (task_id, revision, body, change, replaced_at)
		VALUES ('t-hidden',1,'the finance plan','replace',?), ('t-shown',1,'the ops plan','append',?)`, ts, ts)
	ins(`INSERT INTO trials (id, lab, project_slug, session_id, created_at)
		VALUES ('tr-hidden','lab','example-finance','s-hidden',?), ('tr-by-hidden-session','lab','','s-hidden',?), ('tr-shown','lab','example-ops','',?)`, ts, ts, ts)
	ins(`INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload) VALUES
		('e1',?,'tool.call','','example-finance','','{}'),
		('e2',?,'memory.read','','','m-hidden','{}'),
		('e3',?,'tool.call','s-hidden','','','{}'),
		('e4',?,'tool.call','s-shown','example-ops','m-shown','{}')`, ts, ts, ts, ts)
	ins(`INSERT INTO embeddings (item_id, kind, model, dims, vec, updated_at)
		VALUES ('m-hidden','memory','m',1,x'00000000',?), ('m-shown','memory','m',1,x'00000000',?)`, ts, ts)
	ins(`INSERT INTO retrieval_stats (item_id, inject_count) VALUES ('m-hidden', 3), ('m-shown', 2)`)
	ins(`INSERT INTO repo_map (host, path, slug, created_at) VALUES ('example-host','/work/fin','example-finance',?), ('example-host','/work/ops','example-ops',?)`, ts, ts)
	// A repo lock belongs to no project: the lock and its aliases stay; only
	// the listing of the hidden project goes.
	ins(`INSERT INTO repo_locks (id, name, refs, state, holder, created_at, updated_at) VALUES ('lk-1','main','["refs/heads/main"]','active','s-hidden',?,?)`, ts, ts)
	ins(`INSERT INTO repo_lock_aliases (lock_id, name, kind, alias, created_at) VALUES ('lk-1','main','origin','example.com/acme/app',?), ('lk-1','main','path','example-host:/work/fin',?)`, ts, ts)
	ins(`INSERT INTO repo_lock_projects (lock_id, project_slug) VALUES ('lk-1','example-finance'), ('lk-1','example-ops')`)
	// Its queue is no project's either: a waiter in the hidden project stays,
	// as its holder does (the console names neither).
	ins(`INSERT INTO repo_lock_waiters (lock_id, session_id, queued_at, place_until) VALUES ('lk-1','s-hidden',?,?), ('lk-1','s-shown',?,?)`, ts, ts, ts, ts)
	// The usage ledger's rows are their session's (migration 053).
	bucket := core.FormatTime(core.UsageBucketStart(now))
	ins(`INSERT INTO session_usage (session_id, bucket, model, thread, input_tokens, messages)
		VALUES ('s-hidden',?,'claude-x','main',7,1), ('s-shown',?,'claude-x','main',5,1)`, bucket, bucket)
	ph, err := CreateProposal(ctx, db, ProposalArchive, map[string]any{"id": "m-hidden", "project": "example-finance"})
	require.NoError(t, err)
	_, err = CreateProposal(ctx, db, ProposalMerge, map[string]any{"keep": map[string]any{"id": "m-shown"}, "drop": map[string]any{"id": "m-hidden"}})
	require.NoError(t, err)
	_, err = CreateProposal(ctx, db, ProposalArchive, map[string]any{"id": "m-shown", "project": "example-ops"})
	require.NoError(t, err)
	return "m-hidden", "m-shown", "t-hidden", "s-hidden", ph.ID
}

func TestOpenView_HidesTheSealedProjectEverywhere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, _, _, _, hiddenProposal := seedViewFixture(t, db)

	_, err = OpenView(path, nil)
	require.Error(t, err, "a filtered handle that filters nothing is refused")

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	ctx := context.Background()

	count := func(q string) int {
		t.Helper()
		var n int
		require.NoError(t, view.QueryRowContext(ctx, q).Scan(&n))
		return n
	}
	for _, c := range []struct {
		q    string
		want int
	}{
		{`SELECT COUNT(*) FROM projects WHERE slug = 'example-finance'`, 0},
		{`SELECT COUNT(*) FROM projects`, 1},
		{`SELECT COUNT(*) FROM memories_index`, 2}, // ops + global
		{`SELECT COUNT(*) FROM notes_index`, 0},
		{`SELECT COUNT(*) FROM sessions`, 1},
		{`SELECT COUNT(*) FROM tasks`, 1},
		{`SELECT COUNT(*) FROM task_deps`, 0}, // its depends_on is hidden
		{`SELECT COUNT(*) FROM trials`, 1},    // by project, and by session
		{`SELECT COUNT(*) FROM events`, 1},    // by project, item and session
		{`SELECT COUNT(*) FROM embeddings`, 1},
		{`SELECT COUNT(*) FROM retrieval_stats`, 1},
		{`SELECT COUNT(*) FROM repo_map`, 1},
		{`SELECT COUNT(*) FROM gardener_proposals`, 1}, // the merge naming a hidden memory is hidden too
		{`SELECT COUNT(*) FROM repo_locks`, 1},         // a repo lock is no project's
		{`SELECT COUNT(*) FROM repo_lock_aliases`, 2},
		{`SELECT COUNT(*) FROM repo_lock_projects`, 1}, // the hidden project's listing is hidden
		{`SELECT COUNT(*) FROM repo_lock_projects WHERE project_slug = 'example-finance'`, 0},
		{`SELECT COUNT(*) FROM repo_lock_waiters`, 2}, // the queue is no project's
		{`SELECT COUNT(*) FROM session_usage`, 1},     // hidden with its session
		{`SELECT COUNT(*) FROM session_usage WHERE session_id = 's-hidden'`, 0},
		{`SELECT COUNT(*) FROM task_body_revisions`, 1}, // hidden with its task
		{`SELECT COUNT(*) FROM task_body_revisions WHERE task_id = 't-hidden'`, 0},
	} {
		require.Equal(t, c.want, count(c.q), c.q)
	}
	revs, err := TaskBodyRevisions(ctx, view, "t-hidden")
	require.NoError(t, err)
	require.Empty(t, revs, "a hidden task's earlier bodies are hidden with it")
	revs, err = TaskBodyRevisions(ctx, view, "t-shown")
	require.NoError(t, err)
	require.Len(t, revs, 1)
	require.Equal(t, "the ops plan", revs[0].Body)

	// Through the store functions the console uses, not just raw SQL.
	_, found, err := MemoryByID(ctx, view, "m-hidden")
	require.NoError(t, err)
	require.False(t, found)
	_, found, err = ProposalByID(ctx, view, hiddenProposal)
	require.NoError(t, err)
	require.False(t, found)
	ps, err := ListProjects(ctx, view)
	require.NoError(t, err)
	require.Len(t, ps, 1)
	require.Equal(t, "example-ops", ps[0].Slug)

	// Writes fail loudly rather than landing.
	_, err = view.ExecContext(ctx, `UPDATE tasks SET title = 'x'`)
	require.Error(t, err)
	_, err = view.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES ('k','v')`)
	require.Error(t, err, "the handle is read-only, unshadowed tables included")

	// The view tracks rows written after it opened.
	_, err = db.ExecContext(ctx, `INSERT INTO tasks (id, project_slug, title, created_at, updated_at) VALUES ('t-late','example-finance','late','x','x')`)
	require.NoError(t, err)
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM tasks`))
	_, err = db.ExecContext(ctx, `INSERT INTO task_body_revisions (task_id, revision, body, change, replaced_at)
		VALUES ('t-late',1,'late plan','replace','x')`)
	require.NoError(t, err)
	require.Equal(t, 1, count(`SELECT COUNT(*) FROM task_body_revisions`))
}

// A task's revisions are hidden by the project the task is in now: a move
// into a hidden project takes them out of the view with the task, and a move
// back brings them back.
func TestOpenView_TaskRevisionsFollowTheirTask(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedViewFixture(t, db)
	ctx := context.Background()
	id := hrTask(t, db, "example-ops", "the ops plan, first draft")
	_, err = UpdateTask(ctx, db, id, TaskPatch{Body: hrStr("the ops plan")}, "", hrAt)
	require.NoError(t, err)

	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	visible := func() []string {
		t.Helper()
		revs, err := TaskBodyRevisions(ctx, view, id)
		require.NoError(t, err)
		return hrBodies(revs)
	}
	require.Equal(t, []string{"the ops plan, first draft"}, visible())
	_, err = UpdateTask(ctx, db, id, TaskPatch{ProjectSlug: hrStr("example-finance")}, "", hrAt)
	require.NoError(t, err)
	require.Empty(t, visible(), "moved into the hidden project, the revisions went with the task")
	_, err = UpdateTask(ctx, db, id, TaskPatch{ProjectSlug: hrStr("example-ops")}, "", hrAt)
	require.NoError(t, err)
	require.Equal(t, []string{"the ops plan, first draft"}, visible())
}

func TestAccessFilter_FTSAndCosine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	for _, row := range []struct{ id, project string }{{"m-fin", "example-finance"}, {"m-ops", "example-ops"}, {"m-conf", "example-conf"}, {"m-glob", ""}} {
		_, err := db.ExecContext(ctx, `INSERT INTO fts (item_id, kind, project, title, name, description, body) VALUES (?, 'memory', ?, '', 'ledger', '', 'ledger body')`, row.id, row.project)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO embeddings (item_id, kind, model, dims, vec, updated_at) VALUES (?, 'memory', 'm', 2, ?, 'x')`, row.id, EncodeVector([]float32{1, 0}))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO memories_index (id, kind, name, project, file_path, content_hash, created_at, updated_at)
			VALUES (?, 'gotcha', ?, ?, ?, 'h', 'x', 'x')`, row.id, row.id, row.project, "memory/"+row.id+".md")
		require.NoError(t, err)
	}
	p := testPeerPolicy(t)
	agent := testPeerAgent(t, p, "example-ops")
	ids := func(ctx context.Context) []string {
		hits, err := FTSSearch(ctx, db, "ledger", nil, nil, 10)
		require.NoError(t, err)
		var out []string
		for _, h := range hits {
			out = append(out, h.ItemID)
		}
		cos, err := CosineSearch(ctx, db, []float32{1, 0}, "m", nil, nil, 10)
		require.NoError(t, err)
		var cout []string
		for _, h := range cos {
			cout = append(cout, h.ItemID)
		}
		require.ElementsMatch(t, out, cout, "the two legs agree on reach")
		return out
	}
	require.ElementsMatch(t, []string{"m-fin", "m-ops", "m-conf", "m-glob"}, ids(ctx), "no View: everything")
	require.ElementsMatch(t, []string{"m-ops", "m-conf", "m-glob"}, ids(access.WithView(ctx, p.OwnerView())), "the owner: all but the locked project")
	require.ElementsMatch(t, []string{"m-ops", "m-glob"}, ids(access.WithView(ctx, agent)), "the restricted account: the open project it reaches plus global")
}

func testPeerPolicy(t *testing.T) *access.Policy {
	t.Helper()
	accounts := map[string]access.Account{"owner": {UID: 501, Name: "owner"}, "_example_agent": {UID: 470, Name: "_example_agent"}}
	p, err := access.New(config.PeerAuth{Owner: "owner", ForceLocked: []string{"example-finance"}, Restricted: config.BareRestricted("_example_agent")}, func(n string) (access.Account, error) {
		if a, ok := accounts[n]; ok {
			return a, nil
		}
		return access.Account{}, fmt.Errorf("no %s", n)
	})
	require.NoError(t, err)
	return p
}

func testPeerAgent(t *testing.T, p *access.Policy, open ...string) access.View {
	t.Helper()
	v, ok := p.PeerView(470)
	require.True(t, ok)
	return v.WithOpenProjects(open)
}

// CanRead/CanWrite give the View the first word: a restricted account's open
// project reads and writes, a locked one and global writes do not, and the
// owner reaches a locked project only under a lease.
func TestCanReadCanWrite_PeerAuth(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	for _, slug := range []string{"example-finance", "example-ops"} {
		_, err := EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	require.NoError(t, SetProjectIsolation(ctx, db, "example-finance", core.IsolationConfidential))
	p := testPeerPolicy(t)
	agentCtx := access.WithView(ctx, testPeerAgent(t, p, "example-ops"))
	ownCtx := access.WithView(ctx, p.OwnerView())

	for _, tc := range []struct {
		name           string
		ctx            context.Context
		caller, target string
		read, write    bool
	}{
		{"restricted account in an open project", agentCtx, "example-ops", "example-ops", true, true},
		{"restricted account reading global", agentCtx, "example-ops", "", true, false},
		{"restricted account reaching a locked project", agentCtx, "example-ops", "example-finance", false, false},
		{"owner bound to its project reaching the lock", ownCtx, "example-ops", "example-finance", false, false},
		{"owner bound INTO the lock still reads nothing", ownCtx, "example-finance", "example-finance", false, false},
		{"owner in its own project", ownCtx, "example-ops", "example-ops", true, true},
		{"no View: the isolation matrix alone", ctx, "example-ops", "example-finance", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := CanRead(tc.ctx, db, tc.caller, tc.target)
			require.NoError(t, err)
			require.Equal(t, tc.read, r, "read")
			w, err := CanWrite(tc.ctx, db, tc.caller, tc.target)
			require.NoError(t, err)
			require.Equal(t, tc.write, w, "write")
		})
	}
}

// The console's plain read handle sees what the writer committed, hides
// nothing, cannot write, and answers while the writer's connection is taken.
func TestOpenReads_BesideTheWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	reads, err := OpenReads(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = reads.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, SetSetting(ctx, db, "a-key", "1"))
	raw, found, err := GetSetting(ctx, reads, "a-key")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "1", raw)
	require.Error(t, SetSetting(ctx, reads, "a-key", "2"))

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	raw, _, err = GetSetting(ctx, reads, "a-key")
	require.NoError(t, err, "a read does not wait for a write under way")
	require.Equal(t, "1", raw)

	_, err = OpenReads(filepath.Join(t.TempDir(), "none.db"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// The pool hands each request the handle that hides exactly what it may not
// read: every locked project it holds nothing open on. Handles are cached per
// hidden set, at most 2^len(locked).
func TestOpenViews_PoolByHiddenSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedViewFixture(t, db)
	ctx := context.Background()
	_, err = EnsureProject(ctx, db, "example-legal", "example-legal")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO tasks (id, project_slug, title, created_at, updated_at) VALUES ('t-legal','example-legal','legal task','x','x')`)
	require.NoError(t, err)

	_, err = OpenViews(path, nil)
	require.Error(t, err, "a pool that hides nothing is refused")

	views, err := OpenViews(path, []string{"example-legal", "example-finance", "example-finance"})
	require.NoError(t, err)
	require.Equal(t, []string{"example-finance", "example-legal"}, views.Lockable())
	require.Equal(t, 1, views.Open(), "the base handle opens at once")

	tasks := func(h *sql.DB) []string {
		t.Helper()
		rows, err := h.QueryContext(ctx, `SELECT id FROM tasks ORDER BY id`)
		require.NoError(t, err)
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var id string
			require.NoError(t, rows.Scan(&id))
			out = append(out, id)
		}
		require.NoError(t, rows.Err())
		return out
	}
	base, err := views.For(nil)
	require.NoError(t, err)
	require.Equal(t, []string{"t-shown"}, tasks(base), "nothing open: every locked project hidden")
	again, err := views.For([]string{"example-ops"})
	require.NoError(t, err)
	require.Same(t, base, again, "opening a project that is not locked changes nothing")

	fin, err := views.For([]string{"example-finance"})
	require.NoError(t, err)
	require.NotSame(t, base, fin)
	require.Equal(t, []string{"t-hidden", "t-shown"}, tasks(fin), "the open project reads; the other locked one stays hidden")
	require.Equal(t, []string{"example-legal"}, views.Hidden([]string{"example-finance"}))

	both, err := views.For([]string{"example-legal", "example-finance"})
	require.NoError(t, err)
	require.Equal(t, []string{"t-hidden", "t-legal", "t-shown"}, tasks(both))
	_, err = both.ExecContext(ctx, `UPDATE tasks SET title = 'x'`)
	require.Error(t, err, "a handle that hides nothing is still read-only")

	for _, open := range [][]string{{"example-finance"}, {"example-legal"}, {"example-finance", "example-legal"}, nil} {
		_, err := views.For(open)
		require.NoError(t, err)
	}
	require.Equal(t, 4, views.Open(), "one handle per hidden set: 2^2")

	require.NoError(t, views.Close())
	require.NoError(t, views.Close(), "closing twice is harmless")
	_, err = views.For(nil)
	require.ErrorIs(t, err, ErrViewsClosed)
}

// An event about a gardener proposal is shown as its proposal is: gone with
// one that names something hidden, wherever in its payload, and there with
// one that does not. The event itself names no project.
func TestOpenView_AnEventAboutAProposalFollowsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedViewFixture(t, db)
	ctx, ts := context.Background(), core.FormatTime(time.Now().UTC())
	for name, payload := range map[string]map[string]any{
		"shown":  {"id": "m-shown", "project": "example-ops"},
		"hidden": {"id": "m-hidden"},
		"nested": {"keep": map[string]any{"id": "m-shown"}, "drop": []any{map[string]any{"id": "m-hidden"}}},
	} {
		p, err := CreateProposal(ctx, db, ProposalRekind, payload)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, item_id, payload) VALUES (?,?,'gardener.proposal',?,'{}')`, "about-"+name, ts, p.ID)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO events (id, ts, kind, item_id, payload) VALUES ('about-none',?,'gardener.proposal','no-such-proposal','{}')`, ts)
	require.NoError(t, err)
	about := func(h *sql.DB) (out []string) {
		require.NoError(t, eachRow(ctx, h, `SELECT id FROM events WHERE id LIKE 'about-%' ORDER BY id`, nil, func(rows *sql.Rows) error {
			var id string
			err := rows.Scan(&id)
			out = append(out, id)
			return err
		}))
		return out
	}
	view, err := OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	require.Equal(t, []string{"about-hidden", "about-nested", "about-none", "about-shown"}, about(db))
	require.Equal(t, []string{"about-none", "about-shown"}, about(view))
}
