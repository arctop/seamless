package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// familyTestDB registers one open project and one project per fenced state.
func familyTestDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	for slug, state := range map[string]core.Isolation{
		"app":    core.IsolationOpen,
		"secret": core.IsolationConfidential,
		"vault":  core.IsolationSealed,
	} {
		require.NoError(t, store.CreateProject(ctx, db, core.Project{
			ID: "01" + slug, Slug: slug, Name: slug, Isolation: state,
			CreatedAt: now, UpdatedAt: now,
		}))
	}
	return ctx, db
}

// A family is a briefing cross-over surface, so an isolated project may not join
// one -- isolation requires a standalone project. The refusal is the whole
// command: no member of the batch lands.
func TestFamilyAdd_RejectsIsolatedProjects(t *testing.T) {
	ctx, db := familyTestDB(t)

	for _, tt := range []struct {
		name  string
		args  []string
		wants string
	}{
		{"confidential member", []string{"acme", "app", "secret"}, "secret is confidential"},
		{"sealed member", []string{"acme", "vault"}, "vault is sealed"},
		{"both", []string{"acme", "secret", "vault"}, "secret is confidential, vault is sealed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := familyAdd(ctx, db, tt.args)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.wants)
			require.Contains(t, err.Error(), "must stand alone")

			families, err := store.ProjectFamilies(ctx, db)
			require.NoError(t, err)
			require.Empty(t, families, "a refused add writes nothing at all")
		})
	}

	// Open projects (and slugs that are not registered yet) still go through.
	require.NoError(t, familyAdd(ctx, db, []string{"acme", "app", "future-repo"}))
	families, err := store.ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, []string{"app", "future-repo"}, families["acme"])
}

// familyFence fences family over members as the owner confirms it.
func familyFence(t *testing.T, ctx context.Context, db *sql.DB, family string, level core.Isolation, members ...string) {
	t.Helper()
	change := store.FamilyChange{Kind: store.FamilyChangeFence, Family: family, Level: level, Members: members}
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	p, err := store.PreviewFamilyChange(ctx, db, change, now)
	require.NoError(t, err)
	_, err = store.ApplyFamilyChange(ctx, db, change, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, now)
	require.NoError(t, err)
}

// list shows fenced families beside the open ones, with their level and each
// member's role.
func TestFamilyList_ShowsFencedFamilies(t *testing.T) {
	ctx, db := familyTestDB(t)
	require.NoError(t, store.CreateProject(ctx, db, core.Project{ID: "01web", Slug: "web", Name: "web",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}))
	familyFence(t, ctx, db, "example-co", core.IsolationConfidential, "app", "web", "secret")
	out := captureStdout(t, func() error { return familyList(ctx, db) })
	require.Contains(t, out, "example-co [fenced, confidential]: app (plain), secret (confidential compartment), web (plain)")
}

// list --json prints each fenced family with its members' project ids and
// roles, and no open family; the text form is unchanged beside it.
func TestFamilyList_JSONCarriesProjectIDs(t *testing.T) {
	ctx, db := familyTestDB(t)
	require.NoError(t, store.CreateProject(ctx, db, core.Project{ID: "01web", Slug: "web", Name: "web",
		CreatedAt: time.Now(), UpdatedAt: time.Now()}))
	familyFence(t, ctx, db, "example-co", core.IsolationConfidential, "app", "web", "secret")
	_, err := store.AddFamilyMembers(ctx, db, "open-one", []string{"future-repo"})
	require.NoError(t, err)

	var buf strings.Builder
	require.NoError(t, familyListJSON(ctx, db, &buf))
	var got []map[string]any
	require.NoError(t, json.Unmarshal([]byte(buf.String()), &got), buf.String())
	require.Len(t, got, 1, "fenced families only")
	require.Equal(t, "example-co", got[0]["name"])
	require.Equal(t, "confidential", got[0]["isolation"])
	require.Equal(t, []any{
		map[string]any{"slug": "app", "id": "01app", "compartment": false},
		map[string]any{"slug": "secret", "id": "01secret", "compartment": true, "level": "confidential"},
		map[string]any{"slug": "web", "id": "01web", "compartment": false},
	}, got[0]["members"])
	require.NotContains(t, got[0], "flows", "no standing flow, no flows key")

	text := captureStdout(t, func() error { return familyList(ctx, db) })
	require.Contains(t, text, "example-co [fenced, confidential]: app (plain), secret (confidential compartment), web (plain)")
	require.Contains(t, text, "open-one: future-repo")
}

// With no fenced family, list --json prints an empty array, never null.
func TestFamilyList_JSONEmpty(t *testing.T) {
	ctx, db := familyTestDB(t)
	var buf strings.Builder
	require.NoError(t, familyListJSON(ctx, db, &buf))
	require.Equal(t, "[]\n", buf.String())
}

// list takes --json and nothing else, refused before anything is opened.
func TestFamilyList_Args(t *testing.T) {
	for _, tt := range []struct {
		args []string
		json bool
		err  bool
	}{
		{nil, false, false},
		{[]string{"--json"}, true, false},
		{[]string{"--yaml"}, false, true},
		{[]string{"--json", "extra"}, false, true},
	} {
		got, err := parseFamilyListArgs(tt.args)
		if tt.err {
			require.ErrorContains(t, err, "family list [--json]", "%v", tt.args)
			continue
		}
		require.NoError(t, err, "%v", tt.args)
		require.Equal(t, tt.json, got, "%v", tt.args)
	}
}

// add and remove refuse a fenced family: its membership is a fence decision.
func TestFamilyAddRemove_RefuseAFencedFamily(t *testing.T) {
	ctx, db := familyTestDB(t)
	familyFence(t, ctx, db, "example-co", core.IsolationConfidential, "app")
	for _, run := range []func() error{
		func() error { return familyAdd(ctx, db, []string{"example-co", "future-repo"}) },
		func() error { return familyRemove(ctx, db, []string{"example-co"}) },
		func() error { return familyRemove(ctx, db, []string{"example-co", "app"}) },
	} {
		err := run()
		require.ErrorContains(t, err, `"example-co" is a fenced family`)
		require.ErrorContains(t, err, "seamlessd family preview")
	}
	// A fenced member joins no open family either.
	err := familyAdd(ctx, db, []string{"acme", "app"})
	require.ErrorContains(t, err, "app is confidential")
	f, ok, err := store.FencedFamilyByName(ctx, db, "example-co")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, f.Members, 1)
}

// preview prints what a change would do, and changes nothing.
func TestFamilyPreview_PrintsEffectsAndChangesNothing(t *testing.T) {
	ctx, db := familyTestDB(t)
	familyFence(t, ctx, db, "example-co", core.IsolationConfidential, "app")
	before, err := store.FencedFamilies(ctx, db)
	require.NoError(t, err)

	change, asJSON, err := parseFamilyChange([]string{"attach", "example-co", "secret", "plain"})
	require.NoError(t, err)
	require.False(t, asJSON)
	var out strings.Builder
	require.NoError(t, familyPreview(ctx, db, &out, change, false, time.Now()))
	for _, want := range []string{
		"change: attach secret to example-co as plain",
		"proof: a release, the owner's alone",
		"hash: sha256:",
		"secret: confidential (standalone) -> plain member of example-co (presents confidential)",
		"secret -> app: read opens, write opens",
		"nothing changed: this is a preview",
	} {
		require.Contains(t, out.String(), want)
	}
	after, err := store.FencedFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, before, after)

	change, asJSON, err = parseFamilyChange([]string{"--json", "level", "example-co", "sealed"})
	require.NoError(t, err)
	require.True(t, asJSON)
	out.Reset()
	require.NoError(t, familyPreview(ctx, db, &out, change, true, time.Now()))
	var p store.FamilyChangePreview
	require.NoError(t, json.Unmarshal([]byte(out.String()), &p))
	require.False(t, p.Effects.Release)
	require.Equal(t, store.FamilyChangeLevel, p.Effects.Change.Kind)

	// A refusal names the reason.
	change, _, err = parseFamilyChange([]string{"attach", "example-co", "app", "plain"})
	require.NoError(t, err)
	require.ErrorIs(t, familyPreview(ctx, db, &out, change, false, time.Now()), store.ErrFamilyMember)
}

func TestParseFamilyChange_RefusesWhatItCannotRead(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"attach"},
		{"merge", "example-co"},
		{"attach", "example-co", "app"},
		{"attach", "example-co", "app", "open"},
		{"level", "example-co", "open"},
		{"fence", "example-co"},
		{"unfence", "example-co", "extra"},
	} {
		_, _, err := parseFamilyChange(args)
		require.Error(t, err, "%v", args)
	}
	c, _, err := parseFamilyChange([]string{"flow-add", "example-co", "example-tracker", "task,note"})
	require.NoError(t, err)
	require.Equal(t, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: "example-co", Project: "example-tracker",
		Kinds: []string{"task", "note"}}, c)
	c, _, err = parseFamilyChange([]string{"fence", "example-co", "sealed", "app", "web"})
	require.NoError(t, err)
	require.Equal(t, store.FamilyChange{Kind: store.FamilyChangeFence, Family: "example-co", Level: core.IsolationSealed,
		Members: []string{"app", "web"}}, c)
}
