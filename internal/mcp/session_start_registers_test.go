package mcp_test

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// session_start registers the project it starts in, by the name the call gives
// or the repository its directory is in. A start refused for where the
// conversation may work registers neither: no project row, no mapping.
func TestSessionStart_ARefusedStartRegistersNothing(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "a-new-checkout")
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", repo).Run())
	const others = "someone:a-session"
	calls := map[string]map[string]any{
		"a project it names":                {"project": "a-new-name"},
		"a repository on this machine":      {"cwd": repo, "host": ""},
		"a repository on another":           {"cwd": "/work/a-far-checkout", "repo_root": "/work/a-far-checkout", "host": "far"},
		"a worktree of one on another":      {"cwd": "/work/wt/x", "repo_root": "/work/wt/x", "main_worktree_root": "/work/a-far-checkout", "host": "far"},
		"a project it names, by a new name": {"project": "a-new-name", "name": "sess/another"},
		"a session of another account":      {"project": "a-new-name", "name": others},
	}
	for _, o := range fsOrigins {
		for name, args := range calls {
			t.Run(o.name+"/"+name, func(t *testing.T) {
				r := newFSRig(t, o)
				ctx := t.Context()
				now := time.Now().UTC()
				require.NoError(t, store.CreateSession(ctx, r.db, core.Session{ID: "01THEIRS000000000000000000", Name: others,
					Status: core.SessionActive, Source: "explicit", Account: "someone", CreatedAt: now, UpdatedAt: now}))
				state := func() (int, int) {
					projects, err := store.ListProjects(ctx, r.db)
					require.NoError(t, err)
					rows, err := store.RepoMapRows(ctx, r.db)
					require.NoError(t, err)
					return len(projects), len(rows)
				}
				projects, rows := state()
				isErr, text := callErr(t, ctx, r.cli, "session_start", args)
				gotProjects, gotRows := state()
				if o.home == gOps && args["name"] != others {
					require.False(t, isErr, text)
					require.Equal(t, projects+1, gotProjects, "a conversation that holds nothing fenced starts a new project")
					return
				}
				require.True(t, isErr, text)
				if args["name"] == others {
					require.Contains(t, text, "a session belongs to the account that started it")
				} else {
					require.Contains(t, text, "this conversation holds content from")
				}
				require.Equal(t, projects, gotProjects, "no project is registered")
				require.Equal(t, rows, gotRows, "nor is a repository mapped")
			})
		}
	}
}
