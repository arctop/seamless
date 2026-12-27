package console

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// What the owner is in the middle of outlives what the page does by itself:
// a key acts on what they see, a confirm on what they armed, text not sent
// stays, and a message says what happened. The gate runs no browser, so the
// scripts' structure is pinned here and the behavior was checked rendered.

// c with no row in focus copies the id of the task the panel shows, or whose
// page this is, and nothing on a plan, which lists many: there it copied the
// first step's.
func TestOwnerState_CopyKeyNamesTheTaskShown(t *testing.T) {
	lvInOrder(t, lvBody(t, string(rowsJS), "function focusedChip() {"),
		"if (row) return row.querySelector(row.hasAttribute('data-row') ? '.copy-btn[data-copy]' : CHIP);",
		"(open ? '#read-panel-body:not([aria-busy]) > [data-work-row] ' : '.item-page[data-item=\"task\"] ') + CHIP")
	require.Contains(t, lvTemplate(t, "peek_task.html"), `<article class="peek-entity" data-panel-project="{{.Project}}"{{with .PlanSlug}} data-panel-plan="{{.}}"{{end}} data-work-row>`,
		"a task's fragment is a row of its own")
	require.NotContains(t, lvTemplate(t, "peek_plan.html"), `<article class="peek-entity" data-work-row`)
}

// Without a clipboard API the copy goes through a field of its own: the focus
// goes back where it was, and a copy that failed is not called one.
func TestOwnerState_CopyWithoutTheClipboardAPI(t *testing.T) {
	src := lvTemplate(t, "layout.html")
	lvInOrder(t, lvBody(t, src, "function fallbackCopy(text) {"),
		"var at = document.activeElement;", "ta.select();", "ok = document.execCommand('copy');",
		"document.body.removeChild(ta);", "at.focus({ preventScroll: true });", "return ok;")
	lvInOrder(t, src, "if (fallbackCopy(text)) done();",
		"else if (window.SeamConsole) window.SeamConsole.flash('Could not copy. The clipboard is unchanged.', 'error');",
		"navigator.clipboard.writeText(text).then(done, fallback);", "else fallback();")
}

// The second press of a confirm posts what the first one armed: that form,
// with that address and those fields. A refresh that put another row's form
// under the button disarms it.
func TestOwnerState_AConfirmPostsWhatWasArmed(t *testing.T) {
	js := string(shellJS)
	require.Contains(t, lvBody(t, js, "function aimOf(btn) {"),
		"JSON.stringify([btn.form && btn.form.action, btn.getAttribute('formaction'), btn.value, btn.form ? formValues(btn.form) : 0])")
	require.Contains(t, lvBody(t, js, "function stillArmed() {"),
		"armedBtn.isConnected && armedBtn.hasAttribute('data-armed') && armedBtn.form === armedForm && aimOf(armedBtn) === armedAim")
	lvInOrder(t, lvBody(t, js, "function arm(btn) {"), "armedForm = btn.form;", "armedAim = aimOf(btn);")
	lvInOrder(t, js, "var same = armed && stillArmed();", "if (armed) disarm();", "if (same) return;",
		"e.preventDefault();", "e.stopPropagation();", "if (!armed) arm(btn);")
	require.Contains(t, js, "document.addEventListener('seam:content-updated', function () { if (armedBtn && !stillArmed()) disarm(); });")
	require.Contains(t, lvBody(t, js, "function disarm() {"), "if (armedBtn.hasAttribute('data-armed')) armedBtn.innerHTML = armedLabel;")
}

// The rows a confirm sits in are keyed, so a newer row above one is not
// morphed into it: a marked session, and what is open on Access requests.
func TestOwnerState_ConfirmRowsAreKeyed(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	h := newHeldConsole(t, config.Features{Screening: true}, "advanced")
	sess := core.Session{ID: "01SESSTAINT", Name: "cc/taint001", ProjectSlug: "app", Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, store.CreateSession(ctx, h.db, sess))
	_, err := h.scr.Taint(ctx, sess, "web_fetch", "test")
	require.NoError(t, err)
	require.Contains(t, getHTMLBody(t, h.mux, "/console/held"), `<li class="held-taint" id="taint-01SESSTAINT" data-taint="01SESSTAINT">`)

	f := newAccessFixture(t)
	_, code, err := store.BeginTerminalUnlock(ctx, f.db, "example-finance", strings.Repeat("ab", 32), time.Hour, time.Minute, now)
	require.NoError(t, err)
	unlock, err := store.ApproveTerminalUnlock(ctx, f.db, "example-finance", code, time.Hour, now)
	require.NoError(t, err)
	require.Contains(t, axHTML(t, f.mux, "/console/access"), `<li class="ax-open-row is-unlock" id="open-unlock-`+unlock.ID+`" data-open="unlock"`)

	held := lvTemplate(t, "held.html")
	require.Contains(t, held, `<article class="held-card" id="drift-{{.Path}}" data-drift="{{.Path}}"`)
	require.Contains(t, held, `<article class="held-card" id="flagged-{{.Path}}" data-flagged="{{.Path}}"`)
	require.Contains(t, lvTemplate(t, "access.html"), `<li class="ax-card" id="access-{{.ID}}" data-request="{{.ID}}">`)
}

// A live answer is about the view the page showed when it was asked for. One
// that lands after an in-place load is left, and asked for again.
func TestOwnerState_ALateLiveAnswerIsLeft(t *testing.T) {
	lvInOrder(t, lvBody(t, lvLiveScript(t), "function apply(manual) {"),
		"var view = location.pathname + location.search;",
		"fetch(location.href,",
		"if (location.pathname + location.search !== view) { again = true; return; }",
		"window.SeamConsole.patchPage(doc, 'live')")
}

// The panel's own redraw, when the owner comes back to the tab, is left out
// while a field in it is in use. Their own post draws the item as before.
func TestOwnerState_ThePanelKeepsTextNotSent(t *testing.T) {
	js := string(panelJS)
	lvInOrder(t, lvBody(t, js, "function load(href, again, unasked) {"), "if (unasked && inUse(b)) return answer;", "b.innerHTML = answer.text;")
	require.Contains(t, lvBody(t, js, "function inUse(b) {"),
		"return el === document.activeElement || el.value !== el.defaultValue || el.checked !== el.defaultChecked;")
	require.Contains(t, js, "return load(acted, true).then(function (answer) {", "an owner's act draws the item again")
	require.Contains(t, atBody(t, "function act(href) {"), "':is(.main, #read-panel) :is(textarea, input)'",
		"a notification's screen opens beside text not sent, in the panel too")
}

// A POST that was answered did its work, or was refused in the answer's own
// words, also when the page could not be drawn after it: the toast says that,
// offers the page again, and keeps the Undo for when it is drawn.
func TestOwnerState_APostThatLandedIsNotCalledUnchanged(t *testing.T) {
	js := string(navigationJS)
	lvInOrder(t, lvBody(t, js, "function load(rawURL, options) {"),
		"var posted = options.posted || null;",
		"posted = landing;",
		"if (posted) {",
		"var undo = offered, here = view();",
		"outcome.undrawn = true;",
		"outcome.error = posted.searchParams.get('error') || '';",
		"(outcome.error || posted.searchParams.get('notice') || 'Saved.') + ' This page could not be refreshed.'",
		"label: 'Reload'", "offered = undo;", "load(here.aborted ? location.href : posted.href, { history: options.history, source: 'mutation', posted: posted });",
		"return true;",
		"flash('Could not update this view. The current data is unchanged.', 'error');")
	require.Contains(t, string(shellJS), "if (!d.undrawn) say(save.words(save.to), 'ok',", "a switch that was saved stays as the owner set it")
}

// A page going out of sight because it is left asks for nothing: no lock
// right after it gave its own back, and no script.
func TestOwnerState_APageBeingLeftAsksForNothing(t *testing.T) {
	js := string(attentionJS)
	lvInOrder(t, atBody(t, "function sight() {"), "if (left) return;", "if (document.hidden) { stand(); return; }")
	require.Contains(t, js, "window.addEventListener('pagehide', function () { left = true; leave(); });")
	require.Contains(t, js, "window.addEventListener('pageshow', function (event) { left = false; if (event.persisted) sight(); });")
	nav := string(navigationJS)
	require.Contains(t, nav, "document.addEventListener('visibilitychange', function () { if (document.hidden && !left) attend(); });")
	require.Contains(t, nav, "window.addEventListener('pagehide', function () { left = true; if (line) line.close(); line = null; });")
	require.Contains(t, nav, "window.addEventListener('pageshow', function (event) { left = false; if (event.persisted) listen(); });")
}
