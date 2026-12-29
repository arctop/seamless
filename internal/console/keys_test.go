package console

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The keyboard model (plan:console-next I6): one registry, one scope stack,
// one listener, and the same row keys on every list. These tests hold what a
// string test can hold; the walk with real keys is
// scripts/console-review/keys-walk.mjs.

// keysScripts is every script the console serves, by file name.
// It reads static/*.js from the source tree, so a script a later step adds
// is held here before anything embeds it.
func keysScripts(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	names, err := os.ReadDir("static")
	require.NoError(t, err)
	for _, e := range names {
		if !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		b, err := os.ReadFile("static/" + e.Name())
		require.NoError(t, err)
		out[e.Name()] = string(b)
	}
	return out
}

// keysTemplates is every template's source, by file name.
func keysTemplates(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	names, err := templateFS.ReadDir("templates")
	require.NoError(t, err)
	for _, e := range names {
		b, err := templateFS.ReadFile("templates/" + e.Name())
		require.NoError(t, err)
		out[e.Name()] = string(b)
	}
	return out
}

// Every page-level key goes through keys.js's one listener. What is left is
// a widget's own: a listener on the widget's element, or a delegated one
// whose first statement returns for any other target. A new keydown listener
// fails here until it is a register() call or is named as a widget's.
func TestKeys_OneListenerReadsThePageKeys(t *testing.T) {
	// file -> the opening of each listener it may keep, with why.
	widgets := map[string][]string{
		"keys.js": {"document.addEventListener('keydown', function (e) {\n    if (e.defaultPrevented || e.isComposing || e.keyCode === 229) return;"},
		// The palette's input and its one other tab stop.
		"search.js": {"input.addEventListener('keydown', function (e) {", "allLink.addEventListener('keydown', function (e) {"},
		// The switcher's field: arrows, Enter, Backspace on an empty field.
		"scope.js": {"document.addEventListener('keydown', function (e) {\n    var input = e.target;\n    if (!input.matches || !input.matches('details[data-scope] .scope-field input') || e.isComposing) return;"},
		// A chart's readout, the calendar grid, a chart's roving focus.
		"charts.js": {
			"document.addEventListener('keydown', function (e) {\n    var area = areaOf(e.target);\n    if (!area) return;",
			"document.addEventListener('keydown', function (e) {\n    var t = e.target;\n    if (!t || !t.classList || !t.classList.contains('mom-cal-grid')) return;",
			"document.addEventListener('keydown', function (e) {\n    var root = rootOf(e.target);\n    if (!root) return;",
		},
		// The knowledge sky's search field.
		"sky.js": {"document.addEventListener('keydown', function (e) {\n    var t = e.target;\n    if (t && t.matches && t.matches('#sky [data-sky-q]')) {"},
		// The 3D scene's canvas.
		"orrery.js": {"canvas.addEventListener('keydown', function (e) {"},
		// A family form's filter field: Enter must not submit it half chosen.
		"page-families.js": {"form.addEventListener('keydown', function (e) {\n      if (e.key === 'Enter' && e.target.matches('[data-family-filter]')) e.preventDefault();"},
		// A plan's track: the arrows walk its cells, Enter opens the step.
		"page-track.js": {"life.on(document, 'keydown', function (e) {\n    var track = e.target && e.target.matches && e.target.matches(TRACK) ? e.target : null;\n    if (!track || e.metaKey || e.ctrlKey || e.altKey) return;"},
		// A project's tab bar: the tablist's arrows.
		"page-projectdetail.js": {"life.on(document, 'keydown', function (e) {\n    var tab = e.target.closest ? e.target.closest('#tabs [role=\"tab\"]') : null;\n    if (!tab || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;"},
		// Help's tablist: its arrows.
		"help.js": {"box.addEventListener('keydown', function (e) {\n    var tab = e.target.closest && e.target.closest('[data-help-tab]');\n    if (!tab || e.metaKey || e.ctrlKey || e.altKey) return;"},
		// The sign-in page is a document of its own, with none of the
		// console's scripts: Esc closes its hints.
		"page-login-kit.js": {"document.addEventListener('keydown', function (e) {\n    if (e.key !== 'Escape') return;"},
	}
	sources := keysScripts(t)
	for name, src := range keysTemplates(t) {
		sources[name] = src
	}
	total := 0
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		src := sources[name]
		n := strings.Count(src, "addEventListener('keydown'") + strings.Count(src, `addEventListener("keydown"`) + strings.Count(src, "onkeydown") + strings.Count(src, ", 'keydown'")
		total += n
		require.Len(t, widgets[name], n, "%s: a key listener that is neither keys.js's nor a named widget's; register the key (static/keys.js)", name)
		for _, head := range widgets[name] {
			require.Equal(t, 1, strings.Count(src, head), "%s keeps exactly this listener: %q", name, head)
		}
	}
	require.Equal(t, 14, total, "one registry listener and thirteen widget listeners (there were 24, 13 of them page-level)")
	for name, src := range sources {
		require.NotContains(t, src, "addEventListener('keyup'", name)
		require.NotContains(t, src, "addEventListener('keypress'", name)
	}
}

// One typing guard, in keys.js, and the registry's other refusals: an event
// already taken, an input method composing, a modifier the key does not
// name. The walk drives each with real keys.
func TestKeys_OneGuard(t *testing.T) {
	keys := string(keysJS)
	guard := lvBody(t, keys, "function typing(el) {")
	require.Contains(t, guard, "return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || !!el.isContentEditable;")
	listener := lvBody(t, keys, "document.addEventListener('keydown', function (e) {")
	lvInOrder(t, listener,
		"if (e.defaultPrevented || e.isComposing || e.keyCode === 229) return;",
		"if (/^(Shift|Control|Alt|Meta|CapsLock)$/.test(e.key)) return;",
		"var busy = typing(e.target) || typing(document.activeElement);",
		"if (k.keys.indexOf(c) < 0 || (busy && !k.typing) || (named && k.scope !== '*')) continue;",
		"if (!allows(k.scope, open) || (k.when && !k.when())) continue;",
		"if (e.repeat && !k.repeat) { done(e); return; }",
		"if (k.run(e) === false) continue;")
	// A modifier is part of the key's name, so a key that names none never
	// matches an event that holds one.
	combo := lvBody(t, keys, "function combo(e) {")
	require.Contains(t, combo, "return (mod ? 'Mod+' : '') + (e.altKey ? 'Alt+' : '') + (e.shiftKey && k.length > 1 ? 'Shift+' : '') + k;")

	for name, src := range keysScripts(t) {
		if name == "keys.js" {
			continue
		}
		// build.js asks it of a field for another reason: text left unsent
		// holds a reload back. It reads no key.
		if name != "build.js" {
			require.NotContains(t, src, "isContentEditable", "%s: the typing guard is keys.js's (SeamKeys.typing)", name)
		}
		require.NotContains(t, src, "function shellHoldsKey", "%s: what holds the keyboard is a scope (SeamKeys.scope)", name)
		require.NotContains(t, src, "function othersHoldKeys", name)
	}
	// Only the keys that are meant for a text field act in one.
	var typed []string
	for name, src := range keysScripts(t) {
		for range strings.Count(src, "typing: true") {
			typed = append(typed, name)
		}
	}
	slices.Sort(typed)
	require.Equal(t, []string{"inbox.js", "library.js", "rows.js", "search.js"}, typed, "Esc out of Home's answer, of the page's filter and of a row's or the panel's answer, and Cmd-K")
}

// keysCall finds the keys a script registers: register({ key: ... }) and the
// helpers that wrap it.
var (
	keysLiteralRe = regexp.MustCompile(`key: (\[[^\]]+\]|'(?:\\.|[^'])+')`)
	keysHelperRe  = regexp.MustCompile(`\b(?:decide|decision|rail|itemStep|day)\('([^']+)'`)
	keysQuotedRe  = regexp.MustCompile(`'((?:\\.|[^'])+)'`)
)

// keysRegistered is every key the scripts register, as the registry spells
// it ("Mod+k", "Shift+Enter", "\\").
func keysRegistered(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	for _, src := range keysScripts(t) {
		if !strings.Contains(src, "SeamKeys") {
			continue
		}
		for _, m := range keysLiteralRe.FindAllStringSubmatch(src, -1) {
			for _, q := range keysQuotedRe.FindAllStringSubmatch(m[1], -1) {
				seen[strings.ReplaceAll(q[1], `\\`, `\`)] = true
			}
		}
		for _, m := range keysHelperRe.FindAllStringSubmatch(src, -1) {
			seen[m[1]] = true
		}
	}
	delete(seen, "key") // a helper's own parameter: key: key
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// The ? sheet is drawn from the registry and from nothing else: the layout
// writes no row, fill walks the whole list, every key has a label, and the
// reference page names every key the scripts register.
func TestKeys_TheSheetIsTheRegistry(t *testing.T) {
	want := []string{".", "/", "2", "3", "4", "5", "?", "ArrowDown", "ArrowLeft", "ArrowRight", "ArrowUp", "End", "Enter", "Escape", "Home",
		"Mod+k", "Shift+Enter", "C", "[", `\`, "]", "a", "c", "g", "h", "j", "k", "l", "n", "o", "p", "r", "s", "t", "x", "z"}
	slices.Sort(want)
	require.Equal(t, want, keysRegistered(t), "the keys the scripts register; a new one is added here and to the reference page")

	sheet := lvBetween(t, lvTemplate(t, "help.html"), `<div class="help-tab" role="tabpanel" tabindex="0" id="help-keys"`, "{{end}}")
	require.NotContains(t, sheet, "<dt>", "Help's Keys tab writes no key row")
	require.Contains(t, sheet, `<div class="keys-body" id="keys-list">`)

	keys := string(keysJS)
	list := lvBody(t, keys, "function list() {")
	lvInOrder(t, list, "keys.forEach(function (k) {", "if (!offered(k)) return;", "(k.page && k.page() ? here : rest).push(k);")
	require.Contains(t, lvBody(t, keys, "function offered(k) {"),
		`return !k.screen || !!document.querySelector('nav.nav a[href="' + k.screen + '"]');`,
		"levels only remove: a key of a screen the sidebar does not offer is not listed")
	fill := lvBody(t, keys, "function fill(box) {")
	lvInOrder(t, fill, "var l = list(),", "add('On this page', l.here);", "l.rest.forEach(function (k) {", "groups.forEach(function (g) { add(g, by[g]); });")
	lvInOrder(t, lvBody(t, string(helpJS), "function show(html, tab, word) {"), "K.hold(back);", "K.fill($('keys-list'));", "fillGoto();")
	require.Contains(t, string(searchJS), "out = out.concat(window.SeamKeys.actions());", "the palette's Actions are the registry's")
	require.NotContains(t, string(searchJS), "toggleSidebar", "and no list of its own beside it")

	// Every registered key says what it does.
	calls, labels := 0, 0
	for _, src := range keysScripts(t) {
		for _, block := range strings.Split(src, "register({")[1:] {
			calls++
			end := strings.Index(block, "});")
			require.Greater(t, end, 0)
			// (keys.js's header writes the call's shape: "label," there.)
			if strings.Contains(block[:end], "label") {
				labels++
			}
		}
	}
	require.Equal(t, calls, labels, "a register() call without a label would be a key the sheet cannot name")
	require.Greater(t, calls, 20)

	// The reference page's table names each key.
	doc, err := os.ReadFile("../../docs-src/reference/console.md")
	require.NoError(t, err)
	page := string(doc)
	at := strings.Index(page, "\n### Keyboard\n")
	require.Greater(t, at, 0)
	section := page[at : at+strings.Index(page[at:], "\n### Screen readers")]
	named := map[string]string{"Mod+k": "`Cmd/Ctrl+K`", "Escape": "`Esc`", "ArrowDown": "`Down`", "ArrowUp": "`Up`",
		"ArrowLeft": "`Left`", "ArrowRight": "`Right`", "Shift+Enter": "`Shift+Enter`"}
	for _, k := range want {
		name := named[k]
		if name == "" {
			name = "`" + k + "`"
		}
		require.Contains(t, section, name, "the reference page's Keyboard section names %s", k)
	}
}

// The keys this step moved, as the owner will feel them.
func TestKeys_ChangedKeys(t *testing.T) {
	shell, rows := string(shellJS), string(rowsJS)
	require.Contains(t, shell, `K.register({ key: '\\', scope: 'shell', label: 'Collapse or expand the sidebar',`, `the sidebar folds on \`)
	require.NotContains(t, shell, "key: '['")
	require.Contains(t, rows, "K.register({ key: '[', group: 'Rows', label: 'Previous group',", "[ is the previous group")
	require.Contains(t, rows, "K.register({ key: ']', group: 'Rows', label: 'Next group',")
	require.Contains(t, lvTemplate(t, "layout.html"), `title="Collapse sidebar (\)" aria-keyshortcuts="\"`)
	read := lvBody(t, rows, "function read(full) {")
	lvInOrder(t, read, "if (panel) panel.leave(href);", "} else if (a) a.click();", "else if (!panel || !panel.open(href, target(row))) window.SeamConsole.go(href);")
	require.Contains(t, rows, "K.register({ key: 'Shift+Enter', group: 'Rows',", "Shift+Enter opens the page Enter used to open")
	// z presses the button the one toast shows, and draws none.
	require.Contains(t, rows, "function undo() { return document.querySelector('#live-toast:not([hidden]) button.toast-action'); }")
	require.Contains(t, rows, "run: function () { undo().click(); }")
	require.Contains(t, string(navigationJS), "button.setAttribute('aria-keyshortcuts', 'z');")
	// A chord that lands leaves the mark the rows read.
	require.Contains(t, shell, "sessionStorage.setItem('seamless-land', '1');")
	require.Contains(t, rows, "var LAND = 'seamless-land';")
}

// A decision key presses the focused row's own button, through its form: the
// Confirm of an approve, a drop or a release still asks first, and a key
// held or pressed twice decides once.
func TestKeys_ADecisionKeyPressesTheRowsOwnButton(t *testing.T) {
	rows := string(rowsJS)
	button := lvBody(t, rows, "function button(key) {")
	lvInOrder(t, button, "var row = here();", "if (!row) return null;",
		`row.querySelectorAll('button[data-row-key="' + key + '"]')`,
		"if (!b.disabled && b.form && rowAt(b) === row && shown(b)) return b;")
	require.Contains(t, rows, "function press(key) { return pressed(button(key)); }", "a row's key and the shown task's press a button one way")
	press := lvBody(t, rows, "function pressed(b) {")
	lvInOrder(t, press, "if (!b) return false;",
		"if (Date.now() < restUntil || (main && main.getAttribute('aria-busy') === 'true')) return;",
		"if (b.form.requestSubmit) b.form.requestSubmit(b);")
	require.Equal(t, 1, strings.Count(rows, "requestSubmit("), "one place posts a row's decision")
	require.NotContains(t, lvBody(t, rows, "function decision(key, label) {"), "repeat:", "a decision key does not repeat")

	// The buttons that carry a key, and the Confirm each one keeps.
	shared := lvTemplate(t, "task_shared.html")
	for act, key := range map[string]string{"handle": "a", "done": "a", "drop": "x", "release": "r"} {
		require.Contains(t, shared, `data-row-key="`+key+`" aria-keyshortcuts="`+key+`" type="submit" data-task-act="`+act+`"`, act)
	}
	require.Contains(t, shared, `data-row-key="x" aria-keyshortcuts="x" type="submit" data-task-act="drop" data-confirm="Drop this task?`)
	require.Contains(t, shared, `data-row-key="r" aria-keyshortcuts="r" type="submit" data-task-act="release" data-confirm="Release the claim on this task?`)
	plan := lvTemplate(t, "plan_shared.html")
	require.Contains(t, plan, `data-row-key="a" aria-keyshortcuts="a" type="submit" data-confirm="Approve this plan?`)
	require.Contains(t, plan, `data-row-key="r" aria-keyshortcuts="r" type="submit" data-confirm="Release the claim on this task?`)
	require.Contains(t, plan, `data-row-key="s" aria-keyshortcuts="s" type="submit" aria-pressed=`)
}

// A plan's card names a few of its steps while it is shut, and those lines
// are its rows then: Right on the card goes into them (rows.js), and Right
// from one of them opens the card on that step (page-plan-steps.js). rows.js
// finds no row to go into from a line and passes the key on. The card takes
// the focus while it opens, and the step takes it once it is drawn, which
// for a card whose steps are fetched is when they arrive; a focus that moved
// on in between is left where it is.
func TestKeys_RightFromANamedStepOpensTheCard(t *testing.T) {
	enter := lvBody(t, string(rowsJS), "function enter() {")
	lvInOrder(t, enter, "var child = inside(cur);", "if (!child) {", "if (!fold) return false;", "go(child);")

	steps := string(staticFiles["page-plan-steps.js"].body)
	require.Contains(t, steps, "key: 'ArrowRight', group: 'Rows', label: 'From a step a plan card names: open the card at that step', palette: false,")
	lvInOrder(t, lvBody(t, steps, "function namedStep() {"),
		"var line = el && el.closest ? el.closest('.wk-now-row') : null;",
		"return card && card.querySelector('details.plan-fold:not([open])') ? line : null;")
	lvInOrder(t, steps, "when: function () { return !!namedStep(); },",
		"follow = { card: card, id: line.id.slice(4) };",
		"card.focus({ preventScroll: true });",
		"card.querySelector('details.plan-fold').open = true;",
		"toStep();")
	lvInOrder(t, lvBody(t, steps, "function toStep() {"),
		"var f = follow, step = f && document.getElementById(f.id), at = document.activeElement;",
		"if (!step || !f.card.contains(step)) return;",
		"if ((at !== f.card && at !== document.body) || !to.getClientRects().length) return;",
		"to.focus({ preventScroll: true });")
	lvInOrder(t, lvBody(t, steps, "function loadSteps(fold) {"), "box.setAttribute('data-loaded', '1');", "toStep();")

	// The line is a row of its card, named by its task, and an opened card
	// draws those steps among its own alone.
	plan := lvTemplate(t, "plan_shared.html")
	for _, now := range []string{"hand", "loose", "next"} {
		require.Contains(t, plan, `<li class="wk-now-row" id="now-{{.ID}}" data-row tabindex="-1" data-work-row data-now="`+now+`">`, now)
	}
	require.Contains(t, plan, `<details class="step {{.State}}{{if .IsGate}} gate{{end}}{{if .Claimable}} ready{{end}}" data-row data-href="/console/tasks/{{.ID}}" id="{{.ID}}">`)
	require.Contains(t, string(staticFiles["screen-work.css"].body), `.wk-plan:has(> .plan-fold[open]) .wk-now > :not([data-now="next-more"]) { display: none; }`)
}

// Esc in an answer goes back to the row it was opened from. A plan step's
// answer stands under the step, inside the plan's card, which is a row too:
// the step is asked for first, or Esc would leave the plan's steps for its
// card, and the next j would leave the plan.
func TestKeys_EscInAStepsAnswerGoesBackToTheStep(t *testing.T) {
	from := lvBody(t, string(rowsJS), "function answerFrom() {")
	lvInOrder(t, from,
		"if (!at.matches('input[name=\"note\"]')) return null;",
		"var row = rowAt(at), step = at.closest('.step-item');",
		"if (step && step.querySelector('details.step')) return target(step.querySelector('details.step'));",
		"if (row) return row.id === 'home-card' ? null : target(row);")
	plan := lvTemplate(t, "plan_shared.html")
	lvInOrder(t, lvBetween(t, plan, `{{define "plan-step"}}`, `<div class="step-alert"`),
		`<div class="step-item">`, `<details class="step `, "</details>", `{{- template "work-gate" $w}}`)
}

// Each control with a key says so: aria-keyshortcuts beside every key
// attribute a template writes, and on the controls the shell's keys press.
func TestKeys_ControlsNameTheirKeys(t *testing.T) {
	keyAttr := regexp.MustCompile(`data-(?:row|reader)-key="([^"]+)"( aria-keyshortcuts="([^"]+)")?`)
	found := 0
	for name, src := range keysTemplates(t) {
		for _, m := range keyAttr.FindAllStringSubmatch(src, -1) {
			found++
			require.Equal(t, m[1], m[3], "%s: %s", name, m[0])
		}
	}
	require.GreaterOrEqual(t, found, 10)
	layout := lvTemplate(t, "layout.html")
	for _, want := range []string{
		`aria-keyshortcuts="\"`, `aria-keyshortcuts="Meta+K Control+K"`,
		`aria-keyshortcuts="k"`, `aria-keyshortcuts="j"`, `aria-keyshortcuts="Escape"`,
	} {
		require.Contains(t, layout, want)
	}
	diary := lvTemplate(t, "diary.html")
	for _, want := range []string{`data-diary-prev aria-keyshortcuts="ArrowLeft"`, `data-diary-next aria-keyshortcuts="ArrowRight"`, `data-diary-today aria-keyshortcuts="t"`} {
		require.Contains(t, diary, want)
	}
	require.Contains(t, lvBody(t, string(shellJS), "function nameChords() {"),
		"a.setAttribute('aria-keyshortcuts', 'g ' + a.getAttribute('data-key'));", "a section link names its chord")
	require.Contains(t, string(shellJS), "document.addEventListener('seam:content-updated', nameChords);", "and again after a patch draws the nav")
}

// keysRowRe reads an element that is marked a row, with its attributes.
var keysRowRe = regexp.MustCompile(`<(\w+)\b([^>]*\sdata-row(?:\s[^>]*)?)>`)

// Rows are marked in the server's HTML on every daily screen: a list is
// data-rows, a row is data-row with an id (a live refresh keeps the row, and
// its focus, by it), and a row that is neither a link's holder nor a fold
// takes the focus itself.
func TestKeys_RowsAreMarkedOnTheDailyScreens(t *testing.T) {
	f := rowsSeed(t)
	places := rowsPlaces()
	for _, place := range []string{"now", "tasks", "plans", "plan", "project"} {
		page := getHTMLBody(t, f.mux, places[place])
		at := strings.Index(page, `<main class="main"`)
		require.Greater(t, at, 0, place)
		main := page[at:]
		require.Contains(t, main, " data-rows", "%s: a list is marked", place)
		rows := keysRowRe.FindAllStringSubmatch(main, -1)
		require.NotEmpty(t, rows, "%s: no row is marked", place)
		seen := map[string]bool{}
		for _, m := range rows {
			id := regexp.MustCompile(`\sid="([^"]+)"`).FindStringSubmatch(m[2])
			require.NotNil(t, id, "%s: a row with no id: %s", place, m[0])
			require.False(t, seen[id[1]], "%s: two rows share the id %s", place, id[1])
			seen[id[1]] = true
			switch {
			case m[1] == "details": // a plan step: the focus sits on its summary
				require.Contains(t, m[2], ` data-href="/console/tasks/`+id[1]+`"`, "%s: a step's row names the task Enter reads", place)
			case strings.Contains(m[2], `class="kit-row is-list row-link"`): // a task row: on its title link
				require.Contains(t, main, `id="tl-a-`+strings.TrimPrefix(id[1], "tl-")+`"`, place)
			case strings.Contains(m[2], `class="kit-row is-list agent-row row-link`), strings.Contains(m[2], `class="agent-card row-link"`): // an agent's row or card: the same
				require.Contains(t, main, `<a class="kit-title" href="/console/sessions/`+strings.TrimPrefix(id[1], "ag-")+`" data-peek data-list-row`, place)
			default:
				require.Contains(t, m[2], ` tabindex="-1"`, "%s: the row takes the focus itself: %s", place, m[0])
			}
		}
		require.Less(t, strings.Index(main, " data-rows"), strings.Index(main, rows[0][0]), "%s: the rows are inside the list", place)
	}
	// The Diary's rows, in its template: its fixture is another seed.
	diary := lvTemplate(t, "diary.html")
	require.Contains(t, diary, `<div class="dy-cols" data-rows>`)
	require.Equal(t, 8, strings.Count(diary, ` data-row tabindex="-1" id="{{`), "a thread's card, its sessions, the Also rows, and each kind of item")
	require.NotRegexp(t, `<li(?: class="[^"]*")? id="\{\{`, diary, "a Diary row that is not marked")

	// The row model reads those marks and nothing a screen names.
	rows := string(rowsJS)
	require.Contains(t, rows, "var ROW = '[data-row], [data-ml-list] a.ml-row';")
	require.Contains(t, rows, "var ALL = '.main [data-rows] [data-row], .main [data-ml-list] a.ml-row';")
	// The focus is real focus: the ring is :focus-visible's, never a class.
	model := rows[strings.Index(rows, "\n/* Rows: one row model"):]
	require.NotContains(t, model, "classList", "the row model marks nothing: the focus is the mark")
	require.Contains(t, model, "t.focus({ preventScroll: true });")
	// A gate is never cleared by one stray key: with its answer empty the
	// decision key goes to the field and posts nothing, and a gate with no
	// field asks first.
	require.Contains(t, model, "var f = form.querySelector('input[type=\"text\"][name=\"note\"]');")
	require.Less(t, strings.Index(model, "if (field) { field.focus(); return; }"), strings.Index(model, "b.form.requestSubmit(b)"))
	require.Less(t, strings.Index(model, "if (ask) b.setAttribute('data-confirm',"), strings.Index(model, "b.form.requestSubmit(b)"))
	require.Contains(t, string(consoleCSS), "[data-row]:focus-visible, [data-row] > summary:focus-visible {")
	// A row drawn anew by a live refresh gets the focus back, by its id.
	lvInOrder(t, model, "last = row ? row.id : '';", "if (!last || !e.detail || e.detail.source !== 'live') return;",
		"var row = document.getElementById(last);", "if (row && row.matches(ROW)) target(row).focus({ preventScroll: true });")
	// After a decision the focus goes to the row that took the place.
	lib := string(libraryJS)
	require.Contains(t, lib, "var ROW = '[data-row], [data-work-row]';")
	require.Contains(t, lib, "if (el.hasAttribute('data-row')) el = window.SeamRows.target(el);")
}

// The two new scripts are served, versioned, and loaded ahead of every
// script that registers a key.
func TestKeys_ScriptsAreServedAndLoadFirst(t *testing.T) {
	mux := newTestMux(t)
	for name, body := range map[string][]byte{"keys.js": keysJS, "rows.js": rowsJS} {
		rr := do(mux, httptest.NewRequest(http.MethodGet, "/console/static/"+name, nil))
		require.Equal(t, http.StatusOK, rr.Code, name)
		require.Contains(t, rr.Header().Get("Content-Type"), "text/javascript")
		require.Equal(t, string(body), rr.Body.String())
		require.Contains(t, staticFiles, name)
	}
	layout := lvTemplate(t, "layout.html")
	order := []string{"build.js", "keys.js", "rows.js", "interactions.js", "search.js", "library.js", "scope.js", "charts.js", "navigation.js", "shell.js", "panel.js"}
	at := -1
	for _, name := range order {
		next := strings.Index(layout, `<script src="{{static "`+name+`"}}"></script>`)
		require.Greater(t, next, at, "%s loads in this order: %v", name, order)
		at = next
	}
	for name, src := range keysScripts(t) {
		if name == "keys.js" || !strings.Contains(src, "SeamKeys") {
			continue
		}
		require.Contains(t, []string{"rows.js", "search.js", "library.js", "scope.js", "navigation.js", "shell.js", "panel.js", "diary.js", "sky.js", "orrery.js", "page-layout.js", "page-library.js", "page-plan-steps.js", "help.js", "inbox.js"}, name,
			"a script that registers keys loads after keys.js: a page's own script does, shell.js loads Help's, and the layout's are listed above")
	}
	// The layout's own script (page-layout.js, read here in its place) comes last.
	require.Greater(t, strings.Index(layout, "window.SeamKeys.scope({ name: 'pane', rank: 10, kind: 'esc',"), at, "the detail pane is a scope too")
}
