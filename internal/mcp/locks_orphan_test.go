package mcp_test

import (
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
	"github.com/arctop/seamless/internal/store"
)

// A `seam lock run` whose agent's shell has ended: it is no longer in the
// agent's process tree. What it was answered while it was, its own process is
// marked with (store.MarkTree), so it goes on as before. One no mark names --
// it took its hold from a daemon before migration 080 -- has its calls
// refused, all but the release of that hold, which it proves by the run id it
// minted.

const (
	lorphanRunA = "01KRVNRVNRVNRVNRVNRVNRVNRA"
	lorphanRunB = "01KRVNRVNRVNRVNRVNRVNRVNRB"
	// lorphanRefusal is today's refusal of a call whose session its own tree did
	// not start, whole but for the tool's name.
	lorphanRefusal = ": account _example_agent: this call is bound to a session in project " + frmApp + " that this agent's " +
		"own process tree did not start there, so what it reads would not count against where it writes -- start this " +
		"agent's own session there with session_start (no name), or work in the projects its sessions are in"
)

// lorphanRig is an agent of the family-shaped account in a plain member, a run of
// its on one connection, and two locks its project may hold: this machine's
// gate and a repository's main.
type lorphanRig struct {
	*frmRig
	session core.Session
	run     *mcpclient.Client
	tree    atomic.Pointer[[]access.ProcessToken]
	locks   map[string]lorphanLock
}

type lorphanLock struct {
	id     string
	target map[string]any
}

func newLorphanRig(t *testing.T) *lorphanRig {
	t.Helper()
	r := &lorphanRig{frmRig: newFRMRig(t, true)}
	require.NoError(t, store.SetFeaturesConfig(r.ctx, r.db, config.Features{FamilyFences: true, RepoLocks: true}))
	seam := access.ProcessToken{PID: 10, Version: 100, Boot: frmBoot}
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: frmBoot}
	r.session = r.ambient("_example_agent", "conv-a", frmApp, agent)
	r.tree.Store(&[]access.ProcessToken{seam, agent})
	r.run = r.dialTree("_example_agent", func() []access.ProcessToken { return *r.tree.Load() }, agent.AgentID())

	now := time.Now().UTC()
	host, err := store.DeclareHostLock(r.ctx, r.db, store.HostLockDeclaration{Name: "gate", Host: "laptop",
		Projects: []string{frmApp, frmWeb}, State: core.RepoLockActive}, now)
	require.NoError(t, err)
	origin := core.RepoLockAlias{Kind: core.RepoLockAliasOrigin, Alias: "example.com/co/app"}
	repo, err := store.DeclareRepoLock(r.ctx, r.db, store.RepoLockDeclaration{Name: "main", Aliases: []core.RepoLockAlias{origin},
		Projects: []string{frmApp, frmWeb}, State: core.RepoLockActive, RecordAliases: true}, now)
	require.NoError(t, err)
	r.locks = map[string]lorphanLock{
		"host": {id: host.Lock.ID, target: map[string]any{"kind": "host", "name": "gate"}},
		"repo": {id: repo.Lock.ID, target: map[string]any{"id": repo.Lock.ID}},
	}
	return r
}

// endShell ends the agent's shell: the run is its own tree now, a child of the
// system's first process, and no mark names it.
func (r *lorphanRig) endShell() {
	r.reparent()
	_, err := r.db.ExecContext(r.ctx, `DELETE FROM tree_marks WHERE process = ?`, (*r.tree.Load())[0].Key())
	require.NoError(r.t, err)
}

// reparent is endShell for a run the daemon marked.
func (r *lorphanRig) reparent() {
	seam := (*r.tree.Load())[:1]
	r.tree.Store(&seam)
}

func (r *lorphanRig) acquire(l lorphanLock, run string) {
	r.t.Helper()
	res := r.as(r.run, "locks_acquire", l.target, run)
	require.False(r.t, res.IsError, runText(r.t, res))
	require.Contains(r.t, runText(r.t, res), `"acquired":true`)
}

// as calls tool as the run named run, or as no run for "".
func (r *lorphanRig) as(cli *mcpclient.Client, tool string, args map[string]any, run string) *mcp.CallToolResult {
	r.t.Helper()
	if run == "" {
		res, err := cli.CallTool(r.ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: tool, Arguments: args}})
		require.NoError(r.t, err)
		return res
	}
	return callRun(r.t, r.ctx, cli, tool, args, run)
}

// holder is who holds the lock live, or the zero actor.
func (r *lorphanRig) holder(l lorphanLock) core.RepoLockActor {
	r.t.Helper()
	cur, ok, err := store.RepoLockByID(r.ctx, r.db, l.id)
	require.NoError(r.t, err)
	require.True(r.t, ok)
	switch {
	case !cur.HoldLive(time.Now().UTC()):
		return core.RepoLockActor{}
	case cur.IsHost():
		require.Len(r.t, cur.Holds, 1)
		return cur.Holds[0].RepoLockActor
	}
	return core.RepoLockActor{Session: cur.Holder, Run: cur.HolderRun}
}

// with is args and more, neither changed.
func with(args map[string]any, more map[string]any) map[string]any {
	out := map[string]any{}
	for _, m := range []map[string]any{args, more} {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// The shell has ended and the command after it: the run releases its own hold,
// and the next waiter has the lock at once rather than at the lease's end. The
// answer names the lock and nothing it would have to read to say more.
func TestOrphanedRun_ReleasesItsOwnHold(t *testing.T) {
	for _, kind := range []string{"host", "repo"} {
		t.Run(kind, func(t *testing.T) {
			r := newLorphanRig(t)
			l := r.locks[kind]
			r.acquire(l, lorphanRunA)
			r.endShell()

			res := r.as(r.run, "locks_release", l.target, lorphanRunA)
			require.False(t, res.IsError, runText(t, res))
			require.JSONEq(t, `{"released":true,"lock":{"id":"`+l.id+`"}}`, runText(t, res))
			require.Equal(t, core.RepoLockActor{}, r.holder(l))

			var payload string
			require.NoError(t, r.db.QueryRowContext(r.ctx, `SELECT payload FROM events WHERE kind = ? AND item_id = ? AND session_id = ?
				ORDER BY id DESC LIMIT 1`, string(core.EventRepoLockChanged), l.id, r.session.ID).Scan(&payload))
			require.Contains(t, payload, `"action":"released"`)
			require.Contains(t, payload, `"orphaned":true`)

			// It held one thing: a second release has nothing to prove.
			res = r.as(r.run, "locks_release", l.target, lorphanRunA)
			require.True(t, res.IsError)
			require.Equal(t, "locks_release"+lorphanRefusal, runText(t, res))
		})
	}
}

// A run the daemon marked holds what it was answered, so it goes on as its
// agent's session once the shell has ended: it keeps its lease alive, is still
// confined to what it read, is handed nothing that waits for the session, and
// lets go of its hold.
func TestOrphanedRun_AMarkedRunGoesOn(t *testing.T) {
	r := newLorphanRig(t)
	l := r.locks["host"]
	r.acquire(l, lorphanRunA)
	rnClaimLost(t, r, r.session)
	r.reparent()

	res := r.as(r.run, "locks_acquire", with(l.target, map[string]any{"lease_seconds": 600}), lorphanRunA)
	require.False(t, res.IsError, runText(t, res))
	require.Contains(t, runText(t, res), `"heartbeat":true`)
	require.Empty(t, clNoticeTexts(res))
	text := r.refused(r.run, "notes_create", map[string]any{"title": "out", "body": "Family content.", "project": frmTracker})
	require.Contains(t, text, "only into "+frmApp)

	res = r.as(r.run, "locks_release", l.target, lorphanRunA)
	require.False(t, res.IsError, runText(t, res))
	require.Equal(t, core.RepoLockActor{}, r.holder(l))
	require.Empty(t, clNoticeTexts(res))
	n, err := store.PendingClaimNoticeCount(r.ctx, r.db, r.session.ID)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the notice still waits for the session")
}

// The one call that goes through after its binding was refused hands out nothing
// either: the run is not the session, so a notice that waits for the session
// is neither in the release's answer nor used up by it.
func TestOrphanedRun_ReleaseCarriesNoNotice(t *testing.T) {
	r := newLorphanRig(t)
	l := r.locks["host"]
	r.acquire(l, lorphanRunA)
	rnClaimLost(t, r, r.session)
	r.endShell()

	res := r.as(r.run, "locks_release", l.target, lorphanRunA)
	require.False(t, res.IsError, runText(t, res))
	require.Empty(t, clNoticeTexts(res), "the answer alone")
	n, err := store.PendingClaimNoticeCount(r.ctx, r.db, r.session.ID)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the notice still waits for the session")
}

// Everything else the orphaned run asks is refused in today's words, whatever
// it gets wrong, and its hold stands.
func TestOrphanedRun_NothingButItsOwnRelease(t *testing.T) {
	for _, kind := range []string{"host", "repo"} {
		t.Run(kind, func(t *testing.T) {
			r := newLorphanRig(t)
			l := r.locks[kind]
			r.acquire(l, lorphanRunA)
			held := core.RepoLockActor{Session: r.session.ID, Run: lorphanRunA}
			before, _, err := store.RepoLockByID(r.ctx, r.db, l.id)
			require.NoError(t, err)
			other := r.ambient("_example_agent", "conv-o", frmApp, access.ProcessToken{PID: 90, Version: 900, Boot: frmBoot})
			r.endShell()

			for _, tc := range []struct {
				name string
				tool string
				args map[string]any
				run  string
			}{
				{"a refresh", "locks_acquire", with(l.target, map[string]any{"lease_seconds": 600}), lorphanRunA},
				{"an acquire that waits", "locks_acquire", with(l.target, map[string]any{"wait": true}), lorphanRunB},
				{"a list", "locks_list", nil, lorphanRunA},
				{"a declaration", "locks_declare", map[string]any{"kind": "host", "name": "build", "projects": []string{frmApp}}, lorphanRunA},
				{"a landing", "locks_land", map[string]any{"id": r.locks["repo"].id, "action": "take"}, lorphanRunA},
				{"a release naming no run", "locks_release", l.target, ""},
				{"a release naming another run", "locks_release", l.target, lorphanRunB},
				{"a release of another lock", "locks_release", map[string]any{"kind": "host", "name": "build"}, lorphanRunA},
				{"a release acting as another session", "locks_release", with(l.target, map[string]any{"session_id": other.ID}), lorphanRunA},
				{"a release naming another session", "locks_release", with(l.target, map[string]any{"session": "cc/conv-o"}), lorphanRunA},
			} {
				t.Run(tc.name, func(t *testing.T) {
					res := r.as(r.run, tc.tool, tc.args, tc.run)
					require.True(t, res.IsError, runText(t, res))
					require.Equal(t, tc.tool+lorphanRefusal, runText(t, res))
					require.Equal(t, held, r.holder(l))
				})
			}
			after, _, err := store.RepoLockByID(r.ctx, r.db, l.id)
			require.NoError(t, err)
			require.Equal(t, before, after, "no lease moved, nobody waits")

			res := r.as(r.run, "locks_release", l.target, lorphanRunA)
			require.False(t, res.IsError, runText(t, res))
		})
	}
}

// A malformed run id names no run, and a hold taken without one -- the
// session's own -- is released by no run id at all.
func TestOrphanedRun_AHoldMadeWithoutARunIsNotARuns(t *testing.T) {
	r := newLorphanRig(t)
	l := r.locks["host"]
	r.acquire(l, "")
	r.endShell()
	for _, run := range []any{lorphanRunA, "", "r1", 7} {
		res := callRun(t, r.ctx, r.run, "locks_release", l.target, run)
		require.True(t, res.IsError)
		require.Equal(t, "locks_release"+lorphanRefusal, runText(t, res), "%v", run)
	}
	res := r.as(r.run, "locks_release", l.target, "") // no run named at all
	require.True(t, res.IsError)
	require.Equal(t, "locks_release"+lorphanRefusal, runText(t, res))
	require.Equal(t, core.RepoLockActor{Session: r.session.ID}, r.holder(l))
}

// A run id is worth nothing to an agent that did not mint it. Another agent of
// the same account names the run's session and an id of its own: refused,
// whether or not its label covers that session. Another account cannot name
// the session at all, and even the right id does not help it.
func TestOrphanedRun_AnotherCallerIsRefused(t *testing.T) {
	r := newLorphanRig(t)
	l := r.locks["host"]
	r.acquire(l, lorphanRunA)
	held := core.RepoLockActor{Session: r.session.ID, Run: lorphanRunA}
	r.endShell()
	agent := access.ProcessToken{PID: 20, Version: 200, Boot: frmBoot}
	asA := with(l.target, map[string]any{"session": "cc/conv-a"})

	// No session anywhere in its tree: the refusal the orphan gets.
	stray := access.ProcessToken{PID: 40, Version: 400, Boot: frmBoot}
	cli := r.dial("_example_agent", []access.ProcessToken{stray}, stray.AgentID())
	res := r.as(cli, "locks_release", asA, lorphanRunB)
	require.True(t, res.IsError)
	require.Equal(t, "locks_release"+lorphanRefusal, runText(t, res))

	// A session in the family, so the binding is covered: the hold is not its.
	sibling := access.ProcessToken{PID: 30, Version: 300, Boot: frmBoot}
	r.ambient("_example_agent", "conv-s", frmWeb, sibling)
	cli = r.dial("_example_agent", []access.ProcessToken{{PID: 31, Version: 310, Boot: frmBoot}, sibling}, sibling.AgentID())
	res = r.as(cli, "locks_release", asA, lorphanRunB)
	require.True(t, res.IsError)
	require.Contains(t, runText(t, res), "is not held by this session")
	require.Equal(t, held, r.holder(l))

	// Another account, naming the session, then the agent's own process.
	member := access.ProcessToken{PID: 50, Version: 500, Boot: frmBoot}
	cli = r.dial("_example_member", []access.ProcessToken{member}, member.AgentID())
	for _, run := range []string{lorphanRunB, lorphanRunA} {
		res = r.as(cli, "locks_release", asA, run)
		require.True(t, res.IsError)
		require.NotContains(t, runText(t, res), "process tree")
		require.Equal(t, held, r.holder(l))
	}
	forged := r.dial("_example_member", []access.ProcessToken{member}, agent.AgentID())
	for _, args := range []map[string]any{l.target, with(l.target, map[string]any{"session_id": r.session.ID})} {
		res = r.as(forged, "locks_release", args, lorphanRunA)
		require.True(t, res.IsError, runText(t, res))
		require.Equal(t, held, r.holder(l))
	}
}

// A registry that cannot be read says nothing about the hold: a fault, marked
// as one, so the run asks again rather than leaving the lock held.
func TestOrphanedRun_AFaultIsAskedAgain(t *testing.T) {
	r := newLorphanRig(t)
	l := r.locks["host"]
	r.acquire(l, lorphanRunA)
	r.endShell()
	_, err := r.db.ExecContext(r.ctx, `ALTER TABLE repo_lock_projects RENAME TO repo_lock_projects_away`)
	require.NoError(t, err)
	res := r.as(r.run, "locks_release", l.target, lorphanRunA)
	require.True(t, res.IsError)
	require.Equal(t, true, res.Meta.AdditionalFields[mcpserver.RetryableMetaKey], runText(t, res))
	_, err = r.db.ExecContext(r.ctx, `ALTER TABLE repo_lock_projects_away RENAME TO repo_lock_projects`)
	require.NoError(t, err)
	res = r.as(r.run, "locks_release", l.target, lorphanRunA)
	require.False(t, res.IsError, runText(t, res))
}

// The run's id is its proof, so nothing the daemon answers, records or encodes
// carries it: not to the run, its session, a second waiter or the owner.
func TestLockRun_ItsIDIsNeverShown(t *testing.T) {
	r := newLorphanRig(t)
	owner := r.dial("owner", nil, "")
	sibling := access.ProcessToken{PID: 30, Version: 300, Boot: frmBoot}
	r.ambient("_example_agent", "conv-s", frmWeb, sibling)
	other := r.dial("_example_agent", []access.ProcessToken{{PID: 31, Version: 310, Boot: frmBoot}, sibling}, sibling.AgentID())
	var said []string
	say := func(cli *mcpclient.Client, tool string, args map[string]any, run string) {
		res := r.as(cli, tool, args, run)
		b, err := json.Marshal(res)
		require.NoError(t, err)
		said = append(said, string(b))
	}
	for _, l := range r.locks {
		say(r.run, "locks_acquire", l.target, lorphanRunA)
		say(r.run, "locks_acquire", with(l.target, map[string]any{"wait": true}), lorphanRunB)
		say(r.run, "locks_acquire", l.target, lorphanRunB) // refused: held
		say(r.run, "locks_release", l.target, "")          // refused: a run's
		say(other, "locks_acquire", l.target, "")
		say(other, "locks_release", with(l.target, map[string]any{"session": "cc/conv-a"}), "")
		cur, _, err := store.RepoLockByID(r.ctx, r.db, l.id)
		require.NoError(t, err)
		require.Equal(t, lorphanRunA, r.holder(l).Run, "the daemon knows it")
		require.Equal(t, []core.RepoLockActor{{Session: r.session.ID, Run: lorphanRunB}}, cur.Waiters)
		b, err := json.Marshal(cur)
		require.NoError(t, err)
		said = append(said, string(b))
	}
	for _, cli := range []*mcpclient.Client{r.run, other, owner} {
		say(cli, "locks_list", nil, "")
		say(cli, "locks_list", map[string]any{"kind": "host"}, "")
	}
	r.endShell()
	for _, l := range r.locks {
		say(r.run, "locks_release", l.target, lorphanRunB) // refused: a waiter's id
		say(r.run, "locks_release", l.target, lorphanRunA)
	}
	rows, err := r.db.QueryContext(r.ctx, `SELECT payload FROM events`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	events := 0
	for rows.Next() {
		var payload string
		require.NoError(t, rows.Scan(&payload))
		said = append(said, payload)
		events++
	}
	require.NoError(t, rows.Err())
	require.Positive(t, events)
	for _, s := range said {
		require.NotContains(t, s, lorphanRunA)
		require.NotContains(t, s, lorphanRunB)
	}
}

// A run with no agent above it holds as a session it started itself, and names
// it by session_id=: its release goes through with its shell ended, on the
// connection its session_start bound and, after a daemon restart, on one bound
// to nothing.
func TestOrphanedRun_ReleasesAsItsOwnSession(t *testing.T) {
	for _, conn := range []string{"same connection", "binding lost"} {
		for _, kind := range []string{"host", "repo"} {
			t.Run(conn+"/"+kind, func(t *testing.T) {
				r := newLorphanRig(t)
				l := r.locks[kind]
				job := access.ProcessToken{PID: 80, Version: 800, Boot: frmBoot}
				seam := access.ProcessToken{PID: 81, Version: 810, Boot: frmBoot}
				tree := []access.ProcessToken{seam, job}
				chain := func() []access.ProcessToken { return tree }
				cli := r.dialTree("_example_agent", chain, job.AgentID())
				id, _ := callJSON(t, r.ctx, cli, "session_start", map[string]any{"project": frmApp})["session_id"].(string)
				require.NotEmpty(t, id)
				args := with(l.target, map[string]any{"session_id": id})
				res := r.as(cli, "locks_acquire", args, lorphanRunA)
				require.False(t, res.IsError, runText(t, res))

				tree = tree[:1]
				if conn == "binding lost" {
					cli = r.dialTree("_example_agent", chain, job.AgentID())
				}
				res = r.as(cli, "locks_release", args, lorphanRunB)
				require.True(t, res.IsError, "another run's id proves nothing")
				res = r.as(cli, "locks_release", args, lorphanRunA)
				require.False(t, res.IsError, runText(t, res))
				require.Equal(t, core.RepoLockActor{}, r.holder(l))
			})
		}
	}
}
