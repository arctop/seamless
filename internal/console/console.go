// Package console serves the Seamless observability UI: server-rendered
// html/template pages plus an SSE feed, with no node/npm/React or build step.
// It is read-mostly -- the writes are the owner's overrides and curation
// actions: archiving a memory, approving a plan, force-releasing a task's claim
// lock, asking the gardener for proposals (request/split) and resolving them
// (apply/dismiss/retarget), saving or resetting the briefing settings, and
// steering updates: switching the background update check and automatic
// updates, asking it to check now, installing the newest release now, and
// resuming automatic updates after they paused themselves, the backups:
// their schedule and folder, Back up now, deleting one, and restoring one,
// and marking the agents' reported mishaps reviewed.
// Access is guarded by the same static bearer key as the MCP surface: a browser
// trades the key for a cookie at /console/login, and the seam CLI presents the
// key as a bearer token. With console.sign_in: passkey (Config.SignIn) a
// browser signs in with an enrolled passkey instead, and the key signs no
// browser in (signin.go).
package console

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/transcripts"
	"github.com/arctop/seamless/internal/warrants"
)

// cookieName holds the console session token: a hash of the static key, never
// the key itself, or under passkey sign-in a random value whose sign-in row
// binds it to the browser's key (signin.go). It is HttpOnly and scoped to
// /console.
const cookieName = "seamless_console"

const (
	formBodySmall    int64 = 8 << 10
	formBodyStandard int64 = 16 << 10
	formBodyFamily   int64 = 64 << 10
)

// Config wires the console's dependencies. Files/Gardener/Events are used by the
// write actions (archive, apply/dismiss) and the live feed; DB backs every read.
type Config struct {
	// DB serves every console read. Under peer_auth, while projects are locked,
	// it is a filtered read-only handle on which those projects do not exist
	// (store.OpenView), and the writes go to WriteDB.
	DB *sql.DB
	// WriteDB is where console writes go when DB is a read-only filtered
	// handle; nil means DB itself (peer_auth off, or nothing locked). A write
	// names its target by id or slug, and the handler reads that target through
	// DB first, so a project hidden from DB cannot be written either.
	WriteDB  *sql.DB
	Files    *files.Manager
	Gardener *gardener.Service
	Events   *events.Recorder
	// Screening backs the Held screen (the screening optional feature): the
	// held queue's release and discard, and clearing a session's
	// outside-text mark. It writes through the main database handle.
	Screening *screening.Service
	// RestrictedAccounts reports that peer_auth names restricted local
	// accounts (peer_auth.restricted). Their changes to briefing-injected
	// kinds wait in the held queue as proposals whether or not write
	// screening is on, so the Held screen's list, release (Promote) and
	// discard are served even while the screening feature is off -- showing
	// only the proposals (held_proposals.go). The screening-only routes
	// (lockdown, the review, corpus marks, session marks) stay behind the
	// feature. False is exactly the previous behavior.
	RestrictedAccounts bool
	// PeerAuth says peer_auth is on. A feature that needs it (the warrants
	// feature, features.Feature.NeedsPeerAuth) says on its Settings row, while
	// it is off, that nothing registers. False is every install without
	// peer_auth, whose rows are otherwise unchanged.
	PeerAuth bool
	// Retrieve backs the search page and command palette: the same fused
	// FTS+semantic engine recall uses, through its human-facing Search entry
	// point. A nil Retrieve degrades search to the structured entities only.
	Retrieve    *retrieve.Service
	APIKey      string
	DataDir     string // for resolving memory/note file paths to absolute editor links
	ConfigPath  string // absolute path of the config file this daemon loaded; empty when config is env-only
	DBPath      string // absolute path of the SQLite database, for the Settings storage panel
	Budgets     config.Budgets
	GardenerCfg config.Gardener // for the Settings page (read-only display)
	// Embedding describes the embedder this process resolved at serve start.
	// It is fixed for the daemon's life: the console's on/off override and any
	// config change apply from the next restart, and the Settings page uses the
	// gap between this and the stored override to say so.
	Embedding EmbeddingRuntime
	// BriefingCfg is the file/env briefing base the Settings page edits: the
	// form's effective values are this plus the store's override row, and a
	// save writes the override (never the file).
	BriefingCfg config.Briefing
	// Features is the file/env optional-features base. The effective state is
	// this plus the store's override row, resolved live per request (see
	// effectiveFeatures) so a Settings save applies without a restart.
	Features config.Features
	// Version is the daemon's build version (seamlessd's buildVersion), shown
	// on the Home health strip and in Settings -> Your setup. Empty omits it.
	Version string
	// Updates is the background update check (*update.Checker in the daemon):
	// Settings -> Updates, the health strip's version fact, the one-day
	// "updated" banner and the automatic-update trouble banner read it, and
	// the Updates POSTs steer it. nil means this process runs no update check
	// (tests, tools): the section says so, its POSTs answer with an error
	// flash, and the strip keeps the plain version.
	Updates UpdatesView
	// Backups is the backup service (*backup.Service in the daemon): Settings
	// -> Backups, the Backups row in Your setup, the every-page alert while
	// automatic backups are in trouble and the System screen's Backups part
	// read it, and the Backups POSTs steer it. nil means backups are not
	// running in this process (tests, tools): the section says so and its
	// POSTs answer with an error flash.
	Backups BackupsView
	// Level is the file/env console level base (config.Console.Level): how much
	// of the console the owner sees. The effective level is this plus the
	// store's level row, resolved live per request (see consoleLevel). Empty
	// means the config default; any other value must be one of
	// config.ConsoleLevels, or New refuses it.
	Level string
	// SessionIdleTTL is the configured live/idle threshold for session displays
	// (gardener.session_idle_minutes); <= 0 falls back to core.SessionIdleTTL.
	SessionIdleTTL time.Duration
	// SecureCookies marks the console session cookie Secure. It follows
	// config.TLSEnabled and nothing else: a browser silently DROPS a Secure
	// cookie that arrives over http, so setting it on a plaintext listener
	// would lock the owner out of their own console with no error anywhere.
	SecureCookies bool
	// Approvals backs the Approvers page (the owner's passkeys and Touch ID
	// keys for locked projects) and the lock page. Nil -- peer_auth is off --
	// makes every such route a 404, and nothing else shows it.
	Approvals ApprovalsView
	// Warrants is the warrants service (*warrants.Service) under peer_auth:
	// the Warrants screen, where the owner signs, declines and revokes
	// warrants (warrants.go), and the Approvers page's Export for executors.
	// Nil -- peer_auth is off -- makes every such route a 404, and nothing
	// shows it.
	Warrants WarrantsView
	// ForceLocked is peer_auth.force_locked: the locks only the config file
	// can remove.
	ForceLocked []string
	// RequestRestart asks the daemon for a clean restart, once a lock change
	// is stored: the locked projects are read at startup. Nil restarts
	// nothing, and the lock page says the change is waiting.
	RequestRestart func()
	// Grants backs the read grants, which serve wires always: while access
	// requests are on (IsolationRequests, or the family_fences feature, read
	// live; grantsOn) the Access requests page lists a confidential project's
	// requests and the live grants with Revoke, and -- without peer_auth,
	// where Approvals is nil -- approves one with the bearer key or the
	// console cookie (the advisory tier). Off, and nil, change nothing.
	Grants GrantsView
	// IsolationRequests is the config's isolation.requests (file and env):
	// with Grants set, access requests are on while it is, and while the
	// family_fences feature is on (features.RequestsOn).
	IsolationRequests bool
	// Terminal tells seam approve how to run the terminal path's commit
	// (the daemon's account, its seamlessd, its config); nil omits it.
	Terminal *TerminalApprover
	// Deployment says how this daemon runs, for the System and Privacy
	// screens: where it listens, the peer_auth socket and the OS accounts
	// involved. A zero value reads as a default install.
	Deployment Deployment
	// Views is the pool of filtered handles while peer_auth locks a project
	// (store.Views): each request reads the one that leaves out exactly the
	// locked projects it holds nothing open on (reach.go). DB is the pool's
	// base handle then. Nil -- nothing locked -- reads every request through
	// DB, as before.
	Views *store.Views
	// SignIn is console sign-in with a passkey (console.sign_in: passkey;
	// *approval.SignIn in the daemon). Set, a browser signs in with an
	// enrolled passkey, bound to its key like a console unlock, the key
	// derives no cookie, and the Add a passkey page serves (signin.go). Nil --
	// the default -- is exactly the key's sign-in, and those routes are 404s.
	SignIn SignInView
	// Devices is device pairing (*devices.Service in the daemon): the Devices
	// page, where the owner mints a pairing code, approves a pairing under
	// peer_auth and revokes a device. Set only on a server that serves other
	// computers; nil -- the default -- makes every such route a 404, and no
	// page names it (devices.go).
	Devices DevicesView
	// Transcripts keeps flagged sessions' transcript copies: the session page
	// says whether one is kept, and the owner reads it at
	// /console/sessions/{id}/transcript. Nil keeps none.
	Transcripts *transcripts.Service
	// WarrantRenewals is the warrants service, for the scope warrant renewal
	// pages and the chain beside a warrant (warrant_renewal.go, WR5). Nil --
	// no peer_auth -- makes those routes 404s.
	WarrantRenewals *warrants.Service
	Logger          *slog.Logger
}

// Service renders the console and serves its routes.
type Service struct {
	cfg       Config
	logger    *slog.Logger
	pages     map[string]*template.Template
	fragments map[string]*template.Template // peek-body fragments, keyed by entity
	// host names the machine this daemon runs on, for the sidebar account row.
	// Resolved once at construction: it cannot change for the process.
	//
	// It reads "server <name>" rather than a bare hostname because the console
	// may now be open on a different machine than the daemon: the row used to
	// say "this machine", which stopped being true the moment a second device
	// could reach it. An unreadable hostname degrades to "server" alone -- never
	// to a guess, and never back to "this machine".
	host string
	// hostName is the bare, normalized hostname behind host ("example-host"), so a
	// list can tag only the sessions that ran on a DIFFERENT machine instead
	// of stamping this one's name on every row.
	hostName string
	// baseLevel is cfg.Level parsed once: the level in force when no stored
	// row overrides it.
	baseLevel level
	// sky remembers the Overview's last few knowledge-sky charts, so a live
	// refresh sends a page only what changed in the chart it holds.
	sky skyLedger
	// stats gates the retrieval-stats rebuild the analytics screens ask for
	// on every render (freshRetrievalStats).
	stats statsGate
	// signinPages holds the Add a passkey page, a standalone document like
	// the login page (signin.go).
	signinPages *template.Template
}

// New builds a console Service, parsing its templates once.
func New(cfg Config) (*Service, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	logger = slog.New(clientGoneHandler{logger.Handler()})
	baseName := cfg.Level
	if baseName == "" {
		baseName = config.Defaults().Console.Level
	}
	baseLevel, err := parseLevel(baseName)
	if err != nil {
		return nil, fmt.Errorf("console.New: %w", err)
	}
	pages, fragments, err := parseTemplates()
	if err != nil {
		return nil, err
	}
	signinPages, err := signInTemplates()
	if err != nil {
		return nil, err
	}
	// The Devices page parses with the layout like every page; it is listed
	// here rather than in pageNames, beside the routes it serves.
	devicesPage, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/devices.html")
	if err != nil {
		return nil, fmt.Errorf("console: parse devices: %w", err)
	}
	pages["devices"] = devicesPage
	// The Locks page likewise (locks.go).
	locksPage, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/locks.html")
	if err != nil {
		return nil, fmt.Errorf("console: parse locks: %w", err)
	}
	pages["locks"] = locksPage
	// The scope warrant renewal pages likewise (warrant_renewal.go, WR5).
	if err := addWarrantRenewalPages(pages); err != nil {
		return nil, err
	}
	// The Board page likewise (board.go).
	boardPage, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/board.html")
	if err != nil {
		return nil, fmt.Errorf("console: parse board: %w", err)
	}
	pages["board"] = boardPage
	// host is the machine's own name as the OS gives it ("" when it gives
	// none): the sidebar's account row and Settings > Your setup show it.
	host, hostName := "", ""
	if name, herr := os.Hostname(); herr == nil && strings.TrimSpace(name) != "" {
		host = strings.TrimSpace(name)
		hostName = normHost(name)
	}
	return &Service{
		cfg: cfg, logger: logger, pages: pages, fragments: fragments,
		host: host, hostName: hostName, baseLevel: baseLevel, signinPages: signinPages,
	}, nil
}

// Register mounts the console routes on mux under /console. Public routes are the
// login page and the stylesheet; everything else requires the key.
//
// Every route -- public included -- is registered through `secured`, which
// attaches the console's security response headers. Going through one helper
// rather than each handler setting its own is what makes that coverage
// structural: a route added later cannot forget. `serverTimed` rides the same
// helper: every answer to a signed-in request says how long its handler took
// (servertiming.go).
func (s *Service) Register(mux *http.ServeMux) {
	handle := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, secured(serverTimed(h))) }
	post := func(pattern string, maxBytes int64, h http.HandlerFunc) {
		handle(pattern, s.auth(s.parseForm(maxBytes, s.relayDecisions(followable(s.fromHome(h))))))
	}
	// gated composes into the same helpers, so an optional feature's routes
	// inherit security headers and auth exactly like every other route and can
	// only ever add the feature check on top.
	gated := func(key features.Key, h http.HandlerFunc) http.HandlerFunc { return s.gate(key, h) }

	handle("GET /console/static/console.css", staticFiles.serve)
	handle("GET /console/static/icons.svg", staticFiles.serve)
	handle("GET /console/static/screen-board.css", staticFiles.serve)
	handle("GET /console/static/screen-diary.css", staticFiles.serve)
	handle("GET /console/static/screen-families.css", staticFiles.serve)
	handle("GET /console/static/screen-mishaps.css", staticFiles.serve)
	handle("GET /console/static/screen-now.css", staticFiles.serve)
	handle("GET /console/static/screen-privacy.css", staticFiles.serve)
	handle("GET /console/static/screen-retrieval.css", staticFiles.serve)
	handle("GET /console/static/screen-session.css", staticFiles.serve)
	handle("GET /console/static/screen-settings.css", staticFiles.serve)
	handle("GET /console/static/screen-system.css", staticFiles.serve)
	handle("GET /console/static/keys.js", staticFiles.serve)
	handle("GET /console/static/rows.js", staticFiles.serve)
	handle("GET /console/static/interactions.js", staticFiles.serve)
	handle("GET /console/static/search.js", staticFiles.serve)
	handle("GET /console/static/library.js", staticFiles.serve)
	handle("GET /console/static/scope.js", staticFiles.serve)
	handle("GET /console/static/charts.js", staticFiles.serve)
	handle("GET /console/static/navigation.js", staticFiles.serve)
	handle("GET /console/static/build.js", staticFiles.serve)
	handle("GET /console/static/shell.js", staticFiles.serve)
	handle("GET /console/static/panel.js", staticFiles.serve)
	handle("GET /console/static/sky.js", staticFiles.serve)
	handle("GET /console/static/orrery.js", staticFiles.serve)
	handle("GET /console/static/privacy.js", staticFiles.serve)
	handle("GET /console/static/favicon.svg", staticFiles.serve)
	handle("GET /console/static/browserkey.js", staticFiles.serve)
	handle("GET /console/static/passkey.js", staticFiles.serve)
	handle("GET /console/static/backups.js", staticFiles.serve)
	handle("GET /console/static/diary.js", staticFiles.serve)
	handle("GET /console/static/board.js", staticFiles.serve)
	handle("GET /console/static/attention.js", staticFiles.serve)
	handle("GET /console/static/inbox.js", staticFiles.serve)
	handle("GET /console/static/screen-home.css", staticFiles.serve)
	// The page scripts: what was a template's inline block (csp_pages.go).
	handle("GET /console/static/page-access-one.js", staticFiles.serve)
	handle("GET /console/static/page-approvers.js", staticFiles.serve)
	handle("GET /console/static/page-arrived.js", staticFiles.serve)
	handle("GET /console/static/page-attend.js", staticFiles.serve)
	handle("GET /console/static/page-board-conversation.js", staticFiles.serve)
	handle("GET /console/static/page-devices.js", staticFiles.serve)
	handle("GET /console/static/page-families.js", staticFiles.serve)
	handle("GET /console/static/page-gardener.js", staticFiles.serve)
	handle("GET /console/static/page-head.js", staticFiles.serve)
	handle("GET /console/static/page-interactions.js", staticFiles.serve)
	handle("GET /console/static/page-layout.js", staticFiles.serve)
	handle("GET /console/static/page-lock.js", staticFiles.serve)
	handle("GET /console/static/page-login-kit.js", staticFiles.serve)
	handle("GET /console/static/page-login.js", staticFiles.serve)
	handle("GET /console/static/page-no-live-refresh.js", staticFiles.serve)
	handle("GET /console/static/page-now-arcade.js", staticFiles.serve)
	handle("GET /console/static/page-now.js", staticFiles.serve)
	handle("GET /console/static/page-overview.js", staticFiles.serve)
	handle("GET /console/static/page-plan-steps.js", staticFiles.serve)
	handle("GET /console/static/page-projectdetail.js", staticFiles.serve)
	handle("GET /console/static/page-projects.js", staticFiles.serve)
	handle("GET /console/static/page-proposals.js", staticFiles.serve)
	handle("GET /console/static/page-session.js", staticFiles.serve)
	handle("GET /console/static/page-settings.js", staticFiles.serve)
	handle("GET /console/static/page-signin-add.js", staticFiles.serve)
	handle("GET /console/static/page-system-view.js", staticFiles.serve)
	handle("GET /console/static/page-system.js", staticFiles.serve)
	handle("GET /console/static/page-theme.js", staticFiles.serve)
	handle("GET /console/static/page-unlock.js", staticFiles.serve)
	handle("GET /console/static/page-warrants.js", staticFiles.serve)
	handle("GET /console/static/help.js", staticFiles.serve)
	handle("GET /console/static/help.css", staticFiles.serve)
	handle("GET /console/sw.js", s.serveServiceWorker)
	// The typefaces and their license notice (static.go).
	handle("GET /console/static/fonts/fraunces.woff2", staticFiles.serve)
	handle("GET /console/static/fonts/fraunces-italic.woff2", staticFiles.serve)
	handle("GET /console/static/fonts/instrument-sans.woff2", staticFiles.serve)
	handle("GET /console/static/fonts/ibm-plex-mono-400.woff2", staticFiles.serve)
	handle("GET /console/static/fonts/ibm-plex-mono-400-italic.woff2", staticFiles.serve)
	handle("GET /console/static/fonts/ibm-plex-mono-500.woff2", staticFiles.serve)
	handle("GET /console/static/fonts/OFL-NOTICE.txt", staticFiles.serve)
	handle("GET /console/login", s.loginForm)
	handle("POST /console/login", s.parseForm(formBodySmall, s.loginSubmit))
	// The key's sign-out, behind passkey sign-in's when that is on: a signed-in
	// browser signs out with its cookie alone (signOutFirst).
	handle("POST /console/logout", s.signOutFirst(s.auth(s.parseForm(formBodySmall, followable(s.logout)))))
	// Passkey sign-in and the Add a passkey page: public (their callers are
	// not signed in yet), a 404 while the key signs browsers in (signin.go).
	handle("POST /console/signin/begin", s.signInRoute(s.parseForm(formBodySmall, s.signInBegin)))
	handle("POST /console/signin/finish", s.signInRoute(s.parseForm(formBodyPasskey, s.signInFinish)))
	handle("GET /console/passkeys/add", s.signInRoute(s.passkeyAddPage))
	handle("POST /console/passkeys/add/begin", s.signInRoute(s.parseForm(formBodySmall, s.passkeyAddBegin)))
	handle("POST /console/passkeys/add/finish", s.signInRoute(s.parseForm(formBodyPasskey, s.passkeyAddFinish)))
	handle("GET /console/passkeys/add/status", s.signInRoute(s.passkeyAddStatus))
	// The terminal sign-in: begun by the browser, its code approved on the
	// server as the daemon's account (signin_terminal.go).
	handle("POST /console/signin/terminal/begin", s.signInRoute(s.parseForm(formBodySmall, s.terminalSignInBegin)))
	handle("GET /console/signin/terminal/status", s.signInRoute(s.terminalSignInStatus))
	// How the console signs a browser in, for the owner's setup (signin_terminal.go).
	handle("GET /console/signin/state", s.auth(s.signInStateJSON))

	handle("GET /console/{$}", s.auth(s.overview))
	// What waits on the owner, as items (needs_items.go): the list and one
	// item, in JSON, read like every console page.
	handle("GET "+needsPath, s.auth(s.needsList))
	handle("GET "+needsPath+"/{id}", s.auth(s.needsOne))
	handle("GET /console/now", s.auth(s.nowPage))
	handle("GET /console/since", s.auth(s.sinceDigest))
	// Caught up moves the owner's last-seen stamp, the one every browser
	// reads (since.go): what the owner has seen is the owner's to say.
	post("POST /console/since", formBodySmall, ownerHands(s.sinceCaughtUp))
	handle("GET /console/search", s.auth(s.searchPage))
	// Help (help.go): the guide, from the binary, the ? dialog for a page, and
	// what the palette says of the places the sidebar leaves out.
	handle("GET /console/help", s.auth(s.helpPageRoute))
	handle("GET /console/help/{page...}", s.auth(s.helpPageRoute))
	handle("GET /console/help/sheet", s.auth(s.helpSheetRoute))
	handle("GET /console/help/find", s.auth(s.helpFindRoute))
	handle("GET /console/interactions", s.auth(s.interactions))
	handle("GET /console/system", s.auth(s.systemPage))
	handle("GET /console/privacy", s.auth(s.privacyPage))
	// The Diary (diary.go), behind its optional feature: one entry per day.
	handle("GET /console/diary", s.auth(gated(features.Diary, s.diaryPage)))
	// Home (inbox.go): the queue of what waits on the owner, decided in place.
	// Step I5 moves it to /console/: these two routes and the screen's entry
	// are what names its address.
	handle("GET "+homePath, s.auth(s.homePage))
	handle("GET "+homePath+"/{id}", s.auth(s.homeItemPage))
	handle("GET /console/sessions", s.auth(s.sessionsList))
	handle("GET /console/mishaps", s.auth(s.mishapsPage))
	// Marking the mishaps reviewed clears the Overview's mishap item: the
	// owner's acknowledgement, never an agent's (mishaps.go).
	post("POST /console/mishaps/reviewed", formBodySmall, ownerHands(s.mishapsReviewed))
	// The impact review (mishaps_impact.go): the reports a rating pass rates,
	// an agent's ratings and its analysis (seam mishaps pending, rate and
	// analysis, which the seam-mishaps skill runs), and the decision on a
	// suggested action, which the owner makes on the Insights tab and an
	// agent that carried the action out may record (seam mishaps action).
	handle("GET /console/mishaps/pending", s.auth(s.mishapsPending))
	post("POST /console/mishaps/ratings", formBodyMishapDoc, s.mishapsRate)
	post("POST /console/mishaps/analyses", formBodyMishapDoc, s.mishapsAnalyze)
	post("POST /console/mishaps/actions", formBodySmall, s.mishapsAction)
	handle("GET /console/sessions/{id}", s.auth(s.sessionDetail))
	handle("GET /console/sessions/{id}/transcript", s.auth(s.sessionTranscript))
	handle("GET /console/memories", s.auth(s.memoriesList))
	handle("GET /console/memories/{id}", s.auth(s.memoryDetail))
	post("POST /console/memories/{id}/archive", formBodySmall, s.memoryArchive)
	post("POST /console/memories/{id}/restore", formBodySmall, s.memoryRestore)
	handle("GET /console/notes", s.auth(s.notesList))
	handle("GET /console/notes/{id}", s.auth(s.noteDetail))
	post("POST /console/notes/{id}/delete", formBodySmall, s.noteDelete)
	handle("GET /console/retrieval", s.auth(s.retrieval))
	handle("GET /console/tasks", s.auth(s.tasks))
	handle("GET /console/tasks/{id}", s.auth(s.taskDetail))
	post("POST /console/tasks/{id}/release", formBodySmall, s.taskRelease)
	post("POST /console/tasks/{id}/status", formBodySmall, s.taskStatus)
	post("POST /console/tasks/{id}/gate/clear", formBodySmall, ownerHands(s.taskGateClear))
	post("POST /console/tasks/{id}/gate", formBodySmall, s.taskGateSet)
	handle("GET /console/plans", s.auth(s.plansList))
	handle("GET /console/plans/{slug}", s.auth(s.planDetail))
	post("POST /console/plans/{slug}/approve", formBodySmall, s.planApprove)
	// A plan's proposed steps (proposals.go): approving one, or a batch, is
	// the owner's alone -- a confirm without peer_auth, one passkey over the
	// batch's hash under it.
	post("POST /console/tasks/approve", formBodyFamily, ownerHands(s.familiesWritable(s.taskApprove)))
	post("POST /console/tasks/approve/begin", formBodyFamily, ownerHands(s.familiesWritable(s.taskApproveBegin)))
	post("POST /console/tasks/approve/finish", formBodyFamily, ownerHands(s.familiesWritable(s.taskApproveFinish)))
	// The repo locks (locks.go), behind their optional feature: every
	// decision on one is the owner's.
	handle("GET /console/locks", s.auth(gated(features.RepoLocks, s.locksPage)))
	handle("GET /console/locks/{id}", s.auth(gated(features.RepoLocks, s.lockDetail)))
	post("POST /console/locks/{id}/release", formBodySmall, ownerHands(gated(features.RepoLocks, s.lockRelease)))
	post("POST /console/locks/{id}/approve", formBodySmall, ownerHands(gated(features.RepoLocks, s.lockApprove)))
	post("POST /console/locks/{id}/discard", formBodySmall, ownerHands(gated(features.RepoLocks, s.lockDiscard)))
	// Scope warrant renewals (warrant_renewal.go, WR5), behind the warrants
	// feature: like every Warrants route, the owner's alone (warrantRoute);
	// starting one and readying one for the signature are the owner's
	// decisions, and the warrant page's ceremony signs it.
	handle("GET /console/warrants/{id}/renewal", s.auth(gated(features.Warrants, s.warrantRoute(s.warrantRenewalPage))))
	post("POST /console/warrants/{id}/renewal/sign", formBodyStandard, ownerHands(gated(features.Warrants, s.warrantRenewalSign)))
	handle("GET /console/warrants/{id}/renew", s.auth(gated(features.Warrants, s.warrantRoute(s.warrantRenewForm))))
	post("POST /console/warrants/{id}/renew", formBodyStandard, ownerHands(gated(features.Warrants, s.warrantRenew)))
	// The message board (board.go), behind its optional feature: the owner
	// reads every channel and message. Read-only but for the owner's own
	// read mark on the inbox, which clears the Board badge: the owner's
	// acknowledgement, never an agent's.
	handle("GET /console/board", s.auth(gated(features.MessageBoard, s.boardPage)))
	// Board conversations (board_conversations.go, plan dispatcher-hub,
	// DA-T4): their list as JSON (seam board conversations), a conversation's
	// page, and the owner's decisions on it --
	// opening and closing with a passkey over exactly the choices made,
	// denying with the owner's hands. No agent and no paired device decides.
	handle("GET /console/board/conversations", s.auth(gated(features.MessageBoard, s.boardConversationList)))
	handle("GET /console/board/conversations/{id}", s.auth(gated(features.MessageBoard, s.boardConversationPage)))
	post("POST /console/board/conversations/{id}/open/begin", formBodySmall, ownerHands(gated(features.MessageBoard, s.boardConversationOpenBegin)))
	post("POST /console/board/conversations/{id}/open/finish", formBodyPasskey, ownerHands(gated(features.MessageBoard, s.boardConversationOpenFinish)))
	post("POST /console/board/conversations/{id}/close/begin", formBodySmall, ownerHands(gated(features.MessageBoard, s.boardConversationCloseBegin)))
	post("POST /console/board/conversations/{id}/close/finish", formBodyPasskey, ownerHands(gated(features.MessageBoard, s.boardConversationCloseFinish)))
	post("POST /console/board/conversations/{id}/deny", formBodySmall, ownerHands(notThroughDevice(gated(features.MessageBoard, s.boardConversationDeny))))
	handle("GET /console/labs", s.auth(gated(features.Research, s.labsList)))
	handle("GET /console/labs/{name...}", s.auth(gated(features.Research, s.labDetail)))
	handle("GET /console/trials", s.auth(gated(features.Research, s.trialsList)))
	handle("GET /console/trials/{id}", s.auth(gated(features.Research, s.trialDetail)))
	handle("GET /console/projects", s.auth(s.projectsList))
	handle("GET /console/projects/{slug}", s.auth(s.projectDetail))
	post("POST /console/projects/{slug}/isolation", formBodySmall, s.projectIsolationSet)
	handle("GET /console/context", s.auth(s.contextView))
	handle("GET /console/relations", s.auth(s.relationsRedirect))
	handle("GET /console/gardener", s.auth(s.gardenerPage))
	handle("GET /console/gardener/{id}", s.auth(s.gardenerDetail))
	handle("GET /console/gardener/decisions", s.auth(s.gardenerDecisions))
	// The Gardener's decisions are the owner's own while the owner keeps
	// agents from applying (gardener.agents_may_apply off, effective per
	// request; settings_gardener.go): an agent's process on the socket and a
	// paired device are then refused (ownerHandsIf), and the owner's browser,
	// terminal and bearer key are not. Running a pass decides nothing an
	// agent chose (it applies by itself only the kinds the owner named in
	// gardener.auto_apply), so it stays open.
	post("POST /console/gardener/group/dismiss", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerGroupDismiss))
	post("POST /console/gardener/group/apply", formBodyStandard, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerGroupApply))
	post("POST /console/gardener/plan/{slug}/apply", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerApplyPlan))
	post("POST /console/gardener/{id}/apply", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerApply))
	post("POST /console/gardener/{id}/dismiss", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerDismiss))
	post("POST /console/gardener/{id}/hide", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerHide))
	post("POST /console/gardener/{id}/unhide", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerUnhide))
	post("POST /console/gardener/{id}/retarget", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerRetarget))
	post("POST /console/gardener/{id}/swap", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerSwap))
	post("POST /console/gardener/{id}/undo", formBodySmall, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerUndo))
	post("POST /console/gardener/run", formBodySmall, s.gardenerRun)
	handle("GET /console/access", s.auth(s.accessList))
	handle("GET /console/access/{id}", s.auth(s.accessOne))
	post("POST /console/access/request", formBodySmall, s.accessRequest)
	post("POST /console/access/{id}/withdraw", formBodySmall, s.accessWithdraw)
	// A paired device carries agents, never the owner's hands (unlock.go,
	// refusedFromDevice), but for a relay's caller judged the owner's own
	// hands there (relayOwnerHands, R-D3): it approves only with the owner's
	// own proof, and never denies. The revokes and Lock again refuse it in
	// ownerDecision.
	post("POST /console/access/{id}/approve", formBodyPasskey, deviceNeedsProof(s.accessApprove))
	post("POST /console/access/{id}/deny", formBodySmall, notThroughDevice(s.accessDeny))
	post("POST /console/access/leases/{id}/revoke", formBodySmall, s.leaseRevoke)
	post("POST /console/access/grants/{id}/revoke", formBodySmall, s.grantRevoke)
	post("POST /console/access/unlocks/{id}/end", formBodySmall, s.unlockEnd)
	handle("GET /console/unlock/{project}", s.auth(s.unlockPage))
	post("POST /console/unlock/{project}/begin", formBodySmall, s.unlockBegin)
	post("POST /console/unlock/{project}/finish", formBodyPasskey, s.unlockFinish)
	post("POST /console/unlock/{project}/terminal", formBodySmall, s.unlockTerminalBegin)
	handle("GET /console/unlock/{project}/terminal", s.auth(s.unlockTerminalStatus))
	handle("GET /console/lock/{project}", s.auth(s.lockPage))
	post("POST /console/lock/{project}/begin", formBodySmall, s.lockBegin)
	post("POST /console/lock/{project}/finish", formBodyPasskey, s.lockFinish)
	// Device pairing (devices.go): the Devices page exists only on a server
	// that serves other computers (Config.Devices); every route is a 404
	// otherwise. A code and a revocation are the owner's own decisions, never a
	// paired device's but for the owner's own hands through a relay
	// (ownerHands); an approval is a passkey ceremony in a browser.
	handle("GET /console/devices", s.auth(s.devicesPage))
	post("POST /console/devices/code", formBodySmall, ownerHands(s.devicesCode))
	post("POST /console/devices/{id}/approve/begin", formBodySmall, s.devicesApproveBegin)
	post("POST /console/devices/{id}/approve/finish", formBodyPasskey, s.devicesApproveFinish)
	post("POST /console/devices/{id}/revoke", formBodySmall, ownerHands(s.devicesRevoke))
	handle("GET /console/approvers", s.auth(s.approversPage))
	// A passkey is enrolled from a browser, never through a paired device; the
	// Touch ID helper on a client computer enrolls through its relay, proven
	// by a code minted on the server and its key's signature.
	post("POST /console/approvers/passkey/begin", formBodySmall, notThroughDevice(s.approversBegin))
	post("POST /console/approvers/passkey/finish", formBodyPasskey, notThroughDevice(s.approversFinish))
	post("POST /console/approvers/passkey/confirm", formBodySmall, notThroughDevice(s.approversConfirm))
	post("POST /console/approvers/touchid/enroll", formBodySmall, s.approversTouchIDEnroll)
	// Warrants (warrants.go), under peer_auth and behind their optional
	// feature: every route is the owner's alone (warrantRoute refuses an
	// agent's process and a paired device); a passkey signs in a browser.
	handle("GET /console/warrants", s.auth(gated(features.Warrants, s.warrantRoute(s.warrantsQueue))))
	handle("GET /console/warrants/{id}", s.auth(gated(features.Warrants, s.warrantRoute(s.warrantPage))))
	handle("GET /console/warrants/{id}/bytes", s.auth(gated(features.Warrants, s.warrantRoute(s.warrantBytes))))
	handle("GET /console/warrants/{id}/recheck", s.auth(gated(features.Warrants, s.warrantRoute(s.warrantRecheckState))))
	post("POST /console/warrants/{id}/recheck", formBodySmall, gated(features.Warrants, s.warrantRoute(s.warrantRecheckAsk)))
	post("POST /console/warrants/batch", formBodyStandard, gated(features.Warrants, s.warrantRoute(s.warrantBatchCreate)))
	post("POST /console/warrants/keys", formBodySmall, gated(features.Warrants, s.warrantRoute(s.warrantKeysExport)))
	post("POST /console/warrants/{id}/passkey/begin", formBodySmall, gated(features.Warrants, s.warrantRoute(s.warrantPasskeyBegin)))
	post("POST /console/warrants/{id}/passkey/finish", formBodyPasskey, gated(features.Warrants, s.warrantRoute(s.warrantPasskeyFinish)))
	post("POST /console/warrants/{id}/sshsig", formBodyStandard, gated(features.Warrants, s.warrantRoute(s.warrantSSHSig)))
	post("POST /console/warrants/{id}/decline", formBodySmall, gated(features.Warrants, s.warrantRoute(s.warrantDecline)))
	post("POST /console/warrants/{id}/revoke", formBodySmall, gated(features.Warrants, s.warrantRoute(s.warrantRevoke)))
	// The queue itself is also the restricted accounts' proposals queue, so
	// heldGate serves it while either reason holds; the rest is screening's.
	handle("GET /console/held", s.auth(s.heldGate(s.heldPage)))
	handle("GET /console/held/{id}", s.auth(s.heldGate(s.heldOne)))
	post("POST /console/held/{id}/release", formBodySmall, ownerHands(s.heldGate(s.heldRelease)))
	post("POST /console/held/{id}/discard", formBodySmall, ownerHands(s.heldGate(s.heldDiscard)))
	post("POST /console/held/sessions/{id}/clear", formBodySmall, ownerHands(gated(features.Screening, s.heldUntaint)))
	post("POST /console/held/lockdown", formBodySmall, ownerHands(gated(features.Screening, s.heldLockdown)))
	post("POST /console/held/review", formBodySmall, gated(features.Screening, s.heldReview))
	post("POST /console/held/corpus/safe", formBodySmall, ownerHands(gated(features.Screening, s.heldMarkSafe)))
	post("POST /console/held/corpus/accept", formBodySmall, ownerHands(gated(features.Screening, s.heldAcceptDrift)))
	// Confirm this content, on a memory's own page (toolrules.go): an owner
	// confirmation like Mark safe's, so it is screening's, and the owner's own.
	post("POST /console/held/memories/{id}/confirm", formBodySmall, ownerHands(gated(features.Screening, s.memoryConfirm)))
	post("POST /console/favorites/{kind}/{id}", formBodySmall, s.favoriteToggle)
	handle("GET /console/settings", s.auth(s.settings))
	post("POST /console/settings/briefing", formBodyStandard, s.settingsBriefingSave)
	post("POST /console/settings/briefing/reset", formBodySmall, s.settingsBriefingReset)
	// The preview is a read that POSTs only to carry the unsaved form; it
	// writes nothing (briefing_preview.go).
	handle("GET /console/settings/briefing/preview", s.auth(s.settingsBriefingPreview))
	post("POST /console/settings/briefing/preview", formBodyStandard, s.settingsBriefingPreview)
	post("POST /console/settings/utility", formBodySmall, s.settingsUtilityForce)
	post("POST /console/settings/embeddings/mode", formBodySmall, s.settingsEmbeddingsMode)
	post("POST /console/settings/embeddings/reembed", formBodySmall, s.settingsEmbeddingsReembed)
	// The Families screen (families.go): every family, open and fenced. An
	// open family is saved and deleted from its dialogs (families_open.go;
	// a new family at a fenced level answers with its fence's preview). A
	// fenced family shows while family fences are on, or read-only while one
	// still holds with them off; a change to it is previewed, then applied
	// with the preview's hash. A release refuses an agent's process and, under
	// peer_auth, takes the owner's passkey; a pure tightening takes a confirm
	// (families.go says who may give it).
	handle("GET /console/families", s.auth(s.familiesPage))
	handle("GET /console/families/{name}", s.auth(s.familyPage))
	handle("GET /console/families/{name}/change", s.auth(s.familiesShown(s.familyChangePreview)))
	post("POST /console/families/save", formBodyFamily, s.familySave)
	post("POST /console/families/delete", formBodySmall, s.familyDelete)
	post("POST /console/families/{name}/change", formBodyFamily, s.familiesWritable(s.familyChangeApply))
	post("POST /console/families/{name}/change/begin", formBodyFamily, ownerHands(s.familiesWritable(s.familyChangeBegin)))
	post("POST /console/families/{name}/change/finish", formBodyFamily, ownerHands(s.familiesWritable(s.familyChangeFinish)))
	post("POST /console/settings/level", formBodySmall, s.settingsLevelSave)
	post("POST /console/settings/level/reset", formBodySmall, s.settingsLevelReset)
	post("POST /console/settings/level/welcome", formBodySmall, s.settingsLevelWelcome)
	// The sidebar's "by Arctop" line, like the level, is presentation only.
	post("POST /console/settings/byline", formBodySmall, s.settingsBylineSave)
	post("POST /console/settings/features", formBodySmall, ownerHands(s.settingsFeaturesSave))
	post("POST /console/settings/features/reset", formBodySmall, ownerHands(s.settingsFeaturesReset))
	// Settings > Updates: turning update checks or automatic updates off keeps
	// an install on an old release, so that direction is the owner's own
	// decision (ownerHandsIf) -- a reset too, where it would turn checks off.
	// Turning either on stays open to any caller (settings_updates.go).
	post("POST /console/settings/updates", formBodySmall, ownerHandsIf(switchedOff("check"), s.settingsUpdatesSave))
	post("POST /console/settings/updates/reset", formBodySmall, ownerHandsIf(s.updatesResetTurnsOff, s.settingsUpdatesReset))
	post("POST /console/settings/updates/check", formBodySmall, s.settingsUpdatesCheck)
	post("POST /console/settings/updates/auto", formBodySmall, ownerHandsIf(switchedOff("auto"), s.settingsUpdatesAuto))
	post("POST /console/settings/updates/apply", formBodySmall, s.settingsUpdatesApply)
	post("POST /console/settings/updates/resume", formBodySmall, s.settingsUpdatesResume)
	// Settings > Gardener: both switches change what may
	// alter agents' knowledge without the owner's review, so every direction
	// is the owner's own decision (settings_gardener.go).
	post("POST /console/settings/gardener", formBodySmall, ownerHands(s.settingsGardenerSave))
	post("POST /console/settings/gardener/reset", formBodySmall, ownerHands(s.settingsGardenerReset))
	// Settings > Backups: every route is the owner's own decision, the folder
	// field's live check included. Under peer_auth with a project locked, a
	// restore needs a passkey ceremony (/restore/begin, a browser's only).
	handle("GET /console/settings/backups/folder", s.auth(ownerHands(s.settingsBackupsFolder)))
	post("POST /console/settings/backups", formBodySmall, ownerHands(s.settingsBackupsSave))
	post("POST /console/settings/backups/reset", formBodySmall, ownerHands(s.settingsBackupsReset))
	post("POST /console/settings/backups/now", formBodySmall, ownerHands(s.settingsBackupsNow))
	post("POST /console/settings/backups/delete", formBodySmall, ownerHands(s.settingsBackupsDelete))
	post("POST /console/settings/backups/restore/begin", formBodySmall, ownerHands(s.settingsBackupsRestoreBegin))
	post("POST /console/settings/backups/restore", formBodyPasskey, ownerHands(s.settingsBackupsRestore))
	post("POST /console/settings/backups/restore/cancel", formBodySmall, ownerHands(s.settingsBackupsRestoreCancel))
	post("POST /console/settings/backups/restore/dismiss", formBodySmall, ownerHands(s.settingsBackupsRestoreDismiss))
	handle("GET /console/events", s.auth(s.sse))
	handle("GET /console/events/{id}", s.auth(s.eventDetail))
	// Anything under /console/ no route above claims: the styled 404 inside the
	// console chrome, never Go's bare plaintext page. Authenticated first, so an
	// unknown path cannot render the sidebar's counts to a stranger.
	handle("GET /console/", s.auth(s.unknownPage))
}

// writeDB is the handle console writes go to (Config.WriteDB).
func (s *Service) writeDB() *sql.DB {
	if s.cfg.WriteDB != nil {
		return s.cfg.WriteDB
	}
	return s.cfg.DB
}

// parseForm is the structural body boundary for every console POST. Auth wraps
// it on protected routes, so an invalid credential is rejected before any body
// is consumed. The console's own forms and CLI both use URL encoding; a present
// body with another or malformed media type is an error, never an empty form.
func (s *Service) parseForm(maxBytes int64, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		if r.ContentLength > maxBytes {
			s.formError(w, r, http.StatusRequestEntityTooLarge, "form body exceeds the allowed size")
			return
		}
		if r.ContentLength != 0 {
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/x-www-form-urlencoded" {
				s.formError(w, r, http.StatusBadRequest, "form body must use application/x-www-form-urlencoded")
				return
			}
		}
		if err := r.ParseForm(); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				s.formError(w, r, http.StatusRequestEntityTooLarge, "form body exceeds the allowed size")
				return
			}
			s.formError(w, r, http.StatusBadRequest, "could not parse form body")
			return
		}
		next(w, r)
	}
}

func (s *Service) formError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	http.Error(w, msg, status)
}

// ---------------------------------------------------------------------------
// Auth
// ---------------------------------------------------------------------------

// auth wraps a handler so it runs only for an authenticated request: a valid
// console cookie (browser) or the static bearer key (CLI). Unauthenticated
// browsers are redirected to the login page; JSON callers get a 401.
//
// Cookie-authenticated writes additionally have to prove they came from this
// origin (see sameOriginRequest). The bearer path skips that check: a header
// the caller had to set by hand is not something a browser attaches on its own,
// so it cannot be forged by a page the operator merely visited.
func (s *Service) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// peer_auth: the console is the owner's surface. A restricted account
		// on the socket works through its agents' tools, which carry its reach;
		// the console's pages are built for the owner's.
		if s.refusedNotOwner(w, r) {
			return
		}
		r, cred := s.classified(r)
		switch cred {
		case credBearer:
			serverTimingSignedIn(r)
			next(w, s.withReach(r, cred))
		case credCookie:
			if !safeMethod(r.Method) && !sameOriginRequest(r) {
				s.logger.Warn("console: rejected cross-origin state-changing request",
					"path", r.URL.Path, "origin", r.Header.Get("Origin"),
					"sec_fetch_site", r.Header.Get("Sec-Fetch-Site"))
				http.Error(w, "forbidden: cross-origin request", http.StatusForbidden)
				return
			}
			// A passkey sign-in ends the request when it ends (signin.go).
			var cancel context.CancelFunc
			r, cancel = s.withSignIn(r)
			defer cancel()
			r = s.withReach(r, cred)
			// A hover prefetch the service worker did not sign would be kept
			// and shown as the locked page: refuse it, and the click itself
			// goes through the worker.
			if unprovenUnlock(r.Context()) && prefetchRequest(r) {
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, "not prefetched: this browser's unlock needs its proof", http.StatusServiceUnavailable)
				return
			}
			serverTimingSignedIn(r)
			next(w, r)
		default:
			if s.cfg.SignIn != nil {
				// Passkey sign-in: a prefetch the worker did not sign would keep
				// the redirect to the login page and show it on the click.
				if prefetchRequest(r) {
					w.Header().Set("Cache-Control", "no-store")
					http.Error(w, "not prefetched: this browser's sign-in needs its proof", http.StatusServiceUnavailable)
					return
				}
				if wantsJSON(r) {
					writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized: sign in to the console with a passkey, or send the bearer key"})
					return
				}
			}
			if wantsJSON(r) {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized: bearer key required"})
				return
			}
			http.Redirect(w, r, "/console/login?next="+url.QueryEscape(safeNext(r.URL.RequestURI())), http.StatusSeeOther)
		}
	}
}

// prefetchRequest reports a speculative fetch (the layout's hover prefetch):
// Sec-Purpose names it, and the older Purpose header too.
func prefetchRequest(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Sec-Purpose"), "prefetch") || r.Header.Get("Purpose") == "prefetch"
}

// cookieEquals constant-time-compares the request's console cookie to the token
// derived from key.
func cookieEquals(r *http.Request, key string) bool {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return false
	}
	want := consoleToken(key)
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(want)) == 1
}

// consoleToken derives the cookie value from the static key, so the raw key is
// never stored in the browser's cookie jar.
func consoleToken(key string) string {
	sum := sha256.Sum256([]byte("seamless-console\x00" + key))
	return hex.EncodeToString(sum[:])
}

// bearerEquals reports whether the request presents the owner's key: key,
// the shared one (a constant-time compare), or a paired device's own
// credential the daemon's edge matched (devices.Bearer, the one verifier
// every bearer surface shares).
func bearerEquals(r *http.Request, key string) bool {
	return devices.Bearer(r, key)
}

// safeNext returns a same-origin relative path to redirect to after login, or
// "/console/" if the candidate is absolute/off-site (open-redirect guard).
func safeNext(raw string) string {
	if strings.HasPrefix(raw, "/console/") && !strings.HasPrefix(raw, "/console//") {
		return raw
	}
	return "/console/"
}

func (s *Service) loginForm(w http.ResponseWriter, r *http.Request) {
	// Classified once: under passkey sign-in the page reads the same answer.
	r, cred := s.classified(r)
	if cred != credNone {
		http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	if s.cfg.SignIn != nil {
		s.renderSignIn(w, r, http.StatusOK, "")
		return
	}
	s.renderLogin(w, r, "")
}

func (s *Service) loginSubmit(w http.ResponseWriter, r *http.Request) {
	// Passkey sign-in: the key signs no browser in, whatever it is. A browser
	// that posts it is shown the passkey sign-in, and no cookie is set.
	if s.cfg.SignIn != nil {
		s.renderSignIn(w, r, http.StatusForbidden, "Passkey sign-in is on: the key no longer signs a browser in. Sign in with your passkey.")
		return
	}
	key := s.cfg.APIKey
	given := strings.TrimSpace(r.PostFormValue("key"))
	if key == "" || given == "" || subtle.ConstantTimeCompare([]byte(given), []byte(key)) != 1 {
		s.renderLogin(w, r, "invalid key")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    consoleToken(key),
		Path:     "/console",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   30 * 24 * 3600,
	})
	http.Redirect(w, r, safeNext(r.PostFormValue("next")), http.StatusSeeOther)
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	// The delete carries the same attributes as the set. A browser matches a
	// cookie for replacement on name/domain/path, and sending the expiry
	// without Secure over https is the shape most likely to leave the original
	// in place -- a "logout" that silently kept the session.
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/console",
		HttpOnly: true,
		Secure:   s.cfg.SecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	http.Redirect(w, r, "/console/login", http.StatusSeeOther)
}

type loginData struct {
	Error         string
	Next          string
	ConfigPath    string
	ConfigEditURL template.URL
	HasConfigFile bool

	// The passkey sign-in (console.sign_in: passkey; signin.go). SignIn draws
	// the passkey's card instead of the key's form.
	SignIn bool
	// Checking marks a page drawn for a browser that holds a cookie but sent
	// no proof (a hard reload skips the service worker): the page sets up its
	// key and worker, then asks for Next again, once.
	Checking bool
	// NoPasskey is known that no passkey is enrolled yet; AddURL is the Add a
	// passkey page; Lifetime says how long a sign-in lasts.
	NoPasskey bool
	AddURL    string
	Lifetime  string
	// OnOrigin is whether the page was loaded on a relying party origin, the
	// only places a passkey signs in; Origin is the first of them.
	OnOrigin bool
	Origin   string
}

// loginBase is the login page's data every mode shares.
func (s *Service) loginBase(r *http.Request, errMsg string) loginData {
	configPath := strings.TrimSpace(s.cfg.ConfigPath)
	var configEditURL template.URL
	if configPath != "" {
		_, configEditURL = absAndEditURL("", configPath)
	}
	return loginData{
		Error:         errMsg,
		Next:          safeNext(r.URL.Query().Get("next")),
		ConfigPath:    configPath,
		ConfigEditURL: configEditURL,
		HasConfigFile: configPath != "",
	}
}

// renderLogin renders the standalone login page (no nav chrome).
func (s *Service) renderLogin(w http.ResponseWriter, r *http.Request, errMsg string) {
	data := s.loginBase(r, errMsg)
	tmpl := s.pages["login"]
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(w, "login", data); err != nil {
		s.serverError(w, r, err)
	}
}

// renderSignIn renders the login page under passkey sign-in, at status. It
// names the mode in a header (SignInHeader) and is never stored: what it
// draws depends on the browser's cookie and proof.
func (s *Service) renderSignIn(w http.ResponseWriter, r *http.Request, status int, errMsg string) {
	data := s.loginBase(r, errMsg)
	if r.Method == http.MethodPost {
		data.Next = safeNext(r.PostFormValue("next"))
	}
	s.signInLoginData(r, &data)
	var buf bytes.Buffer
	if err := s.pages["login"].ExecuteTemplate(&buf, "login", data); err != nil {
		s.serverErrorBare(w, r, err)
		return
	}
	w.Header().Set(SignInHeader, config.ConsoleSignInPasskey)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// unknownPage answers a /console/ path that no route claims with the styled
// in-console 404 (sidebar, a search box, and the way back), so a mistyped or
// stale URL never drops the owner on Go's bare "404 page not found".
func (s *Service) unknownPage(w http.ResponseWriter, r *http.Request) {
	s.notFound(w, r, "Nothing lives at "+r.URL.Path+". The link may be mistyped, or what it pointed at has moved.")
}

// ---------------------------------------------------------------------------
// Overview
// ---------------------------------------------------------------------------

// kindCount pairs a memory kind with its active count, for ordered display.
type kindCount struct {
	Kind string
	N    int
}

// liveSessionRow is one chip in the "live now" strip: a live agent (Now's
// card), led by the task it holds with a live claim, else by its project.
type liveSessionRow struct {
	ID      string
	Name    string
	Project string
	// Lead is what the chip leads with: the held task's title, else Project;
	// Held says which.
	Lead string
	Held bool
	Age  string
}

// workMotion is the Overview's Work in motion row, from Now's model
// (nowWork): the plans in progress with the agents holding their steps, the
// loose ends, and what is ready next, each a few rows and its true count.
type workMotion struct {
	Plans     []motionPlan `json:"plans"`
	PlansHeld int          `json:"plansInProgress"`
	Loose     []motionTask `json:"looseEnds"`
	LooseN    int          `json:"looseTotal"`
	Ready     []motionTask `json:"readyNext"`
	ReadyN    int          `json:"readyTotal"`
	Agents    int          `json:"agentsLive"`
	InFlight  int          `json:"tasksInFlight"`
	// NowLinked says whether this request's level offers Now as a link.
	NowLinked bool `json:"-"`
}

// motionPlan is a plan in progress: Now's plan card, its link offered or not.
type motionPlan struct {
	nowPlanVM
	Linked bool `json:"-"`
}

// motionTask is a loose end (with its word) or a ready task.
type motionTask struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Project  string    `json:"project"`
	PlanSlug string    `json:"planSlug,omitempty"`
	Word     *taskWord `json:"word,omitempty"`
	Href     string    `json:"href"`
	Linked   bool      `json:"-"`
}

// motionRows is how many rows each column of Work in motion shows.
const motionRows = 3

// vital is one of the four Overview cards: a headline number with its
// comparison, the denominator that makes it readable, the threshold it is judged
// against, and the shape behind it. Value is pre-rendered ("61%", "1,620") and
// empty means "not measurable yet" -- which renders an em dash and drops the
// chip, band, and sparkline rather than showing a confident zero. Href is the
// screen that explains the number, carrying the active window so the click is a
// drill-down into the same observation, not a navigation away from it; an
// empty-state card keeps its link because the destination states WHY there is
// nothing, which a dead card cannot.
type vital struct {
	Label     string
	Icon      string
	Value     string
	Delta     delta
	Sub       string
	Band      band
	Spark     spark
	Href      string
	HrefTitle string // tooltip naming what the click answers
	// Linked says whether this request's level offers Href as a link: a
	// vital whose screen the sidebar hides is a plain card (linkOffer).
	Linked bool `json:"-"`
}

// overviewData is the pre-computed payload for the overview page.
type overviewData struct {
	Memories         int
	MemByKind        []kindCount
	Notes            int
	SessActive       int // live sessions (core.Session.LiveAsOf: within the idle TTL or holding a live claim), per the board query
	SessTotal        int
	TasksOpen        int
	TasksInProg      int
	TasksDone        int
	Injections       int                 // item-level injection volume in the window
	InjectedTokens   int                 // estimated tokens of injected context in the window (reach's cost side)
	MemoriesSurfaced int                 // distinct active memories surfaced (reach numerator)
	ActiveMemories   int                 // total active memories (reach denominator)
	ReachRate        int                 // MemoriesSurfaced / ActiveMemories, %
	SessionsReached  int                 // distinct sessions that received an injection
	SessInWindow     int                 // sessions updated in the window, as the Sessions screen counts its view (the live ones are SessActive)
	Window           string              // selected retrieval window key ("24h"|"7d"|"30d"|"all")
	WindowLabel      string              // human label for the selected window
	Windows          []windowOption      // the window selector entries
	Trend            []store.TrendBucket // injection trend over the window, for the area chart
	TopInjected      []store.NamedCount
	Pending          int
	Recent           []eventRow
	Coverage         int                    // % of in-window sessions that retained knowledge
	Covered          int                    // in-window sessions with >=1 durable artifact
	CovTotal         int                    // in-window sessions (coverage denominator)
	CoverageRows     []coverageRow          // per-channel breakdown (findings/memories/notes/trials), in-window
	CoverageTrend    []store.CoverageBucket // windowed coverage-rate trend (nil = no in-window sessions)
	Projects         []projectGlanceRow     // top projects by recent activity ("projects at a glance")
	Mishaps          []mishapRow            // latest agent-reported mishaps (recurrence review rail)

	// Status-page surfaces: what needs the owner (the needs-you model,
	// needs.go), the work in motion, who is live right now, and the four
	// judged vitals. Each list is empty rather than zero-filled when its bucket
	// is empty, so the template can drop the whole strip.
	Attention []attnCard
	// NeedsTotal is the strip's head: how many things an agent or a plan
	// waits on the owner for, the Blocking cards' counts added up. NeedsTip
	// says what is counted (needsTotal). To tend is never in it.
	NeedsTotal int
	NeedsTip   string      `json:"-"`
	Motion     *workMotion `json:",omitempty"`
	Live       []liveSessionRow
	// LiveTotal is every live agent; LiveMore those the chips leave out.
	LiveTotal   int
	LiveMore    int
	Vitals      []vital
	StaleDays   int // the "going stale" horizon, in days, stated in the card
	StaleUnseen int // active memories with no update, injection, or read within it: Retrieval's stale list

	// Spotlight is the momentum memory-of-the-month rail panel: nil when its
	// read failed (no panel, no JSON key), non-nil with Found false as the
	// honest empty state.
	Spotlight *spotlightData `json:"spotlight,omitempty"`

	// Sky is the knowledge constellation panel (HTML only; nil for JSON callers
	// and for a fleet with no active memories).
	Sky *skyData `json:"-"`

	// Health is the "is it working?" strip (HTML only): at Basic it leads the
	// page; above Basic it closes the vitals as one quiet line.
	Health []healthFact `json:"-"`

	// HealthLead places the health strip at the top (Basic) rather than as the
	// quiet line under the vitals: placement, not a gate -- both levels show it.
	HealthLead bool `json:"-"`

	// VitalsLine is the vitals in one plain sentence or two (HTML only), at
	// the level that shows no vitals (help_vitals.go).
	VitalsLine *vitalsLine `json:"-"`

	// Welcome is the one-time level picker (HTML only), shown until the owner
	// chooses a level or dismisses it; nil once they have.
	Welcome *welcomeCard `json:"-"`

	// CheckinOffer names the screens the check-in's counts may link to at this
	// level (shell.js reads it as data-checkin-offer): memories, sessions,
	// tasks, notes, gardener, mishaps.
	CheckinOffer string `json:"-"`

	// offer answers which links this request's level offers (Links).
	offer linkOffer
}

// Links reports whether the page offers href as a link: a screen the sidebar
// hides at this level is not linked to (linkOffer).
func (d overviewData) Links(href string) bool { return d.offer.offers(href) }

// checkinScreens maps each check-in count (shell.js) to its link.
var checkinScreens = []struct{ key, href string }{
	{"memories", "/console/memories"}, {"sessions", "/console/sessions"}, {"tasks", "/console/tasks"},
	{"notes", "/console/notes"}, {"gardener", "/console/gardener"}, {"mishaps", mishapsPath},
}

// checkinOffer lists the check-in counts whose link offer allows.
func checkinOffer(offer linkOffer) string {
	var keys []string
	for _, c := range checkinScreens {
		if offer.offers(c.href) {
			keys = append(keys, c.key)
		}
	}
	return strings.Join(keys, " ")
}

// welcomeCard is the Home welcome card: the first-run level choice, made
// non-blocking on purpose -- a newcomer cannot judge a level before seeing
// anything, and a wrong pick costs one click.
type welcomeCard struct {
	// Seeded marks an upgraded installation (the migration chose advanced):
	// the card announces the picker rather than asking a newcomer.
	Seeded bool
	Cards  []levelCard
	// OfferScreening offers write screening beside the level choice, as an
	// unchecked box, while the feature is off. It is a feature toggle, never
	// part of a level: levels change what the owner sees, screening changes
	// what agents receive. Ticked, whichever button sends the card turns it
	// on through the same store call and event as Settings -> Features.
	OfferScreening bool
	// ScreeningField is the checkbox's form field (feature_screening).
	ScreeningField string

	// OfferMessageBoard offers the message board (board_post, board_read,
	// board_channel, seam board) the same way, while the feature is off: it
	// too changes what agents receive and can do, not what the owner sees.
	// MessageBoardField is its checkbox's form field (feature_message_board).
	OfferMessageBoard bool
	MessageBoardField string

	// OfferToolRules offers tool-time rules the same way, while they are
	// off: they too change what agents receive (a Bash command's rule), and
	// take effect once seamlessd install-hooks adds their hook.
	OfferToolRules bool
	// ToolRulesField is that checkbox's form field (feature_tool_rules).
	ToolRulesField string

	// OfferFamilyFences offers family fences the same way, while they are
	// off: they change what agents can reach (a fenced family, and the
	// restricted accounts' family-shaped reach), never what the owner sees.
	// FamilyFencesField is its checkbox's form field (feature_family_fences).
	OfferFamilyFences bool
	FamilyFencesField string

	// OfferWarrants offers warrants the same way, while they are off on a
	// daemon whose peer_auth is on: they change what agents can ask for (an
	// action an executor outside Seamless runs once you sign it). Without
	// peer_auth the box would turn on nothing, so it is not offered; Settings
	// -> Features still lists the feature and says why. WarrantsField is its
	// checkbox's form field (feature_warrants).
	OfferWarrants bool
	WarrantsField string
}

// spotlightData is the memory-of-the-month panel payload: the winner (when
// one qualifies) and a pre-composed counts line backing the claim up.
type spotlightData struct {
	Found  bool                  `json:"found"`
	Memory store.SpotlightMemory `json:"memory"`
	Line   string                `json:"line,omitempty"` // "7 reads · 3 sessions · last 30 days"
}

// spotlightWindowDays is the fixed memory-of-the-month window. It deliberately
// ignores the Overview's ?w= selector: "of the month" is a claim about one
// stated window, not whichever the owner happens to be viewing.
const spotlightWindowDays = 30

// mishapRow is one entry in the overview's recurrence-review rail: an
// agent.mishap event reduced to what triage needs -- what happened, where, and
// which agent reported it (harness + model + session), so a report traces back
// to the exact task through its session.
type mishapRow struct {
	ID          string
	When        time.Time
	Project     string
	SessionID   string
	Harness     string // client discriminator (claude-code|codex), for the agent pill
	Model       string // model powering the reporting session, verbatim
	Type        string // the type the report named (core.MishapTypes), "" for none
	Description string
}

// projectGlanceRow is one row of the overview's "projects at a glance" table: a
// project's strict per-slug health (reach %, sessions, open tasks, memories,
// last-active) from the same batched query the board uses, so a row reconciles
// with the board exactly.
type projectGlanceRow struct {
	Slug       string
	Live       int
	Sessions   int
	OpenTasks  int
	Memories   int
	ReachRate  int
	HasReach   bool
	LastActive time.Time
}

// windowOption is one entry in the retrieval-health window selector: a stable key
// (the ?w= value), its display label, and whether it is the active selection.
type windowOption struct {
	Key    string
	Label  string
	Active bool
	// Wider marks the options past the active one: the choices a "nothing
	// older is shown" strip offers when a windowed list looks thin.
	Wider bool
}

// windowLabels maps a retrieval window key to its selector label. Every window
// selector in the console speaks this one vocabulary (Search adds "1y"); prose
// that names a window uses the store's lowercase RetrievalWindow.Label instead.
var windowLabels = map[string]string{"24h": "24h", "7d": "7d", "30d": "30d", "all": "All time"}

// windowOptions builds the ordered selector entries, flagging the active key.
func windowOptions(active string) []windowOption {
	out := make([]windowOption, 0, len(store.RetrievalWindowKeys))
	past := false
	for _, k := range store.RetrievalWindowKeys {
		out = append(out, windowOption{Key: k, Label: windowLabels[k], Active: k == active, Wider: past})
		if k == active {
			past = true
		}
	}
	return out
}

// coverageRow is one retention channel in the overview's "retained via"
// breakdown: how many sessions left this kind of artifact, and its share of all
// sessions (channels overlap, so the shares need not sum to 100%). Color is a
// server-controlled CSS token, safe to inline into the bar.
type coverageRow struct {
	Label string
	Count int
	Pct   int
	Color string
}

// coverageRows projects a SessionCoverage roll-up into the ordered channel rows
// the overview renders, each bar sized as its share of all sessions. The Trials
// channel is a research surface: it is dropped while that feature is off rather
// than reported as a flat 0%, which would read as a retention failure instead of
// a channel the owner switched off.
func coverageRows(c store.SessionCoverage, research bool) []coverageRow {
	rows := []coverageRow{
		{"Findings", c.Findings, percent(c.Findings, c.Total), "var(--brand)"},
		{"Memories", c.Memories, percent(c.Memories, c.Total), "var(--ok)"},
		{"Notes", c.Notes, percent(c.Notes, c.Total), "var(--pop)"},
	}
	if research {
		rows = append(rows, coverageRow{"Trials", c.Trials, percent(c.Trials, c.Total), "var(--warn)"})
	}
	return rows
}

func (s *Service) overview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var since *sinceView
	if !wantsJSON(r) {
		since = s.sinceShown(ctx) // before anything the page shows is read
	}
	// Freshen retrieval stats so the numbers match the live event log.
	s.freshRetrievalStats(ctx)
	// Only the counts: the summary's event-log aggregates (the all-time
	// funnel above all) appear nowhere on this page, which re-renders on
	// every live event.
	sum, err := store.GetUsageCounts(ctx, s.db(ctx))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	recent, err := s.recentEvents(ctx, 6)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	mishaps, err := s.recentMishaps(ctx, 6)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := time.Now()
	win := store.ResolveRetrievalWindow(r.URL.Query().Get("w"), now)
	// The Basic Home carries nothing analytic: the vitals, the window, the
	// workspaces table, and the rail are Standard screens' furniture. Their
	// queries run only when something will show them -- but a JSON caller always
	// gets the complete answer, whatever the level (hidden, not different).
	lvlState := s.consoleLevel(ctx)
	lvl := lvlState.Level
	analytics := wantsJSON(r) || lvl >= levelStandard
	var (
		report   store.RetrievalReport
		cov      store.SessionCoverage
		covTrend []store.CoverageBucket
		inWindow int
		board    []store.ProjectBoardRow
	)
	if analytics {
		if report, err = store.BuildRetrievalReport(ctx, s.db(ctx), win, 5); err != nil {
			s.serverError(w, r, err)
			return
		}
		if cov, err = store.GetSessionCoverage(ctx, s.db(ctx), win.Since); err != nil {
			s.serverError(w, r, err)
			return
		}
		// The window's sessions as the Sessions screen counts them (active:
		// updated in the window), which the header names and links to and
		// Sessions reached is a part of.
		if inWindow, err = store.CountSessionsWhere(ctx, s.db(ctx), store.SessionFilter{Since: win.Since}); err != nil {
			s.serverError(w, r, err)
			return
		}
		if covTrend, err = store.SessionCoverageBuckets(ctx, s.db(ctx), win, now); err != nil {
			s.serverError(w, r, err)
			return
		}
		// "Projects at a glance": the top projects by recent activity, from the
		// same batched board query -- strict per-slug counts, so these rows equal
		// the board's rows exactly. The global ("") scope is not a project row.
		if board, err = store.ProjectsWithCounts(ctx, s.db(ctx), win, now, s.cfg.SessionIdleTTL); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	// Live sessions across every scope (global "" included), TTL-aware via the
	// board query, so the headline matches the Sessions screen instead of the raw
	// active status count an idle session inflates until the reaper runs.
	liveSessions := 0
	glance := make([]projectGlanceRow, 0, len(board))
	for _, b := range board {
		liveSessions += b.LiveSessions
		if b.Project == "" {
			continue
		}
		glance = append(glance, projectGlanceRow{
			Slug: b.Project, Live: b.LiveSessions, Sessions: b.Sessions,
			OpenTasks: b.OpenTasks, Memories: b.Memories,
			ReachRate: b.ReachRate, HasReach: b.Active > 0, LastActive: b.LastActive,
		})
	}
	sort.SliceStable(glance, func(i, j int) bool {
		if !glance[i].LastActive.Equal(glance[j].LastActive) {
			return glance[i].LastActive.After(glance[j].LastActive)
		}
		return glance[i].Slug < glance[j].Slug
	})
	if len(glance) > 8 {
		glance = glance[:8]
	}

	var (
		prior    store.WindowVitals
		hasPrior bool
	)
	if analytics {
		prior, hasPrior = s.priorVitals(ctx, win, now)
	}
	// The one staleness set (Service.staleDays): exactly the rows Retrieval lists.
	staleDays := s.staleDays()
	staleUnseen, err := store.CountStaleMemories(ctx, s.db(ctx), staleCutoff(now, staleDays))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	pending := sumValues(sum.GardenerPending)
	// The work in motion: Now's own model, read once for the needs strip's
	// claims, the Work in motion row and the live strip.
	work, err := s.nowWork(ctx, now.UTC(), "")
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	offer := s.linkOfferFor(ctx)
	live, liveMore := liveChips(work, liveChipsShown)

	data := overviewData{
		Trend:            report.Trend,
		CoverageTrend:    covTrend,
		Memories:         sum.Memories.Active,
		MemByKind:        orderKinds(sum.Memories.ByKind),
		Notes:            sum.Notes,
		SessActive:       liveSessions,
		SessTotal:        sumValues(sum.Sessions),
		TasksOpen:        sum.Tasks[string(core.TaskOpen)],
		TasksInProg:      sum.Tasks[string(core.TaskInProgress)],
		TasksDone:        sum.Tasks[string(core.TaskDone)],
		Injections:       report.Injected,
		InjectedTokens:   report.InjectedTokens,
		MemoriesSurfaced: report.MemoriesSurfaced,
		ActiveMemories:   report.ActiveMemories,
		ReachRate:        report.ReachRate,
		SessionsReached:  report.SessionsReached,
		SessInWindow:     inWindow,
		Window:           win.Key,
		WindowLabel:      win.Label,
		Windows:          windowOptions(win.Key),
		TopInjected:      sum.Retrieval.TopInjected,
		Pending:          pending,
		Recent:           recent,
		Coverage:         percent(cov.Covered, cov.Total),
		Covered:          cov.Covered,
		CovTotal:         cov.Total,
		CoverageRows:     coverageRows(cov, features.Enabled(s.effectiveFeatures(ctx), features.Research)),
		Projects:         glance,
		Mishaps:          mishaps,
		Live:             live,
		LiveTotal:        len(work.Agents),
		LiveMore:         liveMore,
		StaleDays:        staleDays,
		StaleUnseen:      staleUnseen,
		offer:            offer,
	}
	data.Attention = s.needsFor(ctx, needsInput{
		now: now, next: overviewNext(r), work: work, pending: pending,
		staleUnseen: staleUnseen, staleDays: staleDays, offer: offer,
	})
	data.NeedsTotal, data.NeedsTip = needsTotal(data.Attention)
	data.Motion = motionOf(work, offer)
	if analytics {
		data.Vitals = overviewVitals(data, report, covTrend, prior, hasPrior, win)
		for i := range data.Vitals {
			data.Vitals[i].Linked = offer.offers(data.Vitals[i].Href)
		}
		data.Spotlight = s.memorySpotlight(ctx, now)
	}
	data.Sky = s.knowledgeSky(ctx, now, r, offer)
	if !wantsJSON(r) {
		data.CheckinOffer = checkinOffer(offer)
		data.Health = s.healthFacts(ctx)
		data.HealthLead = lvl < levelStandard
		if data.HealthLead {
			data.VitalsLine = s.vitalsLineFor(ctx, now)
		}
		if !lvlState.Welcomed {
			feats := s.effectiveFeatures(ctx)
			data.Welcome = &welcomeCard{
				Seeded: lvlState.Source == store.ConsoleLevelSeeded,
				Cards:  levelCards(feats, lvl),
				// Offered only while it is off and a screening service is wired:
				// a box that could turn on nothing would be a fake control.
				OfferScreening: !features.Enabled(feats, features.Screening) && s.cfg.Screening != nil,
				ScreeningField: featureField(features.Screening),

				// The message board: nothing to wire, so offered whenever it
				// is off.
				OfferMessageBoard: !features.Enabled(feats, features.MessageBoard),
				MessageBoardField: featureField(features.MessageBoard),

				OfferToolRules: !features.Enabled(feats, features.ToolRules),
				ToolRulesField: featureField(features.ToolRules),

				// Family fences: nothing to wire either. A fence that exists
				// holds whether or not they are on, so the box offers only the
				// surfaces that make and change one.
				OfferFamilyFences: !features.Enabled(feats, features.FamilyFences),
				FamilyFencesField: featureField(features.FamilyFences),

				// Warrants: only where the warrants service is wired (peer_auth
				// on), like screening's box -- one that could turn on nothing
				// would be a fake control.
				OfferWarrants: !features.Enabled(feats, features.Warrants) && s.cfg.Warrants != nil,
				WarrantsField: featureField(features.Warrants),
			}
		}
	}
	s.render(w, r, "overview", pageData{Title: "Overview", Active: "overview", Data: data, Since: since})
}

// knowledgeSky builds the Overview's constellation. It is decoration over data
// the page already states elsewhere, so a failed read degrades to no sky (with
// a warning) rather than failing the whole status page. JSON callers never pay
// for it: the panel is HTML-only. A live or in-place fetch from a page that
// already holds a chart gets only what changed since (sky_live.go).
//
// A scope's link opens its project, a Standard screen: below that level the
// readout names the scope without a link (linkOffer).
func (s *Service) knowledgeSky(ctx context.Context, now time.Time, r *http.Request, offer linkOffer) *skyData {
	if wantsJSON(r) {
		return nil
	}
	mems, err := store.AllMemoriesIncludingInvalid(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: knowledge sky: memories", "error", err)
		return nil
	}
	stats, err := store.AllRetrievalStats(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: knowledge sky: retrieval stats", "error", err)
		return nil
	}
	sky := buildSky(mems, stats, now, s.staleDays())
	if sky != nil {
		for i := range sky.Scopes {
			if sky.Scopes[i].Href != "" && !offer.offers(sky.Scopes[i].Href) {
				sky.Scopes[i].Href = ""
			}
		}
	}
	// The ledger is shared by every request. A chart drawn under a lease or a
	// console unlock holds a locked project's stars, and a delta from it names
	// the ones that left -- so it is neither remembered nor diffed against:
	// such a page gets the whole chart each time.
	if sky != nil && !broadened(ctx) {
		s.sky.answer(sky, heldSky(r))
	}
	return sky
}

// memorySpotlight assembles the momentum memory-of-the-month panel: the
// honest empty state when no active memory earned query-gated utility in the
// window, and failure-soft -- a store error costs the panel (nil), never the
// page.
func (s *Service) memorySpotlight(ctx context.Context, now time.Time) *spotlightData {
	mem, found, err := store.MemorySpotlight(ctx, s.db(ctx), now.AddDate(0, 0, -spotlightWindowDays), now)
	if err != nil {
		s.logger.Warn("console: memory spotlight", "error", err)
		return nil
	}
	sp := &spotlightData{Found: found, Memory: mem}
	if found {
		sp.Line = fmt.Sprintf("%s · %s · last %d days",
			plural(mem.Reads, "read", "reads"),
			plural(mem.Readers, "session", "sessions"), spotlightWindowDays)
	}
	return sp
}

// overviewVitals assembles the four judged cards. Each one answers a different
// question -- is knowledge reaching the work, is the work leaving knowledge
// behind, how much context is moving, and how far it spreads -- and each renders
// an em dash with no chip, band, or sparkline when its denominator is still
// empty, because a fresh install has no reach to report rather than 0% reach.
func overviewVitals(d overviewData, report store.RetrievalReport, covTrend []store.CoverageBucket,
	prior store.WindowVitals, hasPrior bool, win store.RetrievalWindow,
) []vital {
	note := noteBand(priorLabel(win, hasPrior))

	// Each card links to the screen that explains its number, carrying the
	// active window: three into Retrieval (whose hero and delivery funnel ARE
	// these numbers over the same report), and continuity into the Sessions
	// list filtered to the sessions that retained nothing -- the write-side
	// question Retrieval deliberately does not answer.
	reach := vital{Label: "Memory reach", Icon: "gauge", Sub: "no active memories to reach yet",
		Href: "/console/retrieval?w=" + win.Key, HrefTitle: "Reach detail in Retrieval"}
	if d.ActiveMemories > 0 {
		reach.Value = strconv.Itoa(d.ReachRate) + "%"
		reach.Delta = pointDelta(d.ReachRate, prior.ReachRate, hasPrior, riseGood)
		reach.Sub = fmt.Sprintf("%d of %d active memories reached an agent", d.MemoriesSurfaced, d.ActiveMemories)
		reach.Band = floorBand(d.ReachRate, reachTargetPct, true)
		reach.Spark = spark{Points: report.SurfacedTrend, Label: "Distinct memories that reached an agent per period"}
	}

	continuity := vital{Label: "Knowledge kept", Icon: "brain", Sub: "no session started in this window",
		Href: "/console/sessions?w=" + win.Key + "&retained=no", HrefTitle: "Sessions that kept nothing"}
	if d.CovTotal > 0 {
		continuity.Value = strconv.Itoa(d.Coverage) + "%"
		continuity.Delta = pointDelta(d.Coverage, prior.Coverage, hasPrior && prior.CovTotal > 0, riseGood)
		continuity.Sub = fmt.Sprintf("%d of the %s started kept knowledge", d.Covered, plural(d.CovTotal, "session", "sessions"))
		continuity.Band = floorBand(d.Coverage, continuityTargetPct, true)
		// A rate plots against 100, never against its own peak.
		continuity.Spark = spark{Points: coverageRateSeries(covTrend), Tone: "ok", Max: 100, Label: "Share of sessions that kept knowledge per period"}
	}

	injections := vital{Label: "Times reached", Icon: "arrow-down-to-line", Sub: "no memory reached an agent in this window",
		Href: "/console/retrieval?w=" + win.Key + "#retrieval-delivery-title", HrefTitle: "Delivery path in Retrieval"}
	if d.Injections > 0 {
		injections.Value = compactNum(d.Injections)
		injections.Delta = volumeDelta(d.Injections, prior.Injections, hasPrior, noJudgment)
		injections.Sub = "~" + compactNum(d.InjectedTokens) + " est. tokens reached agents"
		injections.Band = note
		injections.Spark = spark{Points: report.Trend, Label: "Times a memory reached an agent per period"}
	}

	reached := vital{Label: "Sessions reached", Icon: "terminal", Sub: "no memory reached a session yet",
		Href: "/console/retrieval?w=" + win.Key, HrefTitle: "Sessions reached in Retrieval"}
	if d.SessionsReached > 0 {
		reached.Value = compactNum(d.SessionsReached)
		reached.Delta = volumeDelta(d.SessionsReached, prior.SessionsReached, hasPrior, noJudgment)
		// Its denominator is the window's sessions, the header's count
		// (it said "of 3973 recorded", an all-time total beside a window's
		// count). A session reached by an injection is active then, so the
		// part never outgrows the whole; if it ever did, no denominator.
		reached.Sub = "got at least one memory"
		if d.SessInWindow >= d.SessionsReached {
			reached.Sub = fmt.Sprintf("of %s got at least one memory", plural(d.SessInWindow, "session in this window", "sessions in this window"))
		}
		reached.Band = note
		reached.Spark = spark{Points: report.SessionTrend, Label: "Distinct sessions reached per period"}
	}

	return []vital{reach, continuity, injections, reached}
}

// coverageRateSeries projects the coverage buckets onto a 0-100 rate series. A
// bucket with no sessions has no rate, and is carried at 0 for the same reason
// coverageTrend does: a quiet stretch is a dip in retention, not a ceiling.
func coverageRateSeries(buckets []store.CoverageBucket) []store.TrendBucket {
	out := make([]store.TrendBucket, 0, len(buckets))
	for _, b := range buckets {
		out = append(out, store.TrendBucket{Label: b.Label, Count: percent(b.Covered, b.Total)})
	}
	return out
}

// liveChipsShown is how many live agents the live strip names.
const liveChipsShown = 6

// liveChips is the live strip: the first limit of Now's agent cards, freshest
// heartbeat first, each led by the task it holds with a live claim, else by
// its project, and how many more are live.
func liveChips(work nowData, limit int) ([]liveSessionRow, int) {
	out := make([]liveSessionRow, 0, min(limit, len(work.Agents)))
	for _, a := range work.Agents {
		if len(out) == limit {
			break
		}
		row := liveSessionRow{ID: a.ID, Name: a.Name, Project: a.Project, Lead: a.Project, Age: ago(a.Beat)}
		if len(a.Claims) > 0 && a.Claims[0].Title != "" {
			row.Lead, row.Held = shownTitle(a.Claims[0].Title), true
		}
		out = append(out, row)
	}
	return out, len(work.Agents) - len(out)
}

// motionOf is the Work in motion row from Now's model: the plans a live claim
// holds a step of, the loose ends, and the ready queue, a few rows each with
// their true counts, every link checked against offer. Nil when nothing is
// in motion: no plan held, no loose end, nothing ready.
func motionOf(work nowData, offer linkOffer) *workMotion {
	m := &workMotion{
		LooseN: len(work.Loose), ReadyN: work.ReadyTotal,
		Agents: len(work.Agents), InFlight: work.InFlight,
		NowLinked: offer.offers("/console/now"),
	}
	for _, p := range work.Plans {
		if len(p.Holders) == 0 {
			continue
		}
		m.PlansHeld++
		if len(m.Plans) < motionRows {
			m.Plans = append(m.Plans, motionPlan{nowPlanVM: p, Linked: offer.offers(p.Href)})
		}
	}
	task := func(id, title, project, plan string) motionTask {
		href := "/console/tasks/" + url.PathEscape(id)
		return motionTask{ID: id, Title: title, Project: project, PlanSlug: plan, Href: href, Linked: offer.offers(href)}
	}
	for _, l := range work.Loose {
		if len(m.Loose) == motionRows {
			break
		}
		t := task(l.ID, l.Title, l.Project, l.PlanSlug)
		word := l.Word
		t.Word = &word
		m.Loose = append(m.Loose, t)
	}
	for _, r := range work.UpNext {
		if len(m.Ready) == motionRows {
			break
		}
		m.Ready = append(m.Ready, task(r.ID, r.Title, r.Project, r.PlanSlug))
	}
	if m.PlansHeld == 0 && m.LooseN == 0 && m.ReadyN == 0 {
		return nil
	}
	return m
}

// orderKinds lists memory kinds in canonical order, dropping absent ones.
func orderKinds(byKind map[string]int) []kindCount {
	var out []kindCount
	for _, k := range core.MemoryKinds {
		if n := byKind[string(k)]; n > 0 {
			out = append(out, kindCount{Kind: string(k), N: n})
		}
	}
	return out
}

func sumValues(m map[string]int) int {
	total := 0
	for _, v := range m {
		total += v
	}
	return total
}

// navCounts fills the sidebar badges (plan:console-ux-pass UX 13,
// plan:console-next H1): the queues an agent or a plan waits on the owner
// for, the two housekeeping sizes (the gardener's proposals, the mishaps to
// review), and the live-agent pulse. No inventory total is a badge; those
// stay on the Overview and in each screen's head.
//
// The queues are counted by internal/ownerneeds, kind by kind, which the
// owner's briefings read too (retrieve's NEEDS YOU line). Each badge counts
// what the Overview's matching needs cards count (needs.go: needBadges names
// each queue's kinds, needTendBadges each housekeeping size's), from the same
// rows and through the same predicates (ownerGateOpen, looseClaim,
// ownerneeds.PlanAwaits, unreviewedMishaps), without building the cards: the
// sidebar is drawn on every page and every live refresh. So the queues add up
// to the Overview's head. The Tasks badge is the sum of four kinds: the gates
// waiting on the owner, the lapsed claims, the claimless starts and, under
// family fences, the proposed tasks.
//
// Every read goes through the request's handle, so a locked project's gates,
// claims, plans, proposals and mishaps are absent from the read itself. A badge whose
// optional feature is off is not read at all. Best-effort one read at a
// time: a read that fails costs its badge, which then draws nothing, never
// the page.
func (s *Service) navCounts(ctx context.Context, feats config.Features) navCounts {
	db := s.db(ctx)
	now := time.Now().UTC()
	var counts navCounts
	read := func(what string, dest *int, count func() (int, error)) {
		n, err := count()
		if err != nil {
			s.logger.Warn("console: nav "+what, "error", err)
			return
		}
		*dest = n
	}
	read("gardener proposals", &counts.Proposals, func() (int, error) { return store.CountPendingProposals(ctx, db) })
	counts.Needs, counts.NextLapse = ownerneeds.Reader{DB: db, Now: now, Failed: func(what string, err error) {
		s.logger.Warn("console: nav "+what, "error", err)
	}}.Count(ctx, s.ownerQueues(feats))
	for kind, badge := range needBadges {
		if dest := counts.queue(badge); dest != nil {
			*dest += counts.Needs[kind]
		}
	}
	// The Mishaps badge counts the reports since the owner last marked them
	// reviewed, through the Overview's mishap item's own read.
	if s.cfg.Events != nil {
		read("mishaps to review", &counts.Mishaps, func() (int, error) {
			n, _, _, err := s.unreviewedMishaps(ctx, db)
			return n, err
		})
	}
	// The Now badge is the live agent count: the sidebar's one pulse.
	ttl := s.cfg.SessionIdleTTL
	if ttl <= 0 {
		ttl = core.SessionIdleTTL
	}
	read("live agents", &counts.Now, func() (int, error) { return store.LiveSessionCount(ctx, db, now.Add(-ttl)) })
	return counts
}

// ownerQueues says which of the owner's queues exist on this console under
// feats (ownerneeds.SourcesFor): a queue whose screen is not offered is not
// read. With write screening off and restricted accounts configured, the held
// queue is their proposals alone, as its screen is (heldModeFor).
func (s *Service) ownerQueues(feats config.Features) ownerneeds.Sources {
	return ownerneeds.SourcesFor(feats, ownerneeds.Daemon{
		Locked: s.cfg.Approvals != nil, Grants: s.cfg.Grants != nil, Requests: s.cfg.IsolationRequests,
		Restricted: s.cfg.RestrictedAccounts, Warrants: s.cfg.Warrants != nil,
	})
}

// ownerGateOpen reports whether t waits on the owner as the Overview's "gates
// wait on you" item counts it (needGateCards): ownerneeds.GateOpen, which the
// owner's briefings count by too.
func ownerGateOpen(t core.Task) bool { return ownerneeds.GateOpen(t) }

// The reasons a task waits on the owner (ownerNeed).
const (
	ownerNeedGate      = ownerneeds.ReasonGate      // a gate on the owner (ownerGateOpen)
	ownerNeedLapsed    = ownerneeds.ReasonLapsed    // a claim whose lease ran out (looseClaim)
	ownerNeedClaimless = ownerneeds.ReasonClaimless // in progress with no claim (looseClaim)
)

// ownerNeed says why t waits on the owner, once (ownerneeds.Reason): the gate
// on the owner first, else its loose claim, else "". The strip
// (needGateCards, needClaims), the Tasks badge (navCounts) and the Tasks
// list's Needs you (taskNeed) all take a task this way, so the head stays the
// queue badges added up.
func ownerNeed(t core.Task, now time.Time) string { return ownerneeds.Reason(t, now) }

// looseClaim names the claim the Overview's claims items count for t
// (needClaims, over Now's loose ends): ownerneeds.LooseClaim. A step in
// progress whose own gate waits on the owner can still name a loose claim
// here, as Now lists it; what counts takes it as the gate alone (ownerNeed).
func looseClaim(t core.Task, now time.Time) string { return ownerneeds.LooseClaim(t, now) }

// navCounts are the sidebar badge numbers. Every one but Labs and Trials is a
// registry badge (screens.go's count maps the names); those two are no
// badge: the Settings feature cards report them (featureDataKept), and
// navCounts leaves them zero.
type navCounts struct {
	Now       int // pulse: live agents right now
	Tasks     int // queue: gates waiting on the owner, lapsed claims and claimless starts
	Proposals int // tend: gardener proposals waiting for review
	Plans     int // queue: captured plans awaiting the owner's approval
	Held      int // queue: writes held for the owner (write screening, or restricted accounts' proposals)
	Access    int // queue: access requests waiting (only while a project is locked or read grants are on)
	Warrants  int // queue: warrants waiting for the owner's signature (only under peer_auth, with the feature on)
	Locks     int // queue: repo lock declarations waiting for the owner
	Mishaps   int // tend: agent-reported mishaps since the owner last marked them reviewed
	Labs      int // the Settings feature card's data line only
	Trials    int // the Settings feature card's data line only

	// Needs is what waits on the owner kind by kind, which the queues above
	// add up (needBadges), and NextLapse when the next live claim's lease
	// runs out: what the event stream tells an open page (sse.go).
	Needs     ownerneeds.Counts
	NextLapse time.Time
}

// queue is the field a queue badge of needBadges counts into, nil for a name
// that has none.
func (n *navCounts) queue(badge string) *int {
	switch badge {
	case "tasks":
		return &n.Tasks
	case "plans":
		return &n.Plans
	case "held":
		return &n.Held
	case "access":
		return &n.Access
	case "warrants":
		return &n.Warrants
	case "locks":
		return &n.Locks
	}
	return nil
}
