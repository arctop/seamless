package console

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

//go:embed templates
var templateFS embed.FS

//go:embed static/interactions.js
var interactionsJS []byte

//go:embed static/search.js
var searchJS []byte

//go:embed static/library.js
var libraryJS []byte

// scopeJS is the project switcher's script (templates/scope_shared.html).
//
//go:embed static/scope.js
var scopeJS []byte

// panelJS is read in place: the one panel every item link opens over the page.
//
//go:embed static/panel.js
var panelJS []byte

//go:embed static/charts.js
var chartsJS []byte

//go:embed static/navigation.js
var navigationJS []byte

//go:embed static/shell.js
var shellJS []byte

//go:embed static/sky.js
var skyJS []byte

//go:embed static/orrery.js
var orreryJS []byte

//go:embed static/privacy.js
var privacyJS []byte

//go:embed static/favicon.svg
var faviconSVG []byte

// browserKeyJS keeps this browser's unlock key (browserproof), in the page and
// in the service worker, which imports it; swJS is that worker, served at
// /console/sw.js so its scope is the whole console.
//
//go:embed static/browserkey.js
var browserKeyJS []byte

//go:embed static/sw.js
var swJS []byte

// passkeyJS holds the WebAuthn helpers the passkey ceremonies share, and
// backupsJS Settings > Backups' script.
//
//go:embed static/passkey.js
var passkeyJS []byte

//go:embed static/backups.js
var backupsJS []byte

// buildJS reloads a page once a new build is serving and nothing is in
// progress (static/build.js).
//
//go:embed static/build.js
var buildJS []byte

// diaryJS is the Diary's page script (diary.go).
//
//go:embed static/diary.js
var diaryJS []byte

// boardJS is the Board's page script (board.html): the chat held at its
// newest message and the marks for what is new since the owner last looked.
//
//go:embed static/board.js
var boardJS []byte

// attentionJS says what waits on the owner (attention.go).
//
//go:embed static/attention.js
var attentionJS []byte

// pageNames are the page templates; each is parsed together with the shared
// layout so it can supply the "content" (and optional "scripts") blocks. Pages
// are added here as their handlers land, phase by phase.
var pageNames = []string{
	"login", "sky", "now", "search", "interactions", "projects", "projectdetail", "sessions", "session",
	"library", "tasks", "plans", "labs", "gardener", "settings", "event", "error",
	"feature_off", "held", "approvers", "access", "access_one", "unlock", "lock", "system", "privacy", "diary",
	"mishaps",
	"devices", // Settings > Devices, on a server that pairs other computers
	// The Warrants screen: its queue, a warrant's page and a batch's
	// (warrants.go), one template.
	"warrants",
	"families", // the family page (families.go)
	// The Board (board.go) and a board conversation's page
	// (board_conversations.go).
	"board", "board_conversation",
	"inbox", // Home: the queue, decided in place (inbox.go)
	// The guide, and the ? dialog's fragment (help.go).
	"help",
}

// peekNames are the entity detail templates. Each templates/peek_<name>.html
// defines a "peek-body" block (the standalone ?peek=1 fragment) wrapping a
// "detail-body" block (the entity's one body source).
var peekNames = []string{"memory", "note", "task", "project", "session", "event", "plan", "trial"}

// entityPeekPages are the entities whose bespoke full page composes the shared
// "detail-body" block from templates/peek_<name>.html, so the peek fragment and
// the full page render one source (page chrome aside). session and project are
// absent on purpose: their fragments are deliberate compact summaries of much
// richer bespoke surfaces (the session workspace, the tabbed project workspace);
// memory, note, task and plan are absent because their full pages are their own
// item pages (itempage.go, itempage_plan.go, templates/item_shared.html; a plan's
// is drawn by the Plans screen), and a memory's and a note's fragment is that
// page's own item-sheet.
var entityPeekPages = map[string]bool{"event": true}

// pageData is the envelope every rendered page receives. Data holds the
// page-specific payload; Nav/Active/Title drive the shared chrome.
type pageData struct {
	Title  string
	Active string // nav key to highlight
	// Page is the template this page is drawn with, and SwapAsked whether
	// the request is a swap's (render sets both): the instant shell's
	// opt-in goes by them (swap.go).
	Page      string
	SwapAsked bool
	// Screen is the registry screen this page IS, for the level banner, when
	// that differs from the nav entry it highlights. Empty means Active.
	Screen   string
	Nav      navCounts
	Host     string // machine this console runs on, for the sidebar account row
	HostName string // the same machine's bare hostname, for sameHost comparisons
	// BylineHidden hides the "by Arctop" line under the sidebar's Seamless
	// name, and the brand link's "by Arctop" title: the owner's choice in
	// Settings > Experience (settings_byline.go), for every browser.
	BylineHidden bool
	Notice       string // positive flash banner (from ?notice=)
	FlashErr     string // error flash banner (from ?error=)
	// Features is the effective optional-feature state for this request; page
	// templates reach it as $.Features to hide a feature's copy.
	Features config.Features
	// Level is the console level in force for this request; page templates
	// gate level-dependent markup with {{if $.Level.AtLeast "standard"}}.
	Level level
	// LevelOverridden reports a stored level row in force (else file/env).
	LevelOverridden bool
	// Screens are the screens offered at this level and feature state, place
	// by place; NavPlaces lays the ones with a nav row out as the sidebar's
	// places, whose Waiting marks the nav while something waits on the owner.
	// A screen missing here keeps working by URL.
	Screens   []screen
	NavPlaces navPlaces
	// LevelBanner is set when this page's screen is above the current level:
	// it still renders in full, under a note offering the switch.
	LevelBanner *levelBanner
	// UpdateBanner is set on every page for a day after the daemon upgraded
	// (updates.go); nil otherwise, and whenever no update check runs here.
	UpdateBanner *updateBanner
	// UpdateAlert is set on every page while automatic updates are in
	// trouble -- paused, or the last update the daemon started did not apply
	// (updates_auto.go); nil otherwise, and whenever no update check runs here.
	UpdateAlert *updateAlert
	// BackupAlert is set on every page while automatic backups are in
	// trouble -- the last two failed, or none has finished for three
	// intervals (backups.go); nil otherwise, and whenever no backup service
	// runs here.
	BackupAlert *backupAlert
	// ReturnPath is this page's own URL (flash params stripped), for forms that
	// change presentation state and come back here -- the banner's switch.
	ReturnPath string
	// VisibleScopes are the search scopes this level offers, space-separated,
	// for the palette to narrow its server results to (the JSON itself is
	// level-blind).
	VisibleScopes string
	// Jumps are the palette's Jump to rows that have no sidebar link: the
	// screens without a nav row and the Settings sections this level offers.
	Jumps []jumpEntry
	// Settings is Settings' list of sections, on a page that is one of them
	// (settings_frame.go); nil on every other.
	Settings *settingsFrame
	// sections are the Settings sections this request is offered.
	sections []settingsSection
	// More is the quiet row at the sidebar's foot: how many screens and
	// Settings sections the levels above this one add; nil draws none.
	More *moreScreens
	// Since is the request's "since you caught up" view (since.go): the
	// owner's last-seen stamp and what moved since it, read only when a
	// template asks. A handler sets it to narrow what it reads to the page
	// (over), or because the page has a Caught up button (sinceShown).
	Since *sinceView
	// BrowserKey loads static/browserkey.js, which keeps this browser's
	// unlock key and its service worker: set while a project is locked, so a
	// console with nothing locked renders exactly as before.
	// BrowserProofMissing marks a page drawn for a request that carried an
	// unlock cookie but no proof (a hard reload skips the service worker): it
	// shows the base handle, and the script asks again through the worker.
	BrowserKey          bool
	BrowserProofMissing bool
	Data                any
}

// jumpEntry is one hidden palette row the layout renders inside the sidebar
// nav, so it re-renders (and search.js re-reads it) whenever the level changes
// what the sidebar offers.
type jumpEntry struct {
	Title string
	Hint  string
	Href  string
	Icon  string
	// Key is the g-chord of a section that was a screen; Name is what the
	// lists of keys call it, and Place the sidebar's place they put it in.
	Key, Name, Place string
}

// jumpEntries lists the palette rows with no sidebar link at this level: the
// visible screens without a nav row (Search), then the offered Settings
// sections as "Settings > <section>", with the g key of the ones that have it.
func jumpEntries(visible []screen, sections []settingsSection) []jumpEntry {
	system, _ := screenPlace("settings")
	var out []jumpEntry
	for _, sc := range visible {
		if !sc.NavRow {
			out = append(out, jumpEntry{Title: sc.Label, Hint: brief(sc.Purpose), Href: sc.Href, Icon: sc.Icon})
		}
	}
	// Trials is part of Labs: typed or pressed, its name and its key open it.
	if i := slices.IndexFunc(visible, func(sc screen) bool { return sc.ID == "labs" }); i >= 0 {
		trials, _ := screenByID("trials")
		library, _ := screenPlace("labs")
		out = append(out, jumpEntry{Title: visible[i].Label + " \u203a " + trials.Label, Hint: "Each experiment, under its lab", Href: visible[i].Href,
			Icon: trials.Icon, Key: trials.Key, Name: trials.Label, Place: library.Label})
	}
	for _, sec := range sections {
		e := jumpEntry{Title: "Settings \u203a " + sec.Label, Hint: sec.Blurb, Href: sec.Href(), Icon: sec.Icon}
		if sec.Key != "" {
			e.Key, e.Name, e.Place = sec.Key, sec.Label, system.Label
		}
		out = append(out, e)
	}
	return out
}

// levelBanner is the soft note a below-level screen carries: which screen, the
// level whose sidebar shows it, and the level in force. It is information, not
// an error -- the page beneath renders in full.
type levelBanner struct {
	// ID names what the banner is about (a screen id, or settings:<section>):
	// the per-browser "Got it" remembers it.
	ID      string
	Label   string
	Min     level
	Current level
	// Kind and Place word the note: a "screen" missing from "your sidebar",
	// or a "Settings section" missing from "your Settings menu".
	Kind  string
	Place string
}

// MinArticle is the indefinite article for the minimum level's label ("an
// Advanced screen", "a Standard screen").
func (b levelBanner) MinArticle() string {
	if strings.ContainsRune("AEIOU", rune(b.Min.Label()[0])) {
		return "an"
	}
	return "a"
}

// levelBannerFor returns the banner for the screen id at the current level, or
// nil when the level already shows it (or the id names no screen).
func levelBannerFor(id string, current level) *levelBanner {
	sc, ok := screenByID(id)
	if !ok || current >= sc.Min {
		return nil
	}
	return &levelBanner{
		ID: sc.ID, Label: sc.Label, Min: sc.Min, Current: current,
		Kind: "screen", Place: "your sidebar",
	}
}

// withChrome fills the per-request chrome every layout-wrapped page shares: the
// effective features, the level and the screens it offers, the sidebar's
// places and badges, the host, the sidebar's byline, the one-day "updated"
// banner and the automatic-update trouble banner.
func (s *Service) withChrome(ctx context.Context, pd pageData) pageData {
	pd.Features = s.effectiveFeatures(ctx)
	lvl := s.consoleLevel(ctx)
	pd.Level, pd.LevelOverridden = lvl.Level, lvl.Overridden
	pd.Screens = s.offeredScreens(ctx, pd.Features, pd.Level)
	pd.Nav = navOf(ctx, func() navCounts { return s.navCounts(ctx, pd.Features) })
	pd.NavPlaces = navPlacesOf(pd.Screens, pd.Active, pd.Nav)
	pd.VisibleScopes = strings.Join(slices.DeleteFunc(searchScopesFor(pd.Features, pd.Level),
		func(scope string) bool { return scope == "all" }), " ")
	pd.sections = s.offeredSections(ctx, pd.Features, pd.Level)
	pd.Jumps = jumpEntries(pd.Screens, pd.sections)
	pd.More = s.moreAbove(pd.Features, pd.Screens, pd.sections, pd.Level)
	if pd.LevelBanner == nil {
		id := pd.Screen
		if id == "" {
			id = pd.Active
		}
		// A screen the sidebar offers below its level (Families while a
		// fence stands) is in the sidebar, so no banner says otherwise.
		if !slices.ContainsFunc(pd.Screens, func(sc screen) bool { return sc.ID == id }) {
			pd.LevelBanner = levelBannerFor(id, pd.Level)
		}
	}
	pd.UpdateBanner, pd.UpdateAlert = s.updateChrome(time.Now())
	pd.BackupAlert = s.backupChrome(time.Now())
	pd.Host = s.host
	pd.HostName = s.hostName
	pd.BylineHidden = s.bylineHidden(ctx)
	pd.BrowserKey = reachOf(ctx) != nil
	pd.BrowserProofMissing = unprovenUnlock(ctx)
	if pd.Since == nil {
		pd.Since = s.sinceFor(ctx)
	}
	return pd
}

// withFlash populates the banner fields from the ?notice= / ?error= query params
// a redirect-after-mutate handler set, so any full page renders the flash without
// per-page plumbing.
func withFlash(r *http.Request, pd pageData) pageData {
	q := r.URL.Query()
	pd.Notice = q.Get("notice")
	pd.FlashErr = q.Get("error")
	return pd
}

// returnPath is the request's own path and query minus the one-shot flash
// params, so a form that comes back here does not replay a stale message.
func returnPath(r *http.Request) string {
	u := *r.URL
	q := u.Query()
	q.Del("notice")
	q.Del("error")
	u.RawQuery = q.Encode()
	return safeNext(u.RequestURI())
}

// funcs are the template helpers shared by every page.
var funcs = template.FuncMap{
	"ago":            ago,
	"agoPhrase":      agoPhrase,
	"ts":             ts,
	"clock":          clock,
	"clockDate":      clockDate,
	"day":            day,
	"shortID":        shortID,
	"pct":            func(n, d int) int { return percent(n, d) },
	"add":            func(a, b int) int { return a + b },
	"plural":         plural,
	"capitalize":     capitalize,
	"sub":            func(a, b int) int { return a - b },
	"hasPrefix":      strings.HasPrefix,
	"copyBtn":        copyBtn,
	"shownTitle":     shownTitle,
	"agentPill":      agentPill,
	"planHref":       planHref,
	"mayContain":     core.MayContainLine,
	"isoPill":        isolationPill,
	"memKind":        memKind,
	"memKindRow":     memKindRow,
	"evtTone":        evtTone,
	"evtIcon":        evtIcon,
	"evtSev":         evtSev,
	"glint":          glintKind,
	"rowSev":         rowSev,
	"deltaChip":      deltaChip,
	"bandLine":       bandLine,
	"taskTone":       taskTone,
	"taskBadge":      taskBadge,
	"taskChip":       taskChip,
	"stepTrack":      stepTrack,
	"workMixBar":     workMixBar,
	"agoTime":        agoTime,
	"timeAs":         timeAs,
	"planTone":       planTone,
	"outcomeTone":    outcomeTone,
	"outcomeSegs":    outcomeSegs,
	"labPath":        labPath,
	"phaseRows":      phaseRows,
	"icon":           icon,
	"compactNum":     compactNum,
	"readyTasksHref": readyTasksHref,
	"readyOrder":     func() string { return readyOrderNote },
	"workWhy":        workWhy,
	"codeSpans":      codeSpans,
	"digits":         groupDigits,
	"kindLegend":     kindLegend,
	"kindBars":       kindBars,
	"sparkLine":      sparkLine,
	"paceStrip":      paceStrip,
	"ptlTrack":       ptlTrack,
	"areaChart":      areaChart,
	"stackedBar":     stackedBar,
	"coverageTrend":  coverageTrend,
	"evtLabel":       evtLabel,
	"agentHandle":    agentHandle,
	"whoWaits":       whoWaits,
	"planTitle":      planTitleText,
	"about":          pageAbout,
	// guide is a page or a section of the guide, in the console (help.go);
	// aboveLevel names the level of a screen or a Settings section this one
	// hides, for a link that leads there (levels.go).
	"guide":      docHref,
	"aboveLevel": aboveLevel,
	// famGates is what crosses a family's fence at a level: the Families
	// screen's three marks (families_open.go).
	"famGates": famGates,
	// familyMemberMenu is a fenced family's member as its chip and change
	// menu draw it (families.go).
	"familyMemberMenu": familyMemberMenu,
	"sameHost":         sameHost,
	"sortLabel":        sortLabel,
	// The shared parts of Settings and the lock screens (kit.go): an (i)
	// hint, a named one, a lease's time left, and the source chip's model.
	"hint":       hint,
	"hintFor":    hintFor,
	"timeLeft":   timeLeft,
	"sourceChip": sourceChip,
	// The kit's parts (kit_parts.go): the model each kit_shared.html
	// template draws.
	"kitChip": kitChip, "kitTag": kitTag, "kitHead": kitHead, "kitStat": kitStat,
	"kitNotice": kitNotice, "kitProgress": kitProgress, "kitFacts": kitFacts,
	"kitTone": kitTone,
	// static is a static file's link, its version included, and build this
	// build's id (static.go).
	"static": staticFiles.url,
	"build":  buildName,
	// joinAnd lists names as a sentence does ("a, b and c"): the access
	// pages' carry.
	"joinAnd": approval.JoinAnd,
}

// normHost folds a hostname to the form two machines' reports can be compared
// in: lowercase, no trailing ".local" (macOS reports both spellings).
func normHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".local")
}

// sameHost reports whether a session's recorded host is this console's own
// machine. An unknown side (either empty) counts as the same, so a missing host
// never earns a tag it cannot back up.
func sameHost(a, b string) bool {
	a, b = normHost(a), normHost(b)
	return a == "" || b == "" || a == b
}

// sortLabels names every sort key a console page accepts, so a compact sort
// menu can show the active choice ("Sort: Recent") without each template
// spelling out an if-chain. An unknown key renders as itself.
var sortLabels = map[string]string{
	"recent": "Recent", "name": "Name", "title": "Title", "reach": "Reach", "coverage": "Reach",
	"utility": "Asked for", "favorites": "Starred", "relevance": "Relevance", "newest": "Newest",
	"oldest": "Oldest", "project": "Project", "confidence": "Confidence",
}

func sortLabel(key string) string {
	if l, ok := sortLabels[key]; ok {
		return l
	}
	return key
}

// evtTone maps an event kind to a chip tone class (see console.css .kind.*), so
// the activity/timeline tables read at a glance: injections brand, reads/writes
// green, the gardener's own work brand. Amber is an event that waits on the owner
// (console.css's STATUS ROLES), so a supersession or an archival, which is
// finished, is neutral. Empty string = neutral.
func evtTone(kind string) string {
	switch {
	case strings.HasPrefix(kind, "retrieval"):
		return "brand"
	case strings.HasPrefix(kind, "gardener"):
		return "brand"
	case kind == "memory.superseded" || kind == "memory.archived":
		return ""
	case kind == "project.isolation.changed", kind == "family.changed":
		return "accent"
	case kind == "plan.approved", kind == "task.approved":
		return "ok"
	case strings.HasPrefix(kind, "plan."), kind == "subagent.captured":
		return "accent"
	case kind == "update.available":
		// The chip palette has no info tone; amber matches the health strip,
		// which marks the same fact warn: an owner action is waiting.
		return "warn"
	case kind == "update.applied":
		return "ok"
	case kind == "update.failed":
		return "warn"
	case kind == "backup.failed", kind == "backup.restore_failed":
		return "warn"
	case kind == "backup.created", kind == "backup.restored":
		return "ok"
	case strings.HasPrefix(kind, "memory.read"), strings.HasPrefix(kind, "memory.written"), strings.HasPrefix(kind, "note."):
		return "ok"
	case kind == "rule.matched":
		// A tool-time rule shown at a command: context delivered, as an
		// injection is.
		return "brand"
	default:
		return ""
	}
}

// eventLabels is the console's human vocabulary for event kinds: what a ledger
// row, a trace chip, or the live feed says happened. The raw kind is the
// machine's name for it and stays one hover away (a title attribute) and on the
// event page itself, so nothing that depends on the exact string is lost.
var eventLabels = map[string]string{
	"session.started":                "Session started",
	"session.ended":                  "Session ended",
	"memory.written":                 "Memory written",
	"memory.read":                    "Memory read",
	"memory.superseded":              "Memory superseded",
	"memory.archived":                "Memory archived",
	"memory.moved":                   "Memory moved",
	"memory.first_reuse":             "First read by another session",
	"repo.moved":                     "Repo moved",
	"favorite.changed":               "Star changed",
	"note.written":                   "Note written",
	"note.read":                      "Note read",
	"trial.recorded":                 "Trial recorded",
	"task.transition":                "Task moved",
	"retrieval.injected":             "Reached an agent",
	"gardener.action":                "Gardener",
	"tool.call":                      "Tool call",
	"tool.repeated":                  "Tool call, repeated",
	"hook.prompt":                    "Unmatched prompt",
	"recall.miss":                    "Search miss",
	"hook.error":                     "Hook error",
	"agent.mishap":                   "Mishap reported",
	"plan.captured":                  "Plan captured",
	"plan.presented":                 "Plan presented",
	"plan.approved":                  "Plan approved",
	"plan.shipped":                   "Plan shipped",
	"subagent.captured":              "Subagent captured",
	"project.isolation.changed":      "Isolation changed",
	"family.changed":                 "Family changed", // families.go
	"task.approved":                  "Task approved",  // proposals.go
	"project.stage_reached":          "Project matured",
	"gamification.record_broken":     "New record",
	"milestone.reached":              "Milestone",
	"settings.features_changed":      "Features changed",
	"settings.level_changed":         "Console level changed",
	"settings.injected_text_changed": "Kept text changed",
	"update.available":               "Update available",
	"update.applied":                 "Version changed", // a downgrade too; the summary says which
	"update.started":                 "Update started",
	"update.failed":                  "Update failed",
	"memory.screened":                "Write screened",
	"memory.held":                    "Write held",
	"memory.released":                "Held write released",
	"memory.discarded":               "Held write discarded",
	"session.tainted":                "Outside text read",
	"session.untainted":              "Outside-text mark cleared",
	"session.flagged":                "Session flagged",
	"session.unflagged":              "Session flag cleared",
	"session.transcript":             "Transcript copy",
	"backup.created":                 "Backup made",
	"backup.failed":                  "Backup failed",
	"backup.deleted":                 "Backup deleted",
	"backup.restored":                "Backup restored",
	"backup.restore_failed":          "Restore failed",

	// Tool-time rules (the tool_rules feature).
	"rule.matched": "Rule matched",
}

// evtLabel names an event kind for a reader. An unlisted kind is spelled out
// from its own parts ("foo.bar_baz" -> "Foo bar baz") rather than dropped, so a
// kind added later still reads as words until it earns an entry above.
func evtLabel(kind string) string {
	if l, ok := eventLabels[kind]; ok {
		return l
	}
	words := strings.TrimSpace(strings.NewReplacer(".", " ", "_", " ").Replace(kind))
	if words == "" {
		return "Event"
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

// evtIcon maps an event kind to a lucide icon name for the Interactions feed's
// type glyph, so tool calls, injections, sessions, and plans read at a glance.
// Mirrors the JS icon map in interactions.js. Unknown kinds get the activity mark.
func evtIcon(kind string) string {
	switch {
	case kind == "tool.call", kind == "tool.repeated":
		return "terminal"
	case kind == "retrieval.injected":
		return "brain"
	case kind == "hook.prompt":
		return "search"
	case strings.HasPrefix(kind, "session."):
		return "circle"
	case kind == "subagent.captured":
		return "git-fork"
	case kind == "project.isolation.changed", kind == "family.changed":
		return "lock"
	case kind == "task.approved":
		return "check"
	case kind == "memory.first_reuse":
		return "zap"
	case kind == "project.stage_reached":
		return "trending-up"
	case kind == "milestone.reached":
		// The milestone ledger's own glyph -- a medal, distinct from the
		// gamification records' trophy.
		return "award"
	case kind == "plan.shipped":
		// The settlement's own glyph, distinct from the plan-capture map.
		return "flag"
	case strings.HasPrefix(kind, "plan."):
		return "map"
	case kind == "gamification.record_broken":
		return "trophy"
	case kind == "agent.mishap", kind == "hook.error", kind == "update.failed",
		kind == "backup.failed", kind == "backup.restore_failed":
		return "triangle-alert"
	case kind == "backup.restored":
		return "history"
	case strings.HasPrefix(kind, "backup."):
		return "archive"
	case kind == "memory.written", kind == "note.written":
		return "pencil"
	case kind == "memory.read", kind == "note.read":
		return "eye"
	case kind == "memory.archived":
		return "archive"
	case kind == "memory.superseded", strings.HasPrefix(kind, "update."):
		return "refresh-cw"
	case kind == "memory.moved", kind == "repo.moved":
		return "folder-open"
	case kind == "favorite.changed":
		return "star"
	case kind == "trial.recorded":
		return "test-tube"
	case kind == "task.transition":
		return "list-checks"
	case kind == "gardener.action":
		return "sprout"
	case kind == "recall.miss":
		return "search"
	case kind == "mishaps.reviewed":
		return "check"
	case kind == "mishaps.rated":
		return "gauge"
	case kind == "mishaps.analyzed":
		return "lightbulb"
	case kind == "rule.matched":
		return "shield-check"
	default:
		return "activity"
	}
}

// taskTone is a bare task status's badge tone (see console.css .badge.*), for
// a row that carries nothing but the status: the tone of its word (taskwords.go,
// the one mapping).
func taskTone(status string) string { return statusWord(status).Tone }

// settingsPartials are the Settings page's sections, one file each, parsed
// with templates/settings.html, which dispatches to them.
var settingsPartials = []string{
	"templates/settings_experience.html",
	"templates/settings_attention.html",
	"templates/settings_features.html",
	"templates/settings_setup.html",
	"templates/settings_updates.html",
	"templates/settings_backups.html",
	"templates/settings_briefing.html",
	"templates/settings_workspaces.html",
	"templates/settings_engine.html",
	"templates/settings_gardener.html",
	"templates/settings_locked.html",
}

// parseTemplates parses the layout + every page into its own template set (an
// entity page also parses its peek_<name>.html companion so its content block
// can compose the shared "detail-body"), plus a standalone body fragment per
// peekNames entry.
func parseTemplates() (pages, fragments map[string]*template.Template, err error) {
	pages = make(map[string]*template.Template, len(pageNames))
	for _, name := range pageNames {
		t := template.New("layout").Funcs(funcs)
		files := []string{"templates/layout.html", "templates/" + name + ".html"}
		if name == "projectdetail" {
			files = append(files, "templates/context_shared.html")
		}
		if name == "projectdetail" || name == "plans" {
			files = append(files, "templates/plan_shared.html")
		}
		if name == "settings" {
			files = append(files, settingsPartials...)
		}
		// Settings' list of sections, beside every page that is one
		// (settings_frame.go).
		if sec, ok := settingsSectionByID(name); name == "settings" || ok && sec.Path != "" {
			files = append(files, "templates/settings_frame_shared.html")
		}
		// The task blocks (task_shared.html): the tasks page's own, and the
		// id chip and the gate's question every page that lists tasks draws.
		if name == "tasks" || name == "projectdetail" || name == "plans" || name == "now" || name == "inbox" ||
			name == "sessions" || name == "board" {
			files = append(files, "templates/task_shared.html")
		}
		// Retrieval's charts, the fold under Review's ledger (ledger.go).
		if name == "gardener" {
			files = append(files, "templates/retrieval.html")
		}
		// An agent's row (agent_row.go), beside every screen that lists agents.
		if agentRowPages[name] {
			files = append(files, "templates/agent_shared.html")
		}
		// A scope warrant's renewal chain, beside the warrant's page
		// (warrant_renewal.go).
		if name == "warrants" {
			files = append(files, "templates/warrant_chain_shared.html")
		}
		// The proposed steps' approval panel (proposals.go), a held write's
		// card (held_review.go) and a suggestion on its subject (suggest.go),
		// beside every page: any may draw the last.
		files = append(files, "templates/proposals_shared.html")
		// An item's own page (item_shared.html) and the project switcher
		// (scope_shared.html), beside the screens that draw them.
		if name == "library" || name == "tasks" || name == "plans" {
			files = append(files, "templates/item_shared.html")
		}
		if name == "library" || name == "projectdetail" || name == "tasks" || name == "plans" {
			files = append(files, "templates/scope_shared.html")
		}
		// The one list of memories and notes, on the Library and in a
		// project's two tabs, and how one of them is read.
		if name == "library" || name == "projectdetail" {
			files = append(files, "templates/library_shared.html")
		}
		if name == "library" {
			files = append(files, "templates/library_item.html")
		}
		// The shared parts of Settings and the lock screens (kit_shared.html:
		// the source chip, the steps list), beside every page.
		files = append(files, "templates/kit_shared.html")
		// What Home draws around its queue (home_frame.go).
		if name == "inbox" {
			files = append(files, "templates/home_shared.html")
		}
		// The vitals in one line (help_vitals.go), beside every page.
		files = append(files, "templates/vitals_shared.html")
		// The shared empty state (empty_shared.html, kit.go's emptyState),
		// beside every page.
		files = append(files, "templates/empty_shared.html")
		if entityPeekPages[name] {
			files = append(files, "templates/peek_"+name+".html")
		}
		t, perr := t.ParseFS(templateFS, files...)
		if perr != nil {
			return nil, nil, fmt.Errorf("console: parse %s: %w", name, perr)
		}
		pages[name] = t
	}
	// Standalone fragments: just the peek body, executed into the detail pane.
	fragments = make(map[string]*template.Template, len(peekNames))
	for _, name := range peekNames {
		t := template.New("peek_" + name).Funcs(funcs)
		files := []string{"templates/peek_" + name + ".html"}
		if name == "task" || name == "plan" {
			files = append(files, "templates/task_shared.html")
		}
		if name == "session" {
			files = append(files, "templates/task_shared.html", "templates/agent_shared.html")
		}
		// A memory and a note in the panel are their own page's item-sheet.
		if name == "memory" || name == "note" {
			files = append(files, "templates/item_shared.html", "templates/library_item.html",
				"templates/proposals_shared.html")
		}
		// The kit's parts, an agent's face among them, beside every panel.
		files = append(files, "templates/kit_shared.html")
		t, perr := t.ParseFS(templateFS, files...)
		if perr != nil {
			return nil, nil, fmt.Errorf("console: parse peek fragment %s: %w", name, perr)
		}
		fragments[name] = t
	}
	return pages, fragments, nil
}

// renderFragment writes an entity's peek body -- the "peek-body" block of
// templates/peek_<name>.html -- as a standalone HTML fragment, for a detail
// pane fetch (?peek=1). data is the entity payload (the fragment's dot).
func (s *Service) renderFragment(w http.ResponseWriter, r *http.Request, name string, data any) {
	tmpl, ok := s.fragments[name]
	if !ok {
		s.serverError(w, r, fmt.Errorf("console: no peek fragment %q", name))
		return
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "peek-body", data); err != nil {
		s.serverError(w, r, fmt.Errorf("console: render peek %s: %w", name, err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(uniqueHintIDs(buf.Bytes()))
}

// renderReader writes a library entity's reader fragment -- the
// "<entity>-reader" block of its library page template -- as a standalone HTML
// fragment, for the in-place reader swap (?reader=1). page names the library
// page ("tasks", "gardener"); block its reader template.
func (s *Service) renderReader(w http.ResponseWriter, r *http.Request, page, block string, data any) {
	tmpl, ok := s.pages[page]
	if !ok {
		s.serverError(w, r, fmt.Errorf("console: no such page %q", page))
		return
	}
	s.renderBlock(w, r, tmpl, block, data)
}

// renderBlock writes one block of a template as a standalone HTML fragment: a
// reader, or a part of a page that is fetched when its fold opens.
func (s *Service) renderBlock(w http.ResponseWriter, r *http.Request, tmpl *template.Template, block string, data any) {
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, block, data); err != nil {
		s.serverError(w, r, fmt.Errorf("console: render %s: %w", block, err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(uniqueHintIDs(buf.Bytes()))
}

// renderDetail serves an entity detail three ways: JSON for the CLI (wantsJSON),
// an HTML fragment for a detail-pane fetch (?peek=1), or -- by default -- a full
// layout-wrapped page (a shareable, no-JS fallback URL). name is the peek entity
// ("event"); pd.Data is its payload. The library entities (memory, note, task,
// plan) branch by hand in their handlers instead: a memory's, a note's and a
// task's default page is its item page (itempage.go), a plan's the Plans screen.
func (s *Service) renderDetail(w http.ResponseWriter, r *http.Request, name string, pd pageData) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, pd.Data)
		return
	}
	if r.URL.Query().Get("peek") == "1" {
		s.renderFragment(w, r, name, pd.Data)
		return
	}
	// Default: the entity's bespoke full page, whose content block composes the
	// same "detail-body" the fragment renders. Every full-page caller has one
	// (project routes non-peek requests to its workspace before reaching here);
	// render 500s on an unregistered page.
	s.render(w, r, name, pd)
}

// render writes a page as HTML, or -- when the caller asked for JSON (the CLI) --
// encodes just the page's Data payload. Nav counts are filled in best-effort.
func (s *Service) render(w http.ResponseWriter, r *http.Request, page string, pd pageData) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, pd.Data)
		return
	}
	sec, framed := framedSection(page, pd)
	if framed {
		pd = pd.inSettings(sec)
	}
	pd = s.withChrome(r.Context(), pd)
	if framed {
		pd.Settings, pd.LevelBanner = s.settingsFrameFor(r.Context(), sec, pd)
	}
	pd = withFlash(r, pd)
	pd.ReturnPath = returnPath(r)
	pd.Page, pd.SwapAsked = page, r.Header.Get(swapHeader) == "1"
	tmpl, ok := s.pages[page]
	if !ok {
		s.serverError(w, r, fmt.Errorf("console: no such page %q", page))
		return
	}
	layout := "layout"
	if patchRequest(r) {
		layout = "patch"
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, layout, pd); err != nil {
		s.serverError(w, r, fmt.Errorf("console: render %s: %w", page, err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set(buildHeader, consoleBuild)
	if layout == "patch" {
		// A patch is not a page. It must never be stored: a back or forward
		// navigation may reuse a stale cache entry for the same URL, and would
		// render the patch instead of the page.
		w.Header().Set("Cache-Control", "no-store")
	}
	// Two hints with the same words get ids of their own (kit.go).
	_, _ = w.Write(uniqueHintIDs(buf.Bytes()))
	s.warmBehind(r)
}

// The console's own fetches of a page it is showing -- the live refresh in
// layout.html and the in-place loads in static/navigation.js -- carry one of
// these headers. Both morph only the view and the sidebar's nav and account
// copy into the open document, so they are answered with the "patch" layout:
// just those parts, without the head, the shell, the dialogs, or the scripts.
const (
	liveHeader    = "X-Seam-Live"
	partialHeader = "X-Seam-Partial"
)

// patchRequest reports whether r is one of the console's own fetches of a page
// it is showing.
func patchRequest(r *http.Request) bool {
	return r.Header.Get(liveHeader) == "1" || r.Header.Get(partialHeader) == "1"
}

// wantsJSON reports whether the request prefers a JSON response (the seam CLI
// sets ?format=json; a browser never does).
func wantsJSON(r *http.Request) bool {
	if r.URL.Query().Get("format") == "json" {
		return true
	}
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/html")
}

// writeJSON renders v as the entire response. It encodes into a buffer first,
// like renderPage: encoding straight into w would commit the status line and
// then discover a failure mid-body, leaving the client a truncated document that
// is neither valid JSON nor an error it can detect. Buffering means the status
// is only chosen once the body is known to exist.
func writeJSON(w http.ResponseWriter, code int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		http.Error(w, "internal error: encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = buf.WriteTo(w)
}

// errorData is the payload for the styled in-console error page.
type errorData struct {
	Status  int
	Heading string
	Message string
	// Links are the places a lost reader most often means, drawn from the
	// screens this level offers; SearchNoun names what the search box covers.
	Links      []screen
	SearchNoun string
	// Back is the way back to the project a URL under
	// /console/projects/<slug> names (project_detail.go errorBackFor); nil
	// elsewhere, and for a project this request cannot read.
	Back *errorBack
}

// errorDestinations are the screens the styled error page offers, in order,
// by id: the places a lost reader most often means.
var errorDestinations = []string{homeScreenID, libraryScreenID, "sessions", "projects"}

// errorLinks picks up to four destinations the level offers, so a Basic owner
// is never sent to a screen their sidebar does not have.
func errorLinks(visible []screen) []screen {
	var out []screen
	for _, id := range errorDestinations {
		for _, sc := range visible {
			if sc.ID == id && sc.NavRow {
				out = append(out, sc)
			}
		}
		if len(out) == 4 {
			break
		}
	}
	return out
}

// renderErrorPage renders a full, layout-wrapped error page (sidebar + a way
// back) at the given HTTP status, so a bad/stale URL keeps the observer inside
// the console instead of dropping them on a bare "404 page not found". Only for
// browsers; JSON/CLI callers are answered before reaching here. Falls back to
// plaintext if the template is somehow unavailable.
func (s *Service) renderErrorPage(w http.ResponseWriter, r *http.Request, status int, heading, msg string) {
	// A ?peek=1 fetch is injected verbatim into the in-page detail pane; a
	// layout-wrapped page there nests the whole console inside the pane. Answer
	// fragment fetches (e.g. a stale row whose entity is gone) with a
	// fragment-shaped error instead.
	if r.URL.Query().Get("peek") == "1" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintf(w,
			`<article class="peek-entity"><div class="peek-head"><span class="badge danger">%d</span></div><h2 class="peek-title">%s</h2><p class="peek-desc">%s</p><p class="peek-note">The row may be stale: reload the list.</p></article>`,
			status, template.HTMLEscapeString(heading), template.HTMLEscapeString(msg))
		return
	}
	tmpl, ok := s.pages["error"]
	if !ok {
		http.Error(w, msg, status)
		return
	}
	pd := s.withChrome(r.Context(), pageData{Title: heading})
	pd.Data = errorData{
		Status: status, Heading: heading, Message: msg,
		Links:      errorLinks(pd.Screens),
		SearchNoun: searchScopeNoun(searchScopesFor(pd.Features, pd.Level)),
		Back:       s.errorBackFor(r),
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", pd); err != nil {
		http.Error(w, msg, status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(uniqueHintIDs(buf.Bytes()))
}

// badRequest reports a 400 in the caller's preferred format, for a strictly
// validated query param (an unknown enum value). The message names the bad
// param and lists the valid values so an agent driving the console by URL sees
// the fix rather than a silent default; a browser gets the styled error page.
func (s *Service) badRequest(w http.ResponseWriter, r *http.Request, msg string) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	s.renderErrorPage(w, r, http.StatusBadRequest, "Bad request", msg)
}

// notFound reports a 404 in the caller's preferred format, naming the missing
// entity so an agent driving the console by URL sees exactly what was not found;
// a browser gets the styled error page with a way back.
func (s *Service) notFound(w http.ResponseWriter, r *http.Request, msg string) {
	if wantsJSON(r) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": msg})
		return
	}
	s.renderErrorPage(w, r, http.StatusNotFound, "Not found", msg)
}

// serverError logs and reports a 500 in the caller's preferred format. The
// browser page stays generic (the detail is in the log, not the response). A
// failure that is only the browser giving up logs at debug (clientGoneHandler).
func (s *Service) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.logger.Error("console: request failed", "path", r.URL.Path, "error", err)
	if wantsJSON(r) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.renderErrorPage(w, r, http.StatusInternalServerError, "Something went wrong",
		"An internal error occurred and has been logged.")
}

// ---------------------------------------------------------------------------
// Template helpers
// ---------------------------------------------------------------------------

// ago renders a compact relative age ("3d", "5h", "just now"). It accepts a
// time.Time or *time.Time (nil/zero -> "-") so templates can pass nullable
// timestamps directly.
func ago(v any) string {
	t, ok := timeOf(v)
	if !ok {
		return "-"
	}
	return agoAt(t, time.Now())
}

// agoAt is ago measured from now. A time after now answers "now": ago is for
// what already happened; a lease's time left is durUntil's.
func agoAt(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < 0:
		return "now"
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo", int(d.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%dy", int(d.Hours()/(24*365)))
	}
}

// timeOf reads a template's time.Time or *time.Time argument; ok is false for
// nil, zero, or anything else.
func timeOf(v any) (time.Time, bool) {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case *time.Time:
		if x == nil {
			return time.Time{}, false
		}
		t = *x
	default:
		return time.Time{}, false
	}
	return t, !t.IsZero()
}

// agoTime is ago as a <time>: the relative age as its text, the instant in
// datetime, and ts's UTC stamp as its title -- the no-JS fallback, which
// shell.js replaces with this browser's local time (data-clock="title").
// A nil or zero time renders ago's "-".
func agoTime(v any) template.HTML {
	t, ok := timeOf(v)
	if !ok {
		return "-"
	}
	return timeAs(t, agoAt(t, time.Now()))
}

// timeAs renders text as a <time> for the instant v, with agoTime's titles:
// a lease line, say, whose hover tells when the lease runs out. A nil or zero
// time renders the text alone.
func timeAs(v any, text string) template.HTML {
	esc := template.HTMLEscapeString(text)
	t, ok := timeOf(v)
	if !ok {
		return template.HTML(esc)
	}
	return template.HTML(`<time datetime="` + t.UTC().Format(time.RFC3339) + `" data-clock="title" title="` +
		ts(t) + `">` + esc + `</time>`)
}

// ts formats a timestamp for a title= tooltip: a clean minute-precision UTC
// stamp ("2026-07-14 07:29 UTC"), instead of Go's default time.Time String()
// with microseconds and a "+0000 UTC" suffix. Accepts time.Time or *time.Time;
// a nil or zero time renders "" so the attribute is simply empty.
func ts(v any) string {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case *time.Time:
		if x == nil {
			return ""
		}
		t = *x
	default:
		return ""
	}
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04 MST")
}

// clock renders an instant as a wall-clock time in the viewer's own zone,
// naming none (owner decision 2026-11-08): a <time data-clock> whose text is
// the daemon's local "15:04", which shell.js rewrites as this browser's wall
// clock. Accepts time.Time or *time.Time; a zero or nil time renders nothing.
func clock(v any) template.HTML { return clockElement(v, "15:04", "time") }

// clockDate is clock with the date: "2026-11-08 14:05".
func clockDate(v any) template.HTML { return clockElement(v, "2006-01-02 15:04", "date") }

// clockElement renders t in layout as the <time data-clock=kind> shell.js
// localizes. Only the formatted instant goes into the markup.
func clockElement(v any, layout, kind string) template.HTML {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case *time.Time:
		if x == nil {
			return ""
		}
		t = *x
	default:
		return ""
	}
	if t.IsZero() {
		return ""
	}
	return template.HTML(`<time datetime="` + t.UTC().Format(time.RFC3339) + `" data-clock="` + kind + `">` +
		t.Local().Format(layout) + `</time>`)
}

// day formats a timestamp as its calendar date ("2026-08-07"), for lines that
// witness when something happened rather than how long ago. Accepts time.Time
// or *time.Time like ts; a nil or zero time renders "".
func day(v any) string {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x
	case *time.Time:
		if x == nil {
			return ""
		}
		t = *x
	default:
		return ""
	}
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02")
}

// copyBtn renders a small quiet copy-to-clipboard button carrying the FULL
// value in a data-copy attribute; the global handler in layout.html copies it
// on click. Pass the untruncated id/name/slug/path -- not the shortID display
// text. The value is HTML-attribute-escaped; an empty value renders nothing so
// callers can drop it inline next to conditionally-shown fields. It carries
// both the copy and check glyphs; CSS toggles them via the .copied class.
func copyBtn(value string) template.HTML {
	if value == "" {
		return ""
	}
	esc := template.HTMLEscapeString(value)
	return template.HTML(`<button type="button" class="copy-btn" data-copy="` + esc +
		`" aria-label="Copy" title="Copy">` + string(icon("copy")) + string(icon("check")) + `</button>`)
}

// shortID returns the last 8 chars of a ULID for compact display. The last 8
// distinguish ULIDs better than the first 8 (ULID prefixes are the timestamp,
// so recent ids share them); the Interactions client does the same (id.slice(-8))
// so a given id renders identically server-side and client-side.
func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[len(id)-8:]
}

// compactNum renders a count for dense stat rows: plain below 1000, then one
// decimal with a k/M/B suffix ("12.4k", "1.2M", "1.8B"), dropping a trailing
// ".0". A value that rounds up to the next unit's 1000 moves to that unit, so
// 999,950 reads "1M", never "1000k".
func compactNum(n int) string {
	if n < 0 {
		return "-" + compactNum(-n)
	}
	if n < 1000 {
		return strconv.Itoa(n)
	}
	units := []struct {
		div    float64
		suffix string
	}{{1e3, "k"}, {1e6, "M"}, {1e9, "B"}}
	for i, u := range units {
		v := math.Round(float64(n)/u.div*10) / 10
		if v >= 1000 && i < len(units)-1 {
			continue
		}
		return strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0") + u.suffix
	}
	return strconv.Itoa(n) // unreachable: the last unit always returns
}

// shownTitle is an agent-written title as the console shows it: each spaced
// double hyphen a colon ("Retire the v1 port: after the cutover"), since the
// owner reads no double hyphen and no em or en dash in its place
// (console-copy-no-dashes). It is display only: the stored title, what a copy
// button copies and what a JSON answer carries stay as the agent wrote them.
// The body of a note or a task is never touched; a command in it keeps its
// " -- ".
func shownTitle(s string) string { return strings.ReplaceAll(s, " -- ", ": ") }

// codeSpans renders one line of agent-written text with its `code` spans as
// <code>, escaping everything else: a mishap report quotes commands in
// backticks, and the list showed the backticks raw. A backtick with no
// partner stays as written.
func codeSpans(s string) template.HTML {
	var b strings.Builder
	for {
		open := strings.IndexByte(s, '`')
		if open < 0 {
			break
		}
		end := strings.IndexByte(s[open+1:], '`')
		if end < 0 {
			break
		}
		end += open + 1
		b.WriteString(template.HTMLEscapeString(s[:open]))
		if code := s[open+1 : end]; code != "" {
			b.WriteString("<code>" + template.HTMLEscapeString(code) + "</code>")
		}
		s = s[end+1:]
	}
	b.WriteString(template.HTMLEscapeString(s))
	return template.HTML(b.String()) //nolint:gosec // every part is escaped above
}

// percent computes n/d as a rounded whole percentage (0 when d == 0).
func percent(n, d int) int {
	if d == 0 {
		return 0
	}
	return int(float64(n)/float64(d)*100 + 0.5)
}

// durUntil renders the remaining time until t as a compact "22m left" / "1h left".
// It is the countdown half of ago(): both the project workspace and the sessions
// screen render task leases with it.
func durUntil(t, now time.Time) string {
	d := t.Sub(now)
	if d <= 0 {
		return "expired"
	}
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm left", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh left", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd left", int(d.Hours()/24))
	}
}
