package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// The owner principal's declaration of a lock that exists adds the projects it
// names (AddProjects) and reports them; a second one adds nothing and leaves
// updated_at alone; a declaration never removes a project, and its Projects
// (the new lock's list) add nothing to a lock that exists.
func TestDeclareRepoLock_AddProjects(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	id := CWDIdentity{Host: "example-laptop", RepoRoot: "/work/app", Origin: "https://github.com/example/app"}
	first := lkTestDeclare(t, db, id, "main", "example-ops")
	require.True(t, first.Created)
	require.Empty(t, first.AddedProjects, "a new lock lists its Projects: nothing is added to it")

	declare := func(at time.Time, projects, add []string) RepoLockDeclared {
		t.Helper()
		out, err := DeclareRepoLock(ctx, db, RepoLockDeclaration{Name: "main", Aliases: lkAliases(t, id), Projects: projects,
			AddProjects: add, State: core.RepoLockActive, RecordAliases: true}, at)
		require.NoError(t, err)
		require.False(t, out.Created)
		require.Equal(t, first.Lock.ID, out.Lock.ID)
		return out
	}

	at := lkNow.Add(time.Minute)
	added := declare(at, []string{"example-dev", "example-ops"}, []string{"example-dev", "example-ops"})
	require.Equal(t, []string{"example-dev"}, added.AddedProjects, "only the project the lock did not list")
	require.Equal(t, []string{"example-dev", "example-ops"}, added.Lock.Projects)
	require.Equal(t, []string{"refs/heads/main"}, added.Lock.Refs, "the refs stand")
	require.Equal(t, core.RepoLockActive, added.Lock.State)
	require.True(t, added.Lock.UpdatedAt.Equal(at), "a new project bumps updated_at")

	again := declare(lkNow.Add(2*time.Minute), []string{"example-dev"}, []string{"example-dev"})
	require.Empty(t, again.AddedProjects, "idempotent")
	require.Equal(t, []string{"example-dev", "example-ops"}, again.Lock.Projects)
	require.True(t, again.Lock.UpdatedAt.Equal(at), "nothing new: updated_at stays")

	other := declare(lkNow.Add(3*time.Minute), []string{"example-web"}, []string{"example-web"})
	require.Equal(t, []string{"example-web"}, other.AddedProjects)
	require.Equal(t, []string{"example-dev", "example-ops", "example-web"}, other.Lock.Projects,
		"a declaration that names fewer projects removes none")

	plain := declare(lkNow.Add(4*time.Minute), []string{"example-mapped"}, nil)
	require.Empty(t, plain.AddedProjects, "Projects alone (a checkout's default) add nothing to a lock that exists")
	require.Equal(t, []string{"example-dev", "example-ops", "example-web"}, plain.Lock.Projects)
}

// Adding projects is the owner principal's: a declaration in any other state
// that carries them is refused before it touches anything, and the owner's
// declaration of a lock that still waits for the owner keeps its refusal and
// adds nothing.
func TestDeclareRepoLock_AddProjectsOwnerOnlyAndNotOnARequest(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	id := CWDIdentity{Host: "example-laptop", RepoRoot: "/work/app", Origin: "https://github.com/example/app"}

	asked, err := DeclareRepoLock(ctx, db, RepoLockDeclaration{Name: "main", Aliases: lkAliases(t, id), Projects: []string{"example-ops"},
		State: core.RepoLockRequested, Account: "_example_agent"}, lkNow)
	require.NoError(t, err)
	require.True(t, asked.Created)

	_, err = DeclareRepoLock(ctx, db, RepoLockDeclaration{Name: "main", Aliases: lkAliases(t, id), Projects: []string{"example-dev"},
		AddProjects: []string{"example-dev"}, State: core.RepoLockRequested, Account: "_example_agent"}, lkNow)
	require.ErrorIs(t, err, errLkAddProjects)

	out, err := DeclareRepoLock(ctx, db, RepoLockDeclaration{Name: "main", Aliases: lkAliases(t, id), Projects: []string{"example-dev"},
		AddProjects: []string{"example-dev"}, State: core.RepoLockActive, RecordAliases: true}, lkNow)
	require.ErrorIs(t, err, ErrRepoLockRequested)
	require.Empty(t, out.AddedProjects)
	l, ok, err := RepoLockByID(ctx, db, asked.Lock.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{"example-ops"}, l.Projects, "a refused declaration adds nothing")
	require.Equal(t, core.RepoLockRequested, l.State)

	_, err = DeclareRepoLock(ctx, db, RepoLockDeclaration{Name: "main", Aliases: lkAliases(t, id), AddProjects: []string{"a/b"},
		State: core.RepoLockActive}, lkNow)
	require.ErrorContains(t, err, "invalid project")
}

// A host lock takes the owner's added projects as a repo lock does: added,
// idempotent, never removed, owner-only, and refused on a waiting declaration.
func TestDeclareHostLock_AddProjects(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	first := lhDeclare(t, db, "example-host", "gate", 2, "example-ops")

	declare := func(at time.Time, add ...string) RepoLockDeclared {
		t.Helper()
		out, err := DeclareHostLock(ctx, db, HostLockDeclaration{Name: "gate", Host: "Example-Host.local", Slots: 5, Projects: add,
			AddProjects: add, State: core.RepoLockActive}, at)
		require.NoError(t, err)
		require.False(t, out.Created)
		require.Equal(t, first.ID, out.Lock.ID)
		return out
	}

	at := lkNow.Add(time.Minute)
	added := declare(at, "example-dev", "example-ops")
	require.Equal(t, []string{"example-dev"}, added.AddedProjects)
	require.Equal(t, []string{"example-dev", "example-ops"}, added.Lock.Projects)
	require.Equal(t, 2, added.Lock.Slots, "the slots stand")
	require.True(t, added.Lock.UpdatedAt.Equal(at))

	again := declare(lkNow.Add(2*time.Minute), "example-dev")
	require.Empty(t, again.AddedProjects, "idempotent")
	require.True(t, again.Lock.UpdatedAt.Equal(at))

	none := declare(lkNow.Add(3 * time.Minute))
	require.Empty(t, none.AddedProjects)
	require.Equal(t, []string{"example-dev", "example-ops"}, none.Lock.Projects, "a declaration naming none removes none")

	_, err := DeclareHostLock(ctx, db, HostLockDeclaration{Name: "gate", Host: "example-host", AddProjects: []string{"example-web"},
		Projects: []string{"example-web"}, State: core.RepoLockRequested, Account: "_example_agent"}, lkNow)
	require.ErrorIs(t, err, errLkAddProjects)

	req, err := DeclareHostLock(ctx, db, HostLockDeclaration{Name: "build", Host: "example-host", Projects: []string{"example-ops"},
		State: core.RepoLockRequested, Account: "_example_agent"}, lkNow)
	require.NoError(t, err)
	_, err = DeclareHostLock(ctx, db, HostLockDeclaration{Name: "build", Host: "example-host", AddProjects: []string{"example-dev"},
		State: core.RepoLockActive}, lkNow)
	require.ErrorIs(t, err, ErrRepoLockRequested)
	l, ok, err := RepoLockByID(ctx, db, req.Lock.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []string{"example-ops"}, l.Projects)
}
