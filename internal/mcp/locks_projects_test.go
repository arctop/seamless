package mcp_test

// The owner's re-declaration of a lock adds the projects it names: a lock's
// projects are no longer fixed at its creation, so a project created after the
// lock (a desk's dev project, say) can be listed on it without hand-written
// rows. Only the owner principal adds, only what it names, and nothing removes.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// lpEventProjects reads the projects the lock's newest projects_added event
// names; ok is false when there is none.
func lpEventProjects(t *testing.T, r *lkRig, lockID string) ([]string, bool) {
	t.Helper()
	var raw string
	err := r.db.QueryRow(`SELECT json_extract(payload, '$.projects') FROM events WHERE kind = ? AND item_id = ?
		AND json_extract(payload, '$.action') = ? ORDER BY ts DESC, id DESC LIMIT 1`,
		string(core.EventRepoLockChanged), lockID, core.RepoLockActionProjectsAdded).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false
	}
	require.NoError(t, err)
	var out []string
	require.NoError(t, json.Unmarshal([]byte(raw), &out))
	return out, true
}

// The owner adds the slugs it names to a repo lock that exists, and only
// those: a re-declaration that names none adds nothing, not even the project
// the declaring checkout maps to; naming one the lock lists already changes
// nothing; an unknown slug is refused; and the answer carries added_projects
// and a note that says what changed.
func TestLocksTools_OwnerAddsNamedProjectsToAnExistingLock(t *testing.T) {
	ctx := context.Background()
	r := lkNewRig(t)
	_, err := store.EnsureProject(ctx, r.db, "example-dev", "example-dev")
	require.NoError(t, err)
	origin := "https://example.com/team/open.git"

	first := callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/open", "repo_origin": origin})
	require.Equal(t, true, first["declared"])
	require.Equal(t, []any{}, first["added_projects"], "a new lock lists its projects: nothing is added to it")
	lock := lqLock(t, first["lock"])
	require.Equal(t, []any{"example-open"}, lock["projects"])
	id := lock["id"].(string)

	added := callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/open", "repo_origin": origin,
		"projects": []any{"example-dev", "example-open"}})
	require.Equal(t, false, added["declared"])
	require.Equal(t, []any{"example-dev"}, added["added_projects"], "only the project the lock did not list")
	require.Equal(t, []any{"example-dev", "example-open"}, lqLock(t, added["lock"])["projects"])
	require.Equal(t, []any{"refs/heads/main"}, lqLock(t, added["lock"])["refs"])
	require.Equal(t, "this repository's lock was already declared: its refs are unchanged, and it now also lists example-dev",
		added["note"])
	got, ok := lpEventProjects(t, r, id)
	require.True(t, ok, "a projects_added event")
	require.Equal(t, []string{"example-dev"}, got)

	again := callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/open", "repo_origin": origin,
		"projects": "example-dev"})
	require.Equal(t, []any{}, again["added_projects"])
	require.Contains(t, again["note"], "it already lists every project named, so nothing changed")

	// The checkout below maps to example-ops: a re-declaration that names no
	// project never adds the mapped one.
	plain := callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/ops", "repo_origin": origin})
	require.Equal(t, false, plain["declared"])
	require.Equal(t, []any{}, plain["added_projects"])
	require.Equal(t, []any{"example-dev", "example-open"}, lqLock(t, plain["lock"])["projects"], "the default is never added")
	require.Equal(t, "this repository's lock was already declared: its refs and projects are unchanged", plain["note"])

	isErr, text := callErr(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/open", "repo_origin": origin,
		"projects": []any{"example-dev", "example-nope"}})
	require.True(t, isErr)
	require.Contains(t, text, `no project "example-nope"`)
	l, ok, err := store.RepoLockByID(ctx, r.db, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{"example-dev", "example-open"}, l.Projects, "a refused declaration adds nothing")
}

// A restricted account's declaration adds no project to a lock that exists:
// on a lock it reaches, the answer says only the owner adds projects; on one
// it does not reach, naming a project it may write neither files nor adds
// anything, so re-declaring is no way into a lock.
func TestLocksTools_RestrictedAccountAddsNoProject(t *testing.T) {
	ctx := context.Background()
	r := lkNewRig(t)
	openOrigin, opsOrigin := "https://example.com/team/open.git", "https://example.com/team/ops.git"

	open := lqLock(t, callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/open", "repo_origin": openOrigin})["lock"])
	ops := lqLock(t, callJSON(t, ctx, r.owner, "locks_declare", map[string]any{"repo_root": "/work/ops", "repo_origin": opsOrigin})["lock"])

	mine := callJSON(t, ctx, r.agent, "locks_declare", map[string]any{"repo_root": "/work/open", "repo_origin": openOrigin,
		"projects": []any{"example-open"}})
	require.Equal(t, false, mine["declared"])
	require.Equal(t, []any{}, mine["added_projects"])
	require.Equal(t, "this repository's lock was already declared: its refs and projects are unchanged; only the owner "+
		"adds projects to a lock", mine["note"])

	isErr, text := callErr(t, ctx, r.agent, "locks_declare", map[string]any{"repo_root": "/work/ops", "repo_origin": opsOrigin,
		"projects": []any{"example-open"}})
	require.True(t, isErr)
	require.Contains(t, text, "this declaration cannot be filed from account _example_agent")
	l, ok, err := store.RepoLockByID(ctx, r.db, ops["id"].(string))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{"example-ops"}, l.Projects, "the account's project was not added")
	_, ok = lpEventProjects(t, r, ops["id"].(string))
	require.False(t, ok)
	_, ok = lpEventProjects(t, r, open["id"].(string))
	require.False(t, ok)
}

// A host lock takes the owner's named projects as a repo lock does, and a
// restricted account's re-declaration adds none.
func TestLocksTools_OwnerAddsNamedProjectsToAHostLock(t *testing.T) {
	ctx := context.Background()
	r := lkNewRig(t)
	here := lhDial(t, ctx, r.ownerURL, "example-host")
	agent := lhDial(t, ctx, r.agentURL, "example-host")

	first := callJSON(t, ctx, here, "locks_declare", map[string]any{"kind": "host", "name": "gate", "projects": "example-ops"})
	require.Equal(t, true, first["declared"])
	id := lqLock(t, first["lock"])["id"].(string)

	added := callJSON(t, ctx, here, "locks_declare", map[string]any{"kind": "host", "name": "gate", "slots": 3,
		"projects": []any{"example-open"}})
	require.Equal(t, false, added["declared"])
	require.Equal(t, []any{"example-open"}, added["added_projects"])
	lock := lqLock(t, added["lock"])
	require.Equal(t, []any{"example-open", "example-ops"}, lock["projects"])
	require.Equal(t, float64(1), lock["slots"], "the slots stand")
	require.Equal(t, "this machine's host lock of that name was already declared: its slots are unchanged, and it now "+
		"also lists example-open", added["note"])
	got, ok := lpEventProjects(t, r, id)
	require.True(t, ok)
	require.Equal(t, []string{"example-open"}, got)

	none := callJSON(t, ctx, here, "locks_declare", map[string]any{"kind": "host", "name": "gate"})
	require.Equal(t, []any{}, none["added_projects"])
	require.Equal(t, []any{"example-open", "example-ops"}, lqLock(t, none["lock"])["projects"], "nothing removed")

	// The agent reaches the lock now (example-open), and still adds nothing.
	mine := callJSON(t, ctx, agent, "locks_declare", map[string]any{"kind": "host", "name": "gate", "projects": "example-open"})
	require.Equal(t, []any{}, mine["added_projects"])
	require.Contains(t, mine["note"], "only the owner adds projects to a lock")
}

// An owner conversation that may not write the global scope adds no project:
// its declaration is refused whole, as an alias record is. The open
// conversation beside it is the negative control.
func TestLocksReach_AConfinedConversationAddsNoProject(t *testing.T) {
	ctx := context.Background()
	c := lqNewConfined(t)
	checkout := map[string]any{"host": "example-laptop", "repo_root": "/work/app", "repo_origin": "https://example.com/team/app.git"}

	_, err := store.EnsureProject(ctx, c.db, "example-shared", "example-shared")
	require.NoError(t, err)
	declared := lqLock(t, callJSON(t, ctx, c.open.cli, "locks_declare", checkout)["lock"])
	before, ok, err := store.RepoLockByID(ctx, c.db, declared["id"].(string))
	require.NoError(t, err)
	require.True(t, ok)

	withProjects := map[string]any{"projects": []any{"example-shared"}}
	for k, v := range checkout {
		withProjects[k] = v
	}
	isErr, text := callErr(t, ctx, c.confined.cli, "locks_declare", withProjects)
	require.True(t, isErr)
	require.Contains(t, text, "writes outside it are disabled", "the fence's own refusal")
	after, ok, err := store.RepoLockByID(ctx, c.db, declared["id"].(string))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, before.Projects, after.Projects)

	// The negative control: the open conversation beside it adds the project.
	added := callJSON(t, ctx, c.open.cli, "locks_declare", withProjects)
	require.Equal(t, []any{"example-shared"}, added["added_projects"])
}
