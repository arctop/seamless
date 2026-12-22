package mcp_test

import (
	"context"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// TestProjectCreateMeetsTheWriteFence: creating a project is a write into it,
// judged by the same fence as the five durable creates that register an
// unknown slug (resolveWriteScopeUnconfined). A session at home in a fenced
// project creates none, whatever state it asks for; the refusal is the
// neighbour create's, word for word, and leaves no project behind.
func TestProjectCreateMeetsTheWriteFence(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "other-fenced", core.IsolationConfidential)

	for _, level := range []core.Isolation{core.IsolationConfidential, core.IsolationSealed} {
		home := "home-" + string(level)
		isolate(t, ctx, db, home, level)
		cli := bindClient(t, ctx, db, url, home)
		before, err := store.ListProjects(ctx, db)
		require.NoError(t, err)

		// The neighbour's refusal for a new slug is the reference.
		isErr, want := callErr(t, ctx, cli, "notes_create", map[string]any{"title": "t", "body": "b", "project": "fresh-" + string(level)})
		require.True(t, isErr, want)
		want = want[len("notes_create: "):]

		for _, state := range []string{"", "open", "confidential", "sealed"} {
			slug := "fresh-" + string(level)
			args := map[string]any{"name": "Words from " + home, "slug": slug, "description": "more words from " + home}
			if state != "" {
				args["isolation"] = state
			}
			isErr, txt := callErr(t, ctx, cli, "project_create", args)
			require.True(t, isErr, "%s home, isolation=%q: %s", level, state, txt)
			require.Equal(t, "project_create: "+want, txt, "%s home, isolation=%q", level, state)
			_, found, err := store.ProjectBySlug(ctx, db, slug)
			require.NoError(t, err)
			require.False(t, found, "%s home, isolation=%q: a refused create leaves no project", level, state)
		}

		// A slug that defaults from the name is judged the same.
		isErr, txt := callErr(t, ctx, cli, "project_create", map[string]any{"name": "Named Only " + string(level)})
		require.True(t, isErr, txt)
		_, found, err := store.ProjectBySlug(ctx, db, core.Slugify("Named Only "+string(level)))
		require.NoError(t, err)
		require.False(t, found)

		// An existing project outside the home answers with the fence, not
		// with its existence.
		isErr, txt = callErr(t, ctx, cli, "project_create", map[string]any{"name": "X", "slug": "other-fenced"})
		require.True(t, isErr, txt)
		require.NotContains(t, txt, "already exists")

		after, err := store.ListProjects(ctx, db)
		require.NoError(t, err)
		require.Len(t, after, len(before), "%s home: no project was registered", level)

		// The home itself is inside the fence: the call reaches the existence
		// check, as before.
		isErr, txt = callErr(t, ctx, cli, "project_create", map[string]any{"name": "Home", "slug": home})
		require.True(t, isErr, txt)
		require.Equal(t, `project_create: project slug "`+home+`" already exists`, txt)
	}
}

// TestProjectCreateStaysOpenToUnfencedCallers: what must not change. A
// connection bound to nothing, a session at home in an open project, and a
// session started elsewhere with session_start still create a project of any
// state, text included.
func TestProjectCreateStaysOpenToUnfencedCallers(t *testing.T) {
	ctx := context.Background()
	url, db := newServer(t)
	isolate(t, ctx, db, "open-home", core.IsolationOpen)

	unbound := dialClient(t, ctx, url, testKey)
	bound := bindClient(t, ctx, db, url, "open-home")
	started := dialClient(t, ctx, url, testKey)
	callJSON(t, ctx, started, "session_start", map[string]any{"project": "open-home"})

	cases := []struct {
		who string
		cli *mcpclient.Client
	}{{"unbound", unbound}, {"open-home", bound}, {"session-start", started}}
	for _, tc := range cases {
		for _, state := range core.Isolations {
			slug := tc.who + "-" + string(state)
			out := callJSON(t, ctx, tc.cli, "project_create", map[string]any{
				"name": "Name of " + slug, "slug": slug, "description": "about " + slug, "isolation": string(state),
			})
			require.Equal(t, slug, out["slug"], tc.who)
			p, found, err := store.ProjectBySlug(ctx, db, slug)
			require.NoError(t, err)
			require.True(t, found, slug)
			require.Equal(t, "Name of "+slug, p.Name)
			require.Equal(t, "about "+slug, p.Description)
			require.Equal(t, state, p.Isolation)
		}
	}
}
