package console

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/lifecycle"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/store"
)

// The decision contract (plan:console-next H5; follow.go): a decision that
// can be taken back takes no confirm and its answer names its undo, which
// the toast offers; one that cannot asks in the page first; the focus moves
// with the work; and a decision key acts only on the row in focus.

// dcFollow posts body to path the way the in-place client does: it asks to
// follow the redirect itself.
func dcFollow(mux *http.ServeMux, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set(followHeader, "1")
	return do(mux, req)
}

// dcNotice is where a followed answer lands and the notice it carries.
func dcNotice(t *testing.T, rr *httptest.ResponseRecorder) (path, notice string) {
	t.Helper()
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	u, err := url.Parse(rr.Header().Get(locationHeader))
	require.NoError(t, err)
	require.Empty(t, u.Query().Get("error"))
	return u.Path, u.Query().Get("notice")
}

// dcArchive files an archive proposal for a memory written now.
func dcArchive(t *testing.T, f gtFixture, name string) (core.Memory, store.Proposal) {
	t.Helper()
	m := gtMemory(t, f, "example-ops", name, "body of "+name, "", time.Now().UTC().Add(-time.Hour))
	p, err := store.CreateProposal(f.ctx, f.db, store.ProposalArchive, map[string]any{
		"key": "archive:" + m.ID, "id": m.ID, "name": m.Name, "project": m.Project, "kind": string(m.Kind),
	})
	require.NoError(t, err)
	return m, p
}

// An undo is named only on an answer the in-place client follows: a browser
// without script and the CLI get no header they could not use.
func TestDcUndo_OfferedOnlyToARequestThatFollows(t *testing.T) {
	plain := httptest.NewRequest(http.MethodPost, "/console/gardener/P1/apply", nil)
	rr := httptest.NewRecorder()
	offerUndo(rr, plain, "/console/gardener/P1/undo", nil)
	require.Empty(t, rr.Header().Get(undoHeader))

	followedReq := httptest.NewRequest(http.MethodPost, "/console/tasks/T1/status", nil)
	followedReq.Header.Set(followHeader, "1")
	rr = httptest.NewRecorder()
	offerUndo(rr, followedReq, "/console/tasks/T1/status", url.Values{"to": {"open"}, "next": {"/console/tasks#tl-T1"}})
	require.Equal(t, "/console/tasks/T1/status?next=%2Fconsole%2Ftasks%23tl-T1&to=open", rr.Header().Get(undoHeader),
		"the route's path, its form fields as the query")
}

// Each of the Gardener's single decisions answers with a notice that names
// the proposal and, on the answer the in-place client follows, its Undo: a
// POST route Register mounts. Posting it takes the decision back, apply's
// effect included, and the Undo's own answer offers none.
func TestDcGardener_ADecisionNamesItsProposalAndItsUndo(t *testing.T) {
	for _, tc := range []struct {
		route, did, note, status string
	}{
		{"apply", "Applied", "", store.ProposalApplied},
		{"dismiss", "Dismissed", "", store.ProposalDismissed},
		{"hide", "Hidden for good", " Lift it from Hidden forever.", store.ProposalHidden},
	} {
		t.Run(tc.route, func(t *testing.T) {
			f := gtConsole(t)
			m, p := dcArchive(t, f, "cron-drift")
			_, next := dcArchive(t, f, "old-runbook")

			rr := dcFollow(f.mux, "/console/gardener/"+p.ID+"/"+tc.route, "next="+next.ID)
			path, notice := dcNotice(t, rr)
			require.Equal(t, "/console/gardener/"+next.ID, path, "the queue moves to the next proposal")
			require.Equal(t, tc.did+": Archive memory, cron-drift · example-ops."+tc.note, notice)
			got, _, err := store.ProposalByID(f.ctx, f.db, p.ID)
			require.NoError(t, err)
			require.Equal(t, tc.status, got.Status)
			mem, _, err := store.MemoryByID(f.ctx, f.db, m.ID)
			require.NoError(t, err)
			require.Equal(t, tc.route != "apply", mem.Active(), "only an apply archives the memory")

			undo := rr.Header().Get(undoHeader)
			require.Equal(t, "/console/gardener/"+p.ID+"/undo", undo)
			_, pattern := f.mux.Handler(httptest.NewRequest(http.MethodPost, undo, nil))
			require.Equal(t, "POST /console/gardener/{id}/undo", pattern, "the undo is a registered POST")

			back := dcFollow(f.mux, undo, "")
			path, notice = dcNotice(t, back)
			require.Equal(t, "/console/gardener/"+p.ID, path, "the owner lands on what they took back")
			require.Equal(t, "Restored to the queue: Archive memory, cron-drift · example-ops.", notice)
			require.Empty(t, back.Header().Get(undoHeader), "an Undo's answer offers no Undo")
			got, _, err = store.ProposalByID(f.ctx, f.db, p.ID)
			require.NoError(t, err)
			require.Equal(t, store.ProposalPending, got.Status)
			mem, _, err = store.MemoryByID(f.ctx, f.db, m.ID)
			require.NoError(t, err)
			require.True(t, mem.Active(), "the apply's effect is taken back with it")
		})
	}
}

// Without script there is no toast to carry an Undo: the redirect is a plain
// 303, no undo is named, and the notice says where the undo is.
func TestDcGardener_WithoutScriptTheNoticeSaysWhereTheUndoIs(t *testing.T) {
	f := gtConsole(t)
	_, p := dcArchive(t, f, "cron-drift")
	rr := post(f.mux, "/console/gardener/"+p.ID+"/dismiss")
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Empty(t, rr.Header().Get(undoHeader))
	_, param, msg := gtLocation(t, rr)
	require.Equal(t, "notice", param)
	require.Equal(t, "Dismissed: Archive memory, cron-drift · example-ops. Undo it from Recently decided.", msg)
}

// Whether a decision can be taken back is the gardener's to say, for every
// kind of proposal and every way it is resolved: the console offers Undo
// exactly where gardener.CanUndoResolution does. An applied consolidation or
// split is final (its Apply asks in the page first), and so offers none.
func TestDcGardener_TheOfferFollowsTheGardenersRuleForEveryKind(t *testing.T) {
	f := gtConsole(t)
	now := time.Now().UTC()
	final := 0
	for _, kind := range store.ProposalKinds {
		for _, status := range []string{store.ProposalApplied, store.ProposalDismissed, store.ProposalHidden} {
			p, err := store.CreateProposal(f.ctx, f.db, kind, map[string]any{"key": kind + ":" + status})
			require.NoError(t, err)
			require.NoError(t, store.ResolveProposal(f.ctx, f.db, p.ID, status, gardener.ByOwner, now))

			req := httptest.NewRequest(http.MethodPost, "/console/gardener/"+p.ID+"/apply", nil)
			req.Header.Set(followHeader, "1")
			rr := httptest.NewRecorder()
			f.svc.gardenerDecided(rr, req, p.ID, "", "Applied", "")
			want := ""
			if gardener.CanUndoResolution(status, kind) {
				want = "/console/gardener/" + p.ID + "/undo"
			} else {
				final++
			}
			require.Equal(t, want, rr.Header().Get(undoHeader), "%s, %s", kind, status)
		}
	}
	require.Equal(t, 2, final, "an applied consolidate and an applied split, and nothing else, cannot be undone")

	// A proposal still pending was not decided: nothing to take back.
	p, err := store.CreateProposal(f.ctx, f.db, store.ProposalArchive, map[string]any{"key": "archive:pending"})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/console/gardener/"+p.ID+"/apply", nil)
	req.Header.Set(followHeader, "1")
	rr := httptest.NewRecorder()
	f.svc.gardenerDecided(rr, req, p.ID, "", "Applied", "")
	require.Empty(t, rr.Header().Get(undoHeader))
}

// An apply whose memory went inactive meanwhile is settled as a dismissal:
// the notice says so and names the proposal, and its Undo reopens it.
func TestDcGardener_ASettledApplyReopensLikeADismissal(t *testing.T) {
	f := gtConsole(t)
	m, p := dcArchive(t, f, "cron-drift")
	_, err := lifecycle.Archive(f.ctx, f.mgr, m, "archived by hand", time.Now().UTC())
	require.NoError(t, err)

	rr := dcFollow(f.mux, "/console/gardener/"+p.ID+"/apply", "")
	_, notice := dcNotice(t, rr)
	require.True(t, strings.HasPrefix(notice, "Settled: Archive memory, cron-drift · example-ops. Memory "), notice)
	require.Contains(t, notice, "is already inactive")
	undo := rr.Header().Get(undoHeader)
	require.Equal(t, "/console/gardener/"+p.ID+"/undo", undo)
	dcNotice(t, dcFollow(f.mux, undo, ""))
	got, _, err := store.ProposalByID(f.ctx, f.db, p.ID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalPending, got.Status)
}

// Release claim cannot be taken back (store.ForceReleaseTask reopens the
// task and tells the session that held the claim), so it asks in the page
// first wherever it is drawn: on Home as on a Tasks row and a task's page, in
// the same words.
func TestDcRelease_AsksFirstOnHomeAsOnTheRow(t *testing.T) {
	const sentence = "Release the claim on this task? It reopens for any agent to claim."
	c := ndNew(t, "advanced", ndAllOn)
	f := ndFixture(t, c)
	for id, task := range map[string]string{needs.ItemID(needs.Lapsed, f.lapsedID): f.lapsedID, needs.ItemID(needs.Unclaimed, f.claimlessID): f.claimlessID} {
		form := hmFormTo(t, sbPage(t, c.mux, homeItemHref(id)), "/console/tasks/"+task+"/release")
		require.Contains(t, form.Body, `data-confirm="`+sentence+`" data-confirm-label="Release it"`, id)
	}

	row, err := fs.ReadFile(templateFS, "templates/task_shared.html")
	require.NoError(t, err)
	require.Contains(t, string(row), `data-task-act="release" data-confirm="`+sentence+`" data-confirm-label="Release it"`)
}

// The armed button's word is readable on a Tasks row: the row's danger ink
// (the color the armed button is filled with) does not apply to an armed
// button, so the armed rule's ink shows.
func TestDcArmedConfirm_TheRowsDangerInkLeavesTheArmedButtonAlone(t *testing.T) {
	css := string(consoleCSS)
	require.Contains(t, css, ".kit-row.is-list > .kit-end .ract.danger:not([data-armed]) { color: var(--danger); }")
	require.NotContains(t, css, ".kit-end .ract.danger {")
	require.Contains(t, css, ".ract[data-armed], .ract.danger[data-armed]:hover { color: var(--danger-ink); background: var(--danger);")
}

// A decision key acts only on the row in focus: the Gardener's a and x
// press the reader's button only while the rail's selected row or the reader
// holds the focus, never with the focus on the body, the sidebar, a filter
// or another row; j and k bring the focus with them; and a key that lands
// just after a decision is dropped.
func TestDcKeys_ADecisionKeyActsOnlyOnTheRowInFocus(t *testing.T) {
	js := string(libraryJS)
	focus := lvBody(t, js, "function rowHasFocus() {")
	lvInOrder(t, focus,
		"var ae = document.activeElement;",
		"if (!ae || ae === document.body || !ae.closest) return false;",
		"if (el && el.contains(ae)) return true;",
		"var row = ae.closest('.lib-rail .rail-item');",
		"return !!row && row.classList.contains('selected');")
	// The keys are registered (keys.js): a held key never repeats one, and
	// a key the registry runs is taken (preventDefault) by its listener.
	keys := lvBody(t, js, "function decide(key, label) {")
	lvInOrder(t, keys,
		"when: function () { return gardenerPage() && !!readerKeyButton(key) && rowHasFocus(); },",
		"if (Date.now() < keysFrom || (main && main.getAttribute('aria-busy') === 'true')) return;",
		"btn.form.requestSubmit(btn)")
	require.NotContains(t, keys, "repeat:", "a decision key does not repeat")
	require.Contains(t, string(keysJS), "if (e.repeat && !k.repeat) { done(e); return; }")
	require.Equal(t, 1, strings.Count(js, "requestSubmit("), "nothing else in the script posts a decision")
	lvInOrder(t, js,
		"var here = gardenerPage() && !rowHasFocus() ? selectedItem() : null;",
		"if (here) { here.focus({ preventScroll: true }); revealInRail(here); return; }",
		"stepSelection(d, gardenerPage());")
	require.Contains(t, js, "if (focus) sel.focus({ preventScroll: true });", "a step's row takes the focus")
	require.Contains(t, js, "if (detail.ok && gardenerPage()) keysFrom = Date.now() + KEYS_REST_MS;")
	require.Contains(t, js, "<span data-decision-keys hidden> <kbd>a</kbd> apply <kbd>x</kbd> dismiss</span>",
		"the reader's strip names the decision keys only while they would act")
}

// The focus moves with the work: a decision that takes its button away
// leaves the focus on the row the reader now shows, on the decided row's own
// place, or on the row that took its place, never on the body. j and k count
// from the row whose action has the focus, and Esc leaves the page's filter.
func TestDcFocus_MovesWithTheWork(t *testing.T) {
	js := string(libraryJS)
	landed := lvBody(t, js, "document.addEventListener('seam:submitted', function (e) {")
	lvInOrder(t, landed,
		"if (detail.form && !d) return;",
		"if (!fellFocus()) return;",
		"if (!d || d.rail) target = firstFocus(selectedItem());",
		"if (shown(row) && (!list || row.parentNode === list)) {",
		"target = firstFocus(rows[Math.min(d.at, rows.length - 1)]);",
		"keptPlace = !!target;",
		"document.querySelector('.main');",
		"target.focus({ preventScroll: true });")
	posted := lvBody(t, js, "document.addEventListener('submit', function (e) {")
	require.Contains(t, posted, "form.hasAttribute('data-autosave')", "a form that saves at once keeps shell.js's rule")
	require.Contains(t, js, "if (keptPlace) { keptPlace = false; return; }", "the page stays with the row that took the place")

	// The row keys are rows.js's: j and k count from the row the focus is
	// in, its action included, and Enter on that action presses the action.
	rows := string(rowsJS)
	require.Contains(t, lvBody(t, rows, "function rowAt(el) {"), "var row = el && el.closest ? el.closest(ROW) : null;")
	require.Contains(t, lvBody(t, rows, "function step(d) {"), "var cur = here(), list = peers(cur), at = list.indexOf(cur);", "j and k count from the row an action sits in")
	require.Contains(t, rows, "run: function (e) { return e && e.key === 'Enter' && (!onRow() || here().id === 'home-card') ? false : read(false); }",
		"Enter on a row's action still presses the action, and on Home's open card it is Home's own")

	require.Contains(t, js, "key: 'Escape', typing: true,")
	require.Contains(t, js, "when: function () { var at = document.activeElement; return !!(at && at.matches && at.matches(FILTER)); },")
	leave := lvBody(t, js, "function leaveFilter(e) {")
	lvInOrder(t, leave,
		"var at = document.activeElement, main = document.querySelector('.main');",
		"if (shown(filterFrom)) filterFrom.focus({ preventScroll: true });",
		// What had the focus may take it no longer (the heading a swap
		// focused, drawn anew by the list's refresh): Esc still leaves.
		"if (document.activeElement !== at) return;",
		"if (main) main.focus({ preventScroll: true });")
	require.Contains(t, js, `var FILTER = '.main [data-page-filter], .main .lib-query input[name="q"]';`, "the filter / focuses (search.js)")
	require.Contains(t, string(searchJS), `.main [data-page-filter], .main .lib-query input[name="q"]`)

	require.Contains(t, lvBody(t, string(panelJS), "function load(href, again, unasked) {"),
		"if (held) { try { panel().focus({ preventScroll: true }); } catch (e) {} }", "a redraw of the panel keeps the focus in it")
}

// One toast carries every second chance: the Undo a decision's answer names
// (handed over by load() and drawn with the notice that follows), a save's
// Undo and Try again, and the id chip's Copy again, each for the toast's own
// time for an action; and it stands clear of a reader's decision bar.
func TestDcToast_OneToastCarriesTheUndo(t *testing.T) {
	js := string(navigationJS)
	require.Equal(t, 8000, lvConst(t, js, "ACTION_MS"), "Undo stays 8 seconds")
	require.Contains(t, js, "var UNDO_HEADER = 'X-Seam-Undo';")
	require.Equal(t, "X-Seam-Undo", undoHeader)
	require.Contains(t, js, "if (mutation) offerUndo(options.undoing ? '' : response.headers.get(UNDO_HEADER));")
	offer := lvBody(t, js, "function offerUndo(raw) {")
	lvInOrder(t, offer,
		"offered = null;",
		"if (undo.origin !== location.origin || undo.pathname.indexOf('/console/') !== 0) return;",
		"label: 'Undo',",
		"view: view(),",
		"away = offer.view.aborted;", // pressed on another screen, it moves nobody
		"load(undo.pathname, { method: 'POST', body: new URLSearchParams(undo.search), history: away ? 'none' : 'replace', source: away ? 'live' : 'mutation', undoing: true, away: away, outcome: outcome })",
		"new CustomEvent('seam:submitted', {")
	flash := lvBody(t, js, "function flash(message, tone, action, event) {")
	lvInOrder(t, flash,
		"if (!action && tone !== 'error') action = offered;",
		"if (!action && tone !== 'error' && earlier) action = { label: 'Undo the one before',", // two decisions, two ways back
		"offered = earlier = null;",
		"undoing && !toast.hidden && toast.querySelector('.toast-action')) action.before = undoing;",
		"earlier = action.before || null;",
		"liftToast(toast);",
		"holdToast(toast, button || (event && event.href) ? ACTION_MS : TOAST_MS);")
	lift := lvBody(t, js, "function liftToast(toast) {")
	require.Contains(t, js, "var TOAST_BARS = '.main button[data-reader-key]';")
	lvInOrder(t, lift, "document.querySelectorAll(TOAST_BARS)", "top = Math.min(top, bar.top);",
		"toast.style.bottom = Math.round(window.innerHeight - top + TOAST_GAP) + 'px';")
	require.Contains(t, js, "flash.ACTION_MS = ACTION_MS;")

	shell := string(shellJS)
	require.Contains(t, string(rowsJS), "return (flash && flash.ACTION_MS) || 8000;", "Copy again counts for as long as the toast offers it")
	require.NotContains(t, shell+string(rowsJS), "AGAIN_MS")
	for name, src := range map[string]string{"shell.js": shell, "rows.js": string(rowsJS), "keys.js": string(keysJS), "library.js": string(libraryJS), "panel.js": string(panelJS)} {
		require.NotContains(t, src, "getElementById('live-toast')", "%s draws no toast of its own: it calls SeamConsole.flash", name)
	}
}
