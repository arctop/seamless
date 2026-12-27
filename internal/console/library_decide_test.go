package console

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// Selecting rows of the Library and deciding them together
// (plan:console-next S4).

var ldPickRe = regexp.MustCompile(`<input class="ml-pick" type="checkbox" name="item" form="lib-decide" value="(([^".]+)\.[^"]+)"`)

// ldPicks are the values a page's boxes carry, by id.
func ldPicks(body string) map[string]string {
	out := map[string]string{}
	for _, m := range ldPickRe.FindAllStringSubmatch(body, -1) {
		out[m[2]] = m[1]
	}
	return out
}

// ldPost posts a decision the way the in-place client does, and answers what
// it is told: the landing, and the Undo offered beside it (nil for none).
func ldPost(t *testing.T, mux *http.ServeMux, path string, form url.Values) (landing, undo *url.URL) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(followHeader, "1")
	rr := do(mux, req)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	landing, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	if raw := rr.Header().Get(undoHeader); raw != "" {
		undo, err = url.Parse(raw)
		require.NoError(t, err)
	}
	return landing, undo
}

// ldDecide decides ids as the list at path shows them.
func ldDecide(t *testing.T, mux *http.ServeMux, path, do string, extra url.Values, ids ...string) (landing, undo *url.URL) {
	t.Helper()
	picks := ldPicks(getHTMLBody(t, mux, path))
	form := url.Values{"do": {do}, "next": {path}}
	for k, v := range extra {
		form[k] = v
	}
	for _, id := range ids {
		require.Contains(t, picks, id, "the row offers its box")
		form.Add("item", picks[id])
	}
	return ldPost(t, mux, libraryDecidePath, form)
}

// ldUndo presses the Undo an answer offered.
func ldUndo(t *testing.T, mux *http.ServeMux, undo *url.URL) *url.URL {
	t.Helper()
	require.NotNil(t, undo, "the decision offers its Undo")
	require.Equal(t, libraryUndoPath, undo.Path)
	landing, again := ldPost(t, mux, undo.Path, undo.Query())
	require.Nil(t, again, "an Undo offers none of its own")
	return landing
}

func ldMemory(t *testing.T, db *sql.DB, id string) core.Memory {
	t.Helper()
	m, ok, err := store.MemoryByID(context.Background(), db, id)
	require.NoError(t, err)
	require.True(t, ok)
	return m
}

// ldFiles is every file of the corpus with its bytes: what a refusal and a
// failed write leave as it was.
func ldFiles(t *testing.T, mgr *files.Manager) map[string]string {
	t.Helper()
	paths, err := mgr.Store().CorpusPaths()
	require.NoError(t, err)
	out := map[string]string{}
	for _, p := range paths {
		out[p] = lrFile(t, mgr, p)
	}
	return out
}

// Archiving thirty selected memories is one decision: one POST, one notice,
// one Undo, and the Undo brings all thirty back.
func TestLibDecide_ArchivesThirtyAsOneDecision(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	at := time.Now().UTC().Add(-time.Hour)
	var ids []string
	for i := range 30 {
		ids = append(ids, libMemory(t, mgr, core.KindGotcha, "example-ops", fmt.Sprintf("trap-%02d", i), at).ID)
	}
	kept := libMemory(t, mgr, core.KindGotcha, "example-ops", "stays", at)
	const list = "/console/library?project=example-ops&type=memories"

	landing, undo := ldDecide(t, mux, list, "archive", nil, ids...)
	require.Equal(t, libraryPath, landing.Path)
	require.Equal(t, url.Values{"project": {"example-ops"}, "type": {"memories"}, "notice": {"Archived 30 memories."}}, landing.Query(),
		"back on the list, its filters kept")
	require.Equal(t, []string{kept.ID}, mlRows(getHTMLBody(t, mux, list)))
	for _, id := range ids {
		require.False(t, ldMemory(t, db, id).Active())
		evs := lrEvents(t, db, id)
		require.Len(t, evs, 1)
		require.Equal(t, "memory.archived", evs[0]["_kind"])
		require.Equal(t, "console", evs[0]["by"])
	}

	landing = ldUndo(t, mux, undo)
	require.Equal(t, libraryPath, landing.Path)
	require.Equal(t, url.Values{"project": {"example-ops"}, "type": {"memories"}, "notice": {"Restored 30 memories."}}, landing.Query(),
		"the Undo lands on the same list")
	require.Len(t, mlRows(getHTMLBody(t, mux, list)), 31)
	for i, id := range ids {
		m := ldMemory(t, db, id)
		require.True(t, m.Active())
		require.NotContains(t, lrFile(t, mgr, m.FilePath), "Archived", "trap-%02d: the text is what it was", i)
	}
	// The same Undo again finds rows that changed since, and touches none.
	before := ldFiles(t, mgr)
	again, _ := ldPost(t, mux, undo.Path, undo.Query())
	require.Contains(t, again.Query().Get("error"), "Nothing changed: ")
	require.Equal(t, before, ldFiles(t, mgr))
}

// A decision is over the rows the owner saw: when one of them changed since
// the page was drawn, none is touched, and the message names the one.
func TestLibDecide_AChangedRowRefusesTheWhole(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	at := time.Now().UTC().Add(-time.Hour)
	a := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", at)
	b := libMemory(t, mgr, core.KindGotcha, "example-ops", "beta", at)
	n := libNote(t, mgr, "example-ops", "notes-one", "Notes one", at, nil)
	picks := ldPicks(getHTMLBody(t, mux, libraryPath))
	require.Len(t, picks, 3)

	b.Body += "\nan agent's line, written after the page was drawn\n"
	_, err := mgr.WriteMemory(context.Background(), b)
	require.NoError(t, err)
	before := ldFiles(t, mgr)
	for _, form := range []url.Values{
		{"do": {"archive"}, "item": {picks[a.ID], picks[b.ID]}},
		{"do": {"star"}, "item": {picks[a.ID], picks[n.ID], picks[b.ID]}},
		{"do": {"merge"}, "keep": {a.ID}, "item": {picks[a.ID], picks[b.ID]}},
	} {
		landing, undo := ldPost(t, mux, libraryDecidePath, form)
		require.Nil(t, undo)
		require.Equal(t, "Nothing changed: beta changed since this list was drawn. The list is as it is now: select again.",
			landing.Query().Get("error"), "%v", form)
		require.Equal(t, before, ldFiles(t, mgr), "%v", form)
	}
	require.Empty(t, lrEvents(t, db, a.ID))

	// A row that is gone refuses the same way, and a JSON caller is told in
	// the status.
	require.NoError(t, mgr.Remove(context.Background(), n.FilePath))
	rr := lrPost(mux, libraryDecidePath, url.Values{"do": {"star"}, "item": {picks[a.ID], picks[n.ID]}}, true)
	require.Equal(t, http.StatusConflict, rr.Code)
	require.Contains(t, lrJSON(t, rr)["error"], "is gone")
	require.False(t, ldMemory(t, db, a.ID).Favorite)
}

// Star, change of kind and a move are undone to what each row was: only the
// rows the decision changed are in its Undo, and a star changes no date.
func TestLibDecide_StarKindAndMoveAndTheirUndo(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	ctx := context.Background()
	for _, slug := range []string{"example-ops", "example-web"} {
		seedIsolationProject(t, db, slug)
	}
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	a := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", at)
	b := libMemory(t, mgr, core.KindConstraint, "", "beta", at)
	n := libNote(t, mgr, "example-ops", "notes-one", "Notes one", at, []string{"research"})

	_, undo := ldDecide(t, mux, libraryPath, "star", nil, a.ID)
	require.True(t, ldMemory(t, db, a.ID).Favorite)
	require.True(t, ldMemory(t, db, a.ID).Updated.Equal(at), "a star is no update")
	landing, second := ldDecide(t, mux, libraryPath, "star", nil, a.ID, n.ID)
	require.Equal(t, "Starred Notes one.", landing.Query().Get("notice"), "alpha was starred already")
	ldUndo(t, mux, second)
	require.True(t, ldMemory(t, db, a.ID).Favorite, "and its Undo leaves alpha as it was")
	ldUndo(t, mux, undo)
	require.False(t, ldMemory(t, db, a.ID).Favorite)

	landing, undo = ldDecide(t, mux, libraryPath, "kind", url.Values{"kind": {"decision"}}, a.ID, b.ID)
	require.Equal(t, "Changed 2 memories to decision.", landing.Query().Get("notice"))
	require.Equal(t, core.KindDecision, ldMemory(t, db, a.ID).Kind)
	require.Equal(t, core.KindDecision, ldMemory(t, db, b.ID).Kind)
	ldUndo(t, mux, undo)
	require.Equal(t, core.KindGotcha, ldMemory(t, db, a.ID).Kind)
	require.Equal(t, core.KindConstraint, ldMemory(t, db, b.ID).Kind)

	landing, undo = ldDecide(t, mux, libraryPath, "move", url.Values{"project": {"example-web"}}, a.ID, b.ID, n.ID)
	require.Equal(t, "Moved 2 memories and 1 note to example-web.", landing.Query().Get("notice"))
	moved := ldMemory(t, db, a.ID)
	require.Equal(t, "memory/example-web/alpha.md", moved.FilePath)
	require.NoFileExists(t, filepath.Join(mgr.Store().DataDir(), a.FilePath), "the old file is gone")
	note, _, err := store.NoteByID(ctx, db, n.ID)
	require.NoError(t, err)
	require.Equal(t, "example-web", note.Project)
	ldUndo(t, mux, undo)
	require.Equal(t, "example-ops", ldMemory(t, db, a.ID).Project)
	require.Empty(t, ldMemory(t, db, b.ID).Project, "each goes back to its own place")
	note, _, err = store.NoteByID(ctx, db, n.ID)
	require.NoError(t, err)
	require.Equal(t, "example-ops", note.Project)
	require.FileExists(t, filepath.Join(mgr.Store().DataDir(), n.FilePath))
}

// A merge is supersession, and says which one stays: the others are replaced
// by it, it keeps its words and gains their provenance stamps, and one Undo
// brings them back.
func TestLibDecide_MergeKeepsTheOneNamed(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	keep := libMemory(t, mgr, core.KindGotcha, "example-ops", "pager-cause", at)
	b := libMemory(t, mgr, core.KindGotcha, "example-ops", "pager-loop", at)
	c := libMemory(t, mgr, core.KindGotcha, "example-ops", "pager-again", at)
	c.MayContain = []core.Stamp{{Project: "example-finance", Via: core.StampViaGrant, Ref: mustID(t)}}
	_, err := mgr.WriteMemory(ctx, c)
	require.NoError(t, err)

	const list = "/console/library?type=memories"
	landing, undo := ldDecide(t, mux, list, "merge", url.Values{"keep": {keep.ID}}, keep.ID, b.ID, c.ID)
	require.Equal(t, "Merged 2 memories into pager-cause, which stays.", landing.Query().Get("notice"))
	for _, id := range []string{b.ID, c.ID} {
		m := ldMemory(t, db, id)
		require.False(t, m.Active())
		require.Equal(t, keep.ID, m.SupersededBy)
		require.Equal(t, keep.ID, lrEvents(t, db, id)[0]["superseded_by"])
	}
	full, err := mgr.Store().ReadMemory(keep.FilePath)
	require.NoError(t, err)
	require.Contains(t, full.Body, "body of pager-cause")
	require.Equal(t, c.MayContain, full.MayContain, "what the merged text may contain, the one that stands for it may")

	require.NotContains(t, undo.Query()["item"], keep.ID)
	require.Equal(t, "Took the merge back: 2 memories active again.", ldUndo(t, mux, undo).Query().Get("notice"))
	require.True(t, ldMemory(t, db, b.ID).Active())
	require.Empty(t, ldMemory(t, db, c.ID).SupersededBy)

	// One alone, or a survivor that is not among the selected, is no merge.
	for _, form := range []struct {
		keep string
		ids  []string
		want string
	}{
		{b.ID, []string{b.ID}, "select two or more"},
		{keep.ID, []string{b.ID, c.ID}, "is not one of the selected"},
	} {
		landing, undo := ldDecide(t, mux, list, "merge", url.Values{"keep": {form.keep}}, form.ids...)
		require.Nil(t, undo)
		require.Contains(t, landing.Query().Get("error"), form.want)
	}
}

// Nothing crosses an isolation fence: a move out of a confidential project,
// into a sealed one, or a merge over either is refused with the fence's
// reason and moves nothing, the rows that could have moved included. Into a
// confidential project is how knowledge gets there, and the Undo of that move
// returns it, while the same request with no such move on record is refused.
func TestLibDecide_TheFenceHolds(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	ctx := context.Background()
	for slug, state := range map[string]core.Isolation{"example-ops": core.IsolationOpen, "example-web": core.IsolationOpen,
		"example-legal": core.IsolationConfidential, "example-vault": core.IsolationSealed} {
		seedIsolationProject(t, db, slug)
		require.NoError(t, store.SetProjectIsolation(ctx, db, slug, state))
	}
	at := time.Now().UTC().Add(-time.Hour)
	open := libMemory(t, mgr, core.KindGotcha, "example-ops", "open-rule", at)
	legal := libMemory(t, mgr, core.KindGotcha, "example-legal", "legal-rule", at)
	const list = "/console/library?type=memories"
	before := ldFiles(t, mgr)
	for _, tc := range []struct{ do, key, value, want string }{
		{"move", "project", "example-web", "legal-rule cannot be moved to example-web: example-legal is confidential, so nothing leaves it."},
		{"move", "project", "global", "legal-rule cannot be moved to global: example-legal is confidential, so nothing leaves it."},
		{"merge", "keep", open.ID, "legal-rule cannot be merged across example-ops: example-legal is confidential, so nothing leaves it."},
	} {
		landing, undo := ldDecide(t, mux, list, tc.do, url.Values{tc.key: {tc.value}}, open.ID, legal.ID)
		require.Nil(t, undo)
		require.Equal(t, "Nothing changed: "+tc.want, landing.Query().Get("error"))
		require.Equal(t, before, ldFiles(t, mgr), tc.want)
	}
	landing, _ := ldDecide(t, mux, list, "move", url.Values{"project": {"example-vault"}}, open.ID)
	require.Equal(t, "Nothing changed: open-rule cannot be moved to example-vault: example-vault is sealed, so nothing enters it.",
		landing.Query().Get("error"))

	_, undo := ldDecide(t, mux, list, "move", url.Values{"project": {"example-legal"}}, open.ID)
	require.Equal(t, "example-legal", ldMemory(t, db, open.ID).Project)
	forged := undo.Query()
	forged.Set("item", ldPicks(getHTMLBody(t, mux, list))[legal.ID]+".example-ops")
	refused, _ := ldPost(t, mux, libraryUndoPath, forged)
	require.Contains(t, refused.Query().Get("error"), "nothing leaves it", "a move back that was never a move")
	require.Equal(t, "example-legal", ldMemory(t, db, legal.ID).Project)
	ldUndo(t, mux, undo)
	require.Equal(t, "example-ops", ldMemory(t, db, open.ID).Project)
}

// What one row cannot take, none does: a note among memories to archive, a
// name taken where a move goes, two rows of one name, a plan's note, a
// replaced memory among those to restore, an unknown project. Each says why.
func TestLibDecide_WhatOneRowCannotTakeNoneDoes(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	for _, slug := range []string{"example-ops", "example-web", "example-pay"} {
		seedIsolationProject(t, db, slug)
	}
	at := time.Now().UTC().Add(-time.Hour)
	a := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", at)
	taken := libMemory(t, mgr, core.KindGotcha, "example-web", "alpha", at)
	b := libMemory(t, mgr, core.KindGotcha, "example-ops", "beta", at)
	note := libNote(t, mgr, "example-ops", "notes-one", "Notes one", at, nil)
	step := libNote(t, mgr, "example-ops", "plan-dns", "Plan: DNS", at, []string{"plan:dns"})
	to := func(slug string) url.Values { return url.Values{"project": {slug}} }
	before := ldFiles(t, mgr)
	for _, tc := range []struct {
		do    string
		extra url.Values
		ids   []string
		want  string
	}{
		{"archive", nil, []string{b.ID, note.ID}, "Notes one is a note. Only memories are archived, change kind or are merged."},
		{"kind", url.Values{"kind": {"stage"}}, []string{b.ID, note.ID}, "Notes one is a note."},
		{"move", to("example-web"), []string{b.ID, a.ID}, "example-web already has a memory named alpha."},
		{"move", to("example-pay"), []string{a.ID, taken.ID}, "example-pay already has a memory named alpha."},
		{"move", to("example-web"), []string{b.ID, step.ID}, "Plan: DNS is part of plan:dns, whose notes and steps stay in one project."},
		{"move", to("example-nowhere"), []string{b.ID}, "there is no project example-nowhere."},
		{"move", to("example-ops"), []string{b.ID}, "beta is there already."},
	} {
		landing, undo := ldDecide(t, mux, libraryPath, tc.do, tc.extra, tc.ids...)
		require.Nil(t, undo, tc.want)
		require.Contains(t, landing.Query().Get("error"), "Nothing changed: "+tc.want)
		require.Equal(t, before, ldFiles(t, mgr), tc.want)
	}

	gone := lrSupersede(t, mgr, b, a)
	landing, _ := ldDecide(t, mux, "/console/library?status=inactive&type=memories", "restore", nil, gone.ID)
	require.Contains(t, landing.Query().Get("error"), "beta was replaced, not archived: its own page restores it.")

	// The form's own faults are a 400 that names the values it takes.
	pick := ldPicks(getHTMLBody(t, mux, libraryPath))[a.ID]
	for _, form := range []url.Values{
		{"do": {"delete"}, "item": {pick}}, {"do": {"unmerge"}, "item": {pick}, "keep": {taken.ID}},
		{"do": {"archive"}, "item": {a.ID}}, {"do": {"archive"}, "item": {pick + ".example-web"}},
		{"do": {"move"}, "item": {pick}}, {"do": {"kind"}, "kind": {"rule"}, "item": {pick}}, {"do": {"merge"}, "item": {pick}},
	} {
		require.Equal(t, http.StatusBadRequest, lrPost(mux, libraryDecidePath, form, false).Code, "%v", form)
	}
	many := url.Values{"do": {"archive"}}
	for i := range maxLibDecide + 1 {
		many.Add("item", fmt.Sprintf("%026d.0123456789abcdef", i))
	}
	rr := lrPost(mux, libraryDecidePath, many, true)
	require.Equal(t, http.StatusConflict, rr.Code)
	require.Contains(t, lrJSON(t, rr)["error"], "more than one decision takes")
}

// A write that fails partway puts back what was written before it: the
// corpus is as it was, and nothing is recorded or offered.
func TestLibDecide_AFailedWritePutsTheOthersBack(t *testing.T) {
	db, mgr, svc, mux := itFixture(t, "basic")
	for _, slug := range []string{"example-ops", "example-web"} {
		seedIsolationProject(t, db, slug)
	}
	at := time.Now().UTC().Add(-time.Hour)
	a := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", at)
	b := libMemory(t, mgr, core.KindGotcha, "example-ops", "beta", at)
	before := ldFiles(t, mgr)
	d := &libDecision{Do: libMove, Project: "example-web"}
	for id, pick := range ldPicks(getHTMLBody(t, mux, libraryPath)) {
		c, err := parseLibItem(pick, false)
		require.NoError(t, err)
		require.Equal(t, id, c.ID)
		if id == a.ID {
			d.Items = append([]*libChosen{c}, d.Items...)
		} else {
			d.Items = append(d.Items, c)
		}
	}
	for _, c := range d.Items {
		require.NoError(t, svc.findLibItem(context.Background(), c))
		require.NoError(t, svc.reread(c))
	}
	// beta's new place is a directory: its write cannot land, alpha's did.
	require.NoError(t, os.MkdirAll(filepath.Join(mgr.Store().DataDir(), "memory/example-web/beta.md/x"), 0o755))
	require.Error(t, svc.landLibrary(context.Background(), d))
	require.NoError(t, os.RemoveAll(filepath.Join(mgr.Store().DataDir(), "memory/example-web/beta.md")))
	require.Equal(t, before, ldFiles(t, mgr))
	require.Equal(t, "example-ops", ldMemory(t, db, a.ID).Project, "the index says so too")
	require.Equal(t, a.FilePath, ldMemory(t, db, a.ID).FilePath)
	require.Empty(t, lrEvents(t, db, a.ID))
	require.Empty(t, lrEvents(t, db, b.ID))
}

// The routes are the owner's: no key no decision, and a page of another
// origin cannot post one.
func TestLibDecide_RoutesAreTheOwners(t *testing.T) {
	_, mgr, _, mux := itFixture(t, "basic")
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "alpha", time.Now().UTC())
	pick := ldPicks(getHTMLBody(t, mux, libraryPath))[m.ID]
	for _, path := range []string{libraryDecidePath, libraryUndoPath} {
		form := url.Values{"do": {"archive"}, "item": {pick}}.Encode()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		require.NotEqual(t, http.StatusNoContent, do(mux, req).Code)
		req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "https://evil.example")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: consoleToken(testKey)})
		require.Equal(t, http.StatusForbidden, do(mux, req).Code)
	}
	require.Contains(t, mlRows(getHTMLBody(t, mux, libraryPath)), m.ID, "nothing was archived")
}

// A project the request may not read is absent to a decision as it is to the
// list: a row of it is gone even with its true hash, and nothing moves into it
// or is said about it.
func TestLibDecide_ALockedProjectIsAbsent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	dataDir := filepath.Join(dir, "data")
	mgr, err := files.NewManager(dataDir, db, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.Close() })
	view, err := store.OpenView(path, []string{"example-locked"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	console := func(read *sql.DB) *http.ServeMux {
		svc, err := New(Config{DB: read, WriteDB: db, Events: events.NewRecorder(db).ReadingFrom(read), Files: mgr,
			DataDir: dataDir, APIKey: testKey, Level: "advanced"})
		require.NoError(t, err)
		mux := http.NewServeMux()
		svc.Register(mux)
		return mux
	}
	locked, open := console(view), console(db)
	seedIsolationProject(t, db, "example-ops")
	seedIsolationProject(t, db, "example-locked")
	at := time.Now().UTC().Add(-time.Hour)
	shared := libMemory(t, mgr, core.KindGotcha, "example-ops", "shared-rule", at)
	hidden := libMemory(t, mgr, core.KindGotcha, "example-locked", "locked-trap", at)
	note := libNote(t, mgr, "example-locked", "locked-notes", "Locked notes", at, nil)

	all := ldPicks(getHTMLBody(t, open, libraryPath))
	require.Len(t, all, 3)
	seen := getHTMLBody(t, locked, libraryPath)
	require.Len(t, ldPicks(seen), 1)
	require.NotContains(t, seen, "example-locked", "not in the projects a move may name either")
	before := ldFiles(t, mgr)
	for _, form := range []url.Values{
		{"do": {"archive"}, "item": {all[hidden.ID]}},
		{"do": {"star"}, "item": {all[shared.ID], all[note.ID]}},
		{"do": {"merge"}, "keep": {shared.ID}, "item": {all[shared.ID], all[hidden.ID]}},
		{"do": {"move"}, "project": {"example-ops"}, "item": {all[hidden.ID]}},
		{"do": {"move"}, "project": {"example-locked"}, "item": {all[shared.ID]}},
	} {
		rr := lrPost(locked, libraryDecidePath, form, true)
		require.Equal(t, http.StatusConflict, rr.Code, "%v: %s", form, rr.Body.String())
		for _, name := range []string{"locked-trap", "Locked notes", "locked-notes"} {
			require.NotContains(t, rr.Body.String(), name, "%v", form)
		}
		require.Equal(t, before, ldFiles(t, mgr), "%v", form)
	}
	// An Undo's form names where an item goes back to. A locked project there
	// reads as one that does not exist, whatever it holds: a memory of its own
	// of the same name says nothing.
	clash := libMemory(t, mgr, core.KindGotcha, "example-ops", "locked-trap", at)
	before = ldFiles(t, mgr)
	for _, m := range []core.Memory{shared, clash} {
		form := url.Values{"do": {"moveback"}, "item": {libPick(m.ID, ldMemory(t, db, m.ID).ContentHash) + ".example-locked"}}
		rr := lrPost(locked, libraryUndoPath, form, true)
		require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
		require.Contains(t, rr.Body.String(), "there is no project example-locked.")
		require.Equal(t, before, ldFiles(t, mgr))
	}
	// Without the lock the same form lands: the refusal is the view's.
	rr := lrPost(open, libraryDecidePath, url.Values{"do": {"archive"}, "item": {all[hidden.ID]}}, true)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
}

// An Undo writes only what a decision could have left: it goes back to a
// project that exists, and it says what it puts back.
func TestLibDecide_AnUndoGoesBackToAProjectThatExists(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	seedIsolationProject(t, db, "example-ops")
	m := libMemory(t, mgr, core.KindGotcha, "example-ops", "a-rule", time.Now().UTC().Add(-time.Hour))
	pick := libPick(m.ID, ldMemory(t, db, m.ID).ContentHash)
	before := ldFiles(t, mgr)
	for _, was := range []string{"no-such-project", "Bad Slug", "_global", "../notes/x", "a/b", ".."} {
		rr := lrPost(mux, libraryUndoPath, url.Values{"do": {"moveback"}, "item": {pick + "." + was}}, true)
		require.Equal(t, http.StatusConflict, rr.Code, "%s: %s", was, rr.Body.String())
		require.Contains(t, rr.Body.String(), "there is no project "+was)
		require.Equal(t, before, ldFiles(t, mgr), was)
	}
	for _, do := range []string{"moveback", "kindback"} {
		for _, item := range []string{pick, pick + "."} {
			rr := lrPost(mux, libraryUndoPath, url.Values{"do": {do}, "item": {item}}, true)
			require.Equal(t, http.StatusBadRequest, rr.Code, "%s %s: %s", do, item, rr.Body.String())
		}
	}
	require.Equal(t, before, ldFiles(t, mgr))
}

// Restore is for what is archived: an active memory among the rows refuses it
// for all, as any other row a decision cannot take does.
func TestLibDecide_RestoreRefusesAnActiveMemory(t *testing.T) {
	db, mgr, _, mux := itFixture(t, "basic")
	seedIsolationProject(t, db, "example-ops")
	at := time.Now().UTC().Add(-time.Hour)
	a := libMemory(t, mgr, core.KindGotcha, "example-ops", "a-rule", at)
	b := libMemory(t, mgr, core.KindGotcha, "example-ops", "b-rule", at)
	pick := func(m core.Memory) string { return libPick(m.ID, ldMemory(t, db, m.ID).ContentHash) }
	rr := lrPost(mux, libraryDecidePath, url.Values{"do": {"archive"}, "item": {pick(a)}}, true)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	before := ldFiles(t, mgr)
	rr = lrPost(mux, libraryDecidePath, url.Values{"do": {"restore"}, "item": {pick(a), pick(b)}}, true)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())
	require.Contains(t, rr.Body.String(), "b-rule is not archived.")
	require.Equal(t, before, ldFiles(t, mgr))
}
