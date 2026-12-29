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
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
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
	// Remember keeps the figures that describe the past for a moment, so a
	// page answers with them at once and reads them again behind it
	// (remember.go). serve sets it; without it every page reads anew.
	Remember bool
	// DB serves every console read. Under peer_auth, while projects are locked,
	// it is a filtered read-only handle on which those projects do not exist
	// (store.OpenView), and the writes go to WriteDB.
	DB *sql.DB
	// WriteDB is where console writes go when DB is a read-only filtered
	// handle, or a plain read-only one (ReadsAll); nil means DB itself. A write
	// names its target by id or slug, and the handler reads that target through
	// DB first, so a project hidden from DB cannot be written either.
	WriteDB *sql.DB
	// ReadsAll says DB, though read-only and apart from WriteDB, hides
	// nothing: no project is locked (store.OpenReads).
	ReadsAll bool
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
	// PhonesWhyOff is why phones did not start although Features asks for
	// them; "" when they started, and when nobody asked.
	PhonesWhyOff string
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
	// HookSetup answers, from doctor's own hook checks, which agent clients on
	// this computer have no current Seamless hooks and the command that sets
	// each up. Home's getting-started path asks while no agent has connected.
	// It reads files and runs nothing. Nil says nothing about the hooks: this
	// process cannot tell (tests, tools; under peer_auth the clients belong to
	// accounts whose settings the daemon's does not read).
	HookSetup func() []HookSetup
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
	cfg    Config
	logger *slog.Logger
	// phoneTickets issues and checks the tickets of the decisions paired
	// phones sign (phone_decide.go). Its secret is this process's.
	phoneTickets *approval.PhoneTickets
	// phonePause counts the bad signatures of paired phones, their decisions
	// (phone_decide.go) and their unlocks (phone_reach.go) together.
	phonePause *approval.PhonePause
	pages      map[string]*template.Template
	fragments  map[string]*template.Template // peek-body fragments, keyed by entity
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
	// sky remembers the last few knowledge-sky charts drawn, so a live
	// refresh sends a page only what changed in the chart it holds.
	sky skyLedger
	// memory is what the figures' reads last answered (remember.go).
	memory memory
	// stats gates the retrieval-stats rebuild the analytics screens ask for
	// on every render (freshRetrievalStats).
	stats statsGate
	// signinPages holds the Add a passkey page, a standalone document like
	// the login page (signin.go).
	signinPages *template.Template
	// pingEvery is the live stream's ping interval, 0 for ssePingInterval;
	// tests shorten it.
	pingEvery time.Duration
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
	// The Locks page parses with the layout like every page; it is listed here
	// rather than in pageNames (locks.go). The kit is beside it for the faces
	// of the sessions it names.
	locksPage, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/locks.html",
		"templates/kit_shared.html")
	if err != nil {
		return nil, fmt.Errorf("console: parse locks: %w", err)
	}
	pages["locks"] = locksPage
	// The scope warrant renewal pages likewise (warrant_renewal.go, WR5).
	if err := addWarrantRenewalPages(pages); err != nil {
		return nil, err
	}
	// host is the machine's own name as the OS gives it ("" when it gives
	// none): the sidebar's account row and Settings > Your setup show it.
	host, hostName := "", ""
	if name, herr := os.Hostname(); herr == nil && strings.TrimSpace(name) != "" {
		host = strings.TrimSpace(name)
		hostName = normHost(name)
	}
	phoneTickets, err := approval.NewPhoneTickets(nil)
	if err != nil {
		return nil, fmt.Errorf("console.New: %w", err)
	}
	return &Service{
		phonePause: approval.NewPhonePause(nil),
		cfg:        cfg, logger: logger, pages: pages, fragments: fragments,
		host: host, hostName: hostName, baseLevel: baseLevel, signinPages: signinPages, phoneTickets: phoneTickets,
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
		handle(pattern, s.auth(s.parseForm(maxBytes, s.relayDecisions(followable(s.fromHome(s.aging(h)))))))
	}
	// gated composes into the same helpers, so an optional feature's routes
	// inherit security headers and auth exactly like every other route and can
	// only ever add the feature check on top.
	gated := func(key features.Key, h http.HandlerFunc) http.HandlerFunc { return s.gate(key, h) }

	handle("GET /console/static/console.css", staticFiles.serve)
	handle("GET /console/static/icons.svg", staticFiles.serve)
	// An agent's face (agent_face.go): an image made of the number the path
	// names, beside the static files.
	handle("GET "+facePrefix+"{face}", serveFace)
	handle("GET /console/static/screen-access.css", staticFiles.serve)
	handle("GET /console/static/screen-board.css", staticFiles.serve)
	handle("GET /console/static/screen-diary.css", staticFiles.serve)
	handle("GET /console/static/screen-families.css", staticFiles.serve)
	handle("GET /console/static/screen-library.css", staticFiles.serve)
	handle("GET /console/static/screen-mishaps.css", staticFiles.serve)
	handle("GET /console/static/screen-now.css", staticFiles.serve)
	handle("GET /console/static/screen-privacy.css", staticFiles.serve)
	handle("GET /console/static/screen-projects.css", staticFiles.serve)
	handle("GET /console/static/screen-retrieval.css", staticFiles.serve)
	handle("GET /console/static/screen-review.css", staticFiles.serve)
	handle("GET /console/static/screen-session.css", staticFiles.serve)
	handle("GET /console/static/screen-settings.css", staticFiles.serve)
	handle("GET /console/static/screen-settings-frame.css", staticFiles.serve)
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
	handle("GET /console/static/screen-work.css", staticFiles.serve)
	handle("GET /console/static/screen-sky.css", staticFiles.serve)
	handle("GET /console/static/screen-search.css", staticFiles.serve)
	handle("GET /console/static/screen-agents.css", staticFiles.serve)
	handle("GET /console/static/screen-locks.css", staticFiles.serve)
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
	handle("GET /console/static/page-library.js", staticFiles.serve)
	handle("GET /console/static/page-lock.js", staticFiles.serve)
	handle("GET /console/static/page-login-kit.js", staticFiles.serve)
	handle("GET /console/static/page-login.js", staticFiles.serve)
	handle("GET /console/static/page-no-live-refresh.js", staticFiles.serve)
	handle("GET /console/static/page-now-arcade.js", staticFiles.serve)
	handle("GET /console/static/page-now.js", staticFiles.serve)
	handle("GET /console/static/page-plan-steps.js", staticFiles.serve)
	handle("GET /console/static/page-track.js", staticFiles.serve)
	handle("GET /console/static/page-projectdetail.js", staticFiles.serve)
	handle("GET /console/static/page-projects.js", staticFiles.serve)
	handle("GET /console/static/page-proposals.js", staticFiles.serve)
	handle("GET /console/static/page-session.js", staticFiles.serve)
	handle("GET /console/static/page-settings.js", staticFiles.serve)
	handle("GET /console/static/page-settings-frame.js", staticFiles.serve)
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

	// Home (inbox.go), the console's first screen: what waits on the owner as
	// a deck, decided in place. The queue of all of it is at homeItemsPath,
	// and an item keeps an address of its own under that.
	handle("GET "+homePath+"{$}", s.auth(s.homePage))
	handle("GET "+homeItemsPath, s.auth(s.homeQueuePage))
	handle("GET "+homeItemsPath+"/{id}", s.auth(s.homeItemPage))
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
	handle("GET /console/system", s.auth(s.sectionAddress("system", s.systemPage)))
	handle("GET /console/privacy", s.auth(s.sectionAddress("privacy", s.privacyPage)))
	// The Diary (diary.go), behind its optional feature: one entry per day.
	handle("GET /console/diary", s.auth(gated(features.Diary, s.diaryPage)))
	// The Knowledge sky (sky_page.go): the vitals and the star chart.
	handle("GET "+skyPath, s.auth(s.skyPage))
	handle("GET /console/sessions", s.auth(s.sessionsList))
	handle("GET /console/mishaps", s.auth(s.mishapsPage))
	// Marking the mishaps reviewed clears Home's mishap line: the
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
	handle("GET /console/library", s.auth(s.libraryList))
	post("POST /console/library/decide", formBodyFamily, s.libraryDecide)
	post("POST /console/library/undo", formBodyFamily, s.libraryUndo)
	handle("GET /console/memories", s.auth(s.libraryMoved(libTypeMemories, s.memoriesList)))
	handle("GET /console/memories/{id}", s.auth(s.memoryDetail))
	post("POST /console/memories/{id}/archive", formBodySmall, s.memoryArchive)
	post("POST /console/memories/{id}/restore", formBodySmall, s.memoryRestore)
	handle("GET /console/notes", s.auth(s.libraryMoved(libTypeNotes, s.notesList)))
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
	post("POST /console/gardener/group/dismiss", formBodyStandard, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerGroupDismiss))
	post("POST /console/gardener/group/apply", formBodyStandard, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerGroupApply))
	post("POST /console/gardener/group/undo", formBodyStandard, ownerHandsIf(s.gardenerAgentsBarred, s.gardenerGroupUndo))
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
	handle("GET /console/devices", s.auth(s.sectionAddress("devices", s.devicesPage)))
	post("POST /console/devices/code", formBodySmall, ownerHands(s.devicesCode))
	post("POST /console/devices/{id}/approve/begin", formBodySmall, s.devicesApproveBegin)
	post("POST /console/devices/{id}/approve/finish", formBodyPasskey, s.devicesApproveFinish)
	post("POST /console/devices/{id}/revoke", formBodySmall, ownerHands(s.devicesRevoke))
	handle("GET /console/approvers", s.auth(s.sectionAddress("approvers", s.approversPage)))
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
	handle("GET /console/families", s.auth(s.sectionAddress("families", s.familiesPage)))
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
	post("POST /console/settings/injected-text", formBodySmall, ownerHands(s.settingsInjectedTextSave))
	post("POST /console/settings/injected-text/reset", formBodySmall, ownerHands(s.settingsInjectedTextReset))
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

// filtered reports whether DB hides some projects from this console.
func (s *Service) filtered() bool { return s.cfg.WriteDB != nil && !s.cfg.ReadsAll }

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
// Home if the candidate is absolute/off-site (open-redirect guard).
func safeNext(raw string) string {
	if strings.HasPrefix(raw, "/console/") && !strings.HasPrefix(raw, "/console//") {
		return raw
	}
	return homePath
}

// nextAddress is safeNext for a caller with a default of its own: ok reports
// whether raw names a console page at all. Home's address is also what
// safeNext answers for everything it refuses, so a caller that compared its
// answer with "/console/" took a form posted from Home for a form that named
// no page, and left Home for its own default.
func nextAddress(raw string) (next string, ok bool) {
	raw = strings.TrimSpace(raw)
	next = safeNext(raw)
	return next, next != homePath || raw == homePath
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
	// Here is whether the browser asked for the console on this computer's own
	// loopback address: only there does a terminal beside it run
	// seamlessd console-open. Pairs says the server pairs other computers,
	// whose own keys sign no browser in.
	Here, Pairs bool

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
		Here:          loopbackAddr(r.Host),
		Pairs:         s.cfg.Devices != nil,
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
// Parts several screens share
// ---------------------------------------------------------------------------

// kindCount pairs a memory kind with its active count, for ordered display.
type kindCount struct {
	Kind string
	N    int
}

// mishapRow is one agent-reported mishap in brief: an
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
// plan:console-next H1 and S1): what waits on the owner, on Home's row; the
// two housekeeping sizes (the gardener's proposals, the mishaps to review),
// each on its own screen's; and the live-agent pulse on Agents'. No inventory
// total is a badge; those stay in each screen's head.
//
// What waits is counted by internal/ownerneeds, kind by kind, which the
// owner's briefings read too (retrieve's NEEDS YOU line). It is what Home's
// counted rows are, from the same rows and through the same predicates
// (ownerGateOpen, looseClaim, ownerneeds.PlanAwaits, ConversationAwaits,
// DeviceAwaits), without building them: the sidebar is drawn on every page
// and every live refresh. So Home's badge is Home's head at every level. The
// housekeeping sizes are its two lines' (needTendBadges).
//
// Every read goes through the request's handle, so a locked project's gates,
// claims, plans, proposals and mishaps are absent from the read itself. A
// queue whose optional feature is off is not read at all. Best-effort one
// read at a time: a read that fails costs its count, never the page.
func (s *Service) navCounts(ctx context.Context, feats config.Features) navCounts {
	db := s.db(ctx)
	now := time.Now().UTC()
	var counts navCounts
	read := func(what string, dest *int, count func() (int, error)) {
		n, err := count()
		if err != nil {
			if ctx.Err() == nil { // a request that ended reads no counts (navAhead)
				s.logger.Warn("console: nav "+what, "error", err)
			}
			return
		}
		*dest = n
	}
	read("gardener proposals", &counts.Proposals, func() (int, error) { return store.CountPendingProposals(ctx, db) })
	counts.Needs, counts.NextLapse = ownerneeds.Reader{DB: db, Now: now, Failed: func(what string, err error) {
		s.logger.Warn("console: nav "+what, "error", err)
	}}.Count(ctx, s.ownerQueues(feats))
	// The Mishaps badge counts the reports since the owner last marked them
	// reviewed, through Home's mishap line's own read.
	if s.cfg.Events != nil {
		read("mishaps to review", &counts.Mishaps, func() (int, error) {
			n, _, _, err := s.unreviewedMishaps(ctx, db)
			return n, err
		})
	}
	// Agents' badge is the live agent count: the sidebar's one pulse.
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
	d := ownerneeds.Daemon{
		Locked: s.cfg.Approvals != nil, Grants: s.cfg.Grants != nil, Requests: s.cfg.IsolationRequests,
		Restricted: s.cfg.RestrictedAccounts, Warrants: s.cfg.Warrants != nil,
	}
	_, d.Conversations = s.conversations()
	if s.cfg.Devices != nil && s.cfg.Devices.Approvals() != nil {
		d.Devices, d.InPlace = true, s.cfg.Devices.InPlace
	}
	return ownerneeds.SourcesFor(feats, d)
}

// ownerGateOpen reports whether t waits on the owner as Home's gates count
// it: ownerneeds.GateOpen, which the owner's briefings count by too.
func ownerGateOpen(t core.Task) bool { return ownerneeds.GateOpen(t) }

// The reasons a task waits on the owner (ownerNeed).
const (
	ownerNeedGate      = ownerneeds.ReasonGate      // a gate on the owner (ownerGateOpen)
	ownerNeedLapsed    = ownerneeds.ReasonLapsed    // a claim whose lease ran out (looseClaim)
	ownerNeedClaimless = ownerneeds.ReasonClaimless // in progress with no claim (looseClaim)
)

// ownerNeed says why t waits on the owner, once (ownerneeds.Reason): the gate
// on the owner first, else its loose claim, else "". Home (internal/needs),
// Home's badge (navCounts) and the Tasks list's Needs you (taskNeed) all
// take a task this way, so they stay one number.
func ownerNeed(t core.Task, now time.Time) string { return ownerneeds.Reason(t, now) }

// looseClaim names the claim Home's Loose ends count for t:
// ownerneeds.LooseClaim. A step in
// progress whose own gate waits on the owner can still name a loose claim
// here, as Now lists it; what counts takes it as the gate alone (ownerNeed).
func looseClaim(t core.Task, now time.Time) string { return ownerneeds.LooseClaim(t, now) }

// navCounts are the sidebar badge numbers (screens.go's count maps the badge
// names). Held, Labs and Trials are no badge: the Settings feature cards
// report them (featureDataKept), and the navCounts read leaves them zero.
type navCounts struct {
	Now       int // pulse: live agents right now
	Proposals int // tend: gardener proposals waiting for review
	Mishaps   int // tend: agent-reported mishaps since the owner last marked them reviewed
	Held      int // the Settings feature card's data line only
	Labs      int // the Settings feature card's data line only
	Trials    int // the Settings feature card's data line only

	// Needs is what waits on the owner kind by kind, which Home's badge adds
	// up, and NextLapse when the next live claim's lease runs out: what the
	// event stream tells an open page (sse.go).
	Needs     ownerneeds.Counts
	NextLapse time.Time
}
