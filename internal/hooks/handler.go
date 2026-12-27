// Package hooks serves the Claude Code SessionStart and UserPromptSubmit hook
// endpoints and installs/removes their entries in a settings.json. Both handlers
// authenticate the same static bearer key as MCP, and both fail open: any
// internal error yields a 200 with empty additionalContext so a broken briefing
// can never block an agent. Only a bad key (401) or an unknown ?client=
// discriminator (400, an install bug rather than a runtime condition) returns
// non-2xx.
package hooks

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gitread"
	"github.com/arctop/seamless/internal/harvest"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/transcripts"
	"github.com/arctop/seamless/internal/update"
)

// hookTimeout bounds briefing/recall assembly so a slow store never stalls the
// agent's turn (Config.Timeout replaces it).
const hookTimeout = 2 * time.Second

// defaultTimeout and defaultToolRulesTimeout are the bounds NewHandler gives a
// Config that sets none: hookTimeout and ToolRulesHookTimeout. They are
// variables for this package's TestMain alone, which raises both: a hook that
// runs past its bound answers fail-open by design, so a test that pins what a
// hook did would otherwise pass or fail by how loaded the machine is (under
// make check's parallel race suites a session-end's write ran past 2 seconds).
// A test of a bound sets its own (Config.Timeout, Config.ToolRulesTimeout).
var (
	defaultTimeout          = hookTimeout
	defaultToolRulesTimeout = ToolRulesHookTimeout
)

// captureTimeout bounds the plan/subagent capture endpoints. They read files
// and write notes (which may embed synchronously), so they get more headroom
// than the briefing path; the installed hook timeout is 10s.
const captureTimeout = 8 * time.Second

// maxHookBody caps every hook request body. PostToolUse payloads carry the
// full tool_input (a plan-file Write includes the whole file), so the cap is
// generous; anything larger is not a payload Seamless should buffer.
const maxHookBody = 8 << 20

// ambientPrefixLen is how many leading chars of the client's external session id
// remain visible in an ambient display name. Identity uses the full id + client;
// the display name adds a stable digest suffix to remain collision-resistant.
const ambientPrefixLen = 8

// ambientDigestBytes contributes 64 stable digest bits to a display name. The
// full external id remains the authoritative store key; this suffix prevents the
// UNIQUE human handle from reintroducing the old truncated-prefix collision.
const ambientDigestBytes = 8

// Config carries the Handler's dependencies. DB backs ambient sessions and the
// session-end harvest; Events may be nil (injection telemetry is then skipped);
// Files may be nil (plan/subagent capture is then skipped). MaxEventChars caps
// captured prompt/findings text (0 = unlimited); injected content is always
// stored in full (it is bounded by the client-aware context policy upstream).
// PlansDir is where Claude Code writes plan-mode files; empty defaults to
// ~/.claude/plans (tests override it). LocalHost is this daemon's own machine
// name (config.Hostname): every capture that reads the agent's filesystem is
// gated on the hook's host matching it, so a shared daemon never opens its own
// copy of a remote agent's path. Empty means "this machine has not named
// itself", which matches every hook that sends no host.
type Config struct {
	DB            *sql.DB
	Retrieve      *retrieve.Service
	Events        *events.Recorder
	Files         *files.Manager
	APIKey        string
	MaxEventChars int
	PlanCapture   config.PlanCapture
	PlansDir      string
	LocalHost     string
	// Features is the file/env optional-features base; the stored console
	// override layers over it per request. Screening backs the session-taint
	// endpoint (the screening feature); nil leaves it answering "off".
	Features  config.Features
	Screening *screening.Service
	// RevokeSessionLeases ends a finished session's leases on locked
	// projects; nil -- nothing locked -- does nothing.
	RevokeSessionLeases func(ctx context.Context, sessionID string) (int64, error)
	// Approvals is the daemon's approval service while a project is locked
	// (the locked notice and its automatic request, the lease expiry
	// warnings); nil changes nothing.
	Approvals Approvals
	// ReadGrants is the config's isolation.requests (file and env). Access
	// requests are on while it is, and while the family_fences feature is on,
	// read live per hook (readGrantsOn, features.RequestsOn): then a capture
	// by a holder a read grant confined elsewhere is refused
	// (captureConfined), and the record follows the conversation's home
	// (home.go). Off, no capture looks at a grant.
	ReadGrants bool
	// Transcripts keeps flagged sessions' transcript copies (the session
	// flag): the end signals make them, and under peer_auth the upload route
	// takes them. nil keeps none.
	Transcripts *transcripts.Service
	// Build is this daemon's build token (update.BuildToken of its
	// distribution and version). A release's is named on every session-start
	// answer (update.ServerBuildHeader), and a main session's briefing says
	// when the seam or relay its request names is an older release
	// (build_notice.go). Any other token -- a source build, or "" in tests --
	// sets no header and compares nothing.
	Build string
	// BoardMessages delivers the message board's waiting messages
	// (features.message_board) to a conversation's sessions, in the order
	// given, taking each once: blocks are the <seam-message> blocks and the
	// line saying what still waits, notice -- at a prompt -- the line naming
	// the messages a tool result carried since the last prompt; "" for none.
	// The daemon wires it to the MCP server's (mcp.Server.BoardHookDelivery),
	// which judges each message's edge again as it delivers it, so both edges
	// share one delivery. nil delivers nothing (board.go).
	BoardMessages func(ctx context.Context, sessionIDs []string, prompt bool) (notice, blocks string)
	// Now is the clock the lease expiry warnings read; nil means time.Now.
	Now func() time.Time
	// Programs names a process as this machine's kernel does and Ended
	// reports one known to have ended (approval.Marks); nil means
	// access.ProgramOf and access.Ended. Tests whose processes are invented
	// set them.
	Programs func(access.ProcessToken) string
	Ended    func(access.ProcessToken) bool
	// Jobs is the daemon's memory of the jobs whose reads are on record
	// (approval.Jobs), shared with the MCP server; nil gives this handler its
	// own.
	Jobs *approval.Jobs
	// Timeout bounds each hook's work (hookTimeout, 2 seconds, when zero).
	// Tests whose machine may be loaded by parallel race suites set one no
	// hook reaches, so the stall never spends it before the hook has done
	// what they pin -- filing an access request, asking for owed usage.
	Timeout time.Duration
	// ToolRulesTimeout bounds pre-tool-use's work in Timeout's place
	// (ToolRulesHookTimeout when zero): a Bash call waits on it, so it has
	// the shorter bound. Such a test raises it beside Timeout.
	ToolRulesTimeout time.Duration
	// RecordsFirst makes a call wait for what it records behind its answer
	// (recordBehind). Only tests set it, to read the store right after a call:
	// that a thing is not on record proves nothing while it may still be on
	// its way.
	RecordsFirst bool
	Logger       *slog.Logger
}

// Approvals is what the hooks need of the daemon's approval service
// (*approval.Service).
type Approvals interface {
	Request(ctx context.Context, in approval.RequestInput) (store.AccessApproval, error)
	Ways(ctx context.Context, id string) access.Ways
	// JudgeStart is the anchor rule for the agent process a SessionStart
	// is about to stamp: an *approval.AnchorError means no request could
	// ever be filed for that session, so it is not recorded.
	JudgeStart(v access.View, agentProcess string) error
}

// Handler serves the hook endpoints.
type Handler struct {
	db            *sql.DB
	retrieve      *retrieve.Service
	events        *events.Recorder
	files         *files.Manager
	apiKey        string
	maxEventChars int
	planCapture   config.PlanCapture
	plansDir      string
	localHost     string
	features      config.Features
	screening     *screening.Service
	revokeLeases  func(ctx context.Context, sessionID string) (int64, error)
	boardDeliver  func(ctx context.Context, sessionIDs []string, prompt bool) (notice, blocks string)
	approvals     Approvals
	// marks records what a family-shaped restricted account's process trees
	// read (tree.go).
	marks       approval.Marks
	readGrants  bool
	transcripts *transcripts.Service
	// live is the Diary's mid-session usage harvest: its throttle, its open
	// asks and its reads under way (usage_live.go).
	live *liveUsage
	// writes are the event writes under way, some past their hook's
	// deadline (record.go).
	writes sync.WaitGroup
	// sniffSkips holds the conversations whose model sniff was skipped as
	// another machine's, so that skip is recorded once a conversation rather
	// than once a prompt or a turn (modelSniffOK, model_sniff.go).
	sniffSkips onceSet
	// build is this daemon's release version, and release whether it is one
	// (Config.Build through update.ParseBuild): a source build has none.
	build            update.Version
	release          bool
	now              func() time.Time
	timeout          time.Duration
	toolRulesTimeout time.Duration
	// eventWrite is the least time an event write gets (eventWriteBound), and
	// recordsFirst is Config.RecordsFirst (record.go).
	eventWrite   time.Duration
	recordsFirst bool
	logger       *slog.Logger
}

// NewHandler builds a hook Handler from cfg.
func NewHandler(cfg Config) *Handler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.PlansDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cfg.PlansDir = filepath.Join(home, ".claude", "plans")
		}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultTimeout
	}
	if cfg.ToolRulesTimeout <= 0 {
		cfg.ToolRulesTimeout = defaultToolRulesTimeout
	}
	build, release := update.ParseBuild(cfg.Build)
	return &Handler{
		build: build, release: release,
		db: cfg.DB, retrieve: cfg.Retrieve, events: cfg.Events, files: cfg.Files,
		apiKey: cfg.APIKey, maxEventChars: cfg.MaxEventChars,
		planCapture: cfg.PlanCapture, plansDir: cfg.PlansDir,
		localHost: strings.ToLower(strings.TrimSpace(cfg.LocalHost)),
		features:  cfg.Features, screening: cfg.Screening, revokeLeases: cfg.RevokeSessionLeases, approvals: cfg.Approvals, readGrants: cfg.ReadGrants, transcripts: cfg.Transcripts, now: cfg.Now, timeout: cfg.Timeout, toolRulesTimeout: cfg.ToolRulesTimeout, logger: cfg.Logger,
		eventWrite: eventWriteBound, recordsFirst: cfg.RecordsFirst,
		boardDeliver: cfg.BoardMessages,
		marks:        approval.Marks{DB: cfg.DB, Programs: cfg.Programs, Ended: cfg.Ended, Now: cfg.Now, Jobs: cmp.Or(cfg.Jobs, &approval.Jobs{})},
		live:         newLiveUsage(),
	}
}

// Register mounts the hook routes on mux at their full /api/hooks/* paths.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/hooks/session-start", asCall("session-start", h.sessionStart))
	mux.HandleFunc("POST /api/hooks/user-prompt-submit", asCall("user-prompt-submit", h.userPromptSubmit))
	mux.HandleFunc("POST /api/hooks/session-end", asCall("session-end", h.sessionEnd))
	mux.HandleFunc("POST /api/hooks/stop", asCall("stop", h.stop))
	mux.HandleFunc("POST /api/hooks/subagent-start", asCall("subagent-start", h.subagentStart))
	mux.HandleFunc("POST /api/hooks/post-tool-use", asCall("post-tool-use", h.postToolUse))
	mux.HandleFunc("POST /api/hooks/subagent-stop", asCall("subagent-stop", h.subagentStop))
	mux.HandleFunc("POST /api/hooks/permission-request", asCall("permission-request", h.permissionRequest))
	mux.HandleFunc("POST /api/hooks/session-taint", asCall("session-taint", h.sessionTaint))
	mux.HandleFunc("POST /api/hooks/pre-tool-use", asCall("pre-tool-use", h.preToolUse))
	mux.HandleFunc("POST "+harvest.TranscriptEndpoint, h.transcriptUpload)
	mux.HandleFunc("POST "+transcriptKeepPattern, h.transcriptKeep)
	mux.HandleFunc("GET "+harvest.UsageBackfillEndpoint, h.usageBackfillList)
	mux.HandleFunc("POST "+harvest.UsageBackfillEndpoint, h.usageBackfillFill)
	mux.HandleFunc("POST "+harvest.UsageEndpoint, h.usagePush)
}

// hookPayload is the SessionStart request body (tolerant decode; unknown fields
// ignored, empty body OK). The client discriminator is not a body field: it rides
// on the request as the ?client= query param (see adapter.go).
type hookPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	CWD            string `json:"cwd"`
	Source         string `json:"source"`     // startup|resume|clear|compact
	AgentType      string `json:"agent_type"` // non-empty => subagent
	Model          string `json:"model"`      // Codex sends it; Claude Code does not (see setAmbientModel)
	// Identity travels on the query string, not in the body (see adapter.go);
	// the handler copies it in so everything downstream reads one payload.
	Identity hookIdentity `json:"-"`
	// Capture is what `seam hook` pushed under peer_auth (pushed.go); nil
	// otherwise, and always nil with peer_auth off.
	Capture *harvest.Push `json:"-"`
}

type promptPayload struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	CWD            string `json:"cwd"`
	UserPrompt     string `json:"user_prompt"` // both clients send it as `prompt`; decodePrompt fills it
	HookEventName  string `json:"hook_event_name"`
	Model          string `json:"model"` // Codex sends it; Claude Code does not (see setAmbientModel)
	// Host is resolved by the handler, not the client: a Claude Code install
	// from before every hook was a command hook still runs UserPromptSubmit as
	// an http hook, which no seam process computes an identity for. The daemon
	// attributes it through the ambient session it already owns, whichever
	// shape sent it.
	Host string `json:"-"`
	// Capture is what `seam hook` pushed under peer_auth (pushed.go), where
	// every hook is a command hook; nil otherwise.
	Capture *harvest.Push `json:"-"`
}

// endPayload is the SessionEnd request body.
type endPayload struct {
	SessionID      string        `json:"session_id"`
	TranscriptPath string        `json:"transcript_path"`
	Reason         string        `json:"reason"` // clear|logout|prompt_input_exit|other
	Identity       hookIdentity  `json:"-"`
	Capture        *harvest.Push `json:"-"` // pushed under peer_auth (pushed.go)
}

// stopPayload is the Stop request body, both clients'. Stop fires at every turn
// end and, for Codex, stands in for the missing SessionEnd: it carries the
// turn's last agent message directly (LastAssistantMessage), with
// transcript_path as the rollout-file fallback when it is absent. Claude
// Code's names the session and its transcript, which its usage ask reads.
type stopPayload struct {
	SessionID            string        `json:"session_id"`
	CWD                  string        `json:"cwd"`
	TranscriptPath       string        `json:"transcript_path"`
	LastAssistantMessage string        `json:"last_assistant_message"`
	StopHookActive       bool          `json:"stop_hook_active"`
	Model                string        `json:"model"` // Codex sends it; Claude Code does not (see setAmbientModel)
	Identity             hookIdentity  `json:"-"`
	Capture              *harvest.Push `json:"-"` // pushed under peer_auth (pushed.go)
}

// toolPayload is the tolerant shape of the PostToolUse and PermissionRequest
// request bodies. ToolInput/ToolResponse stay raw: their shape is per-tool, and
// only the plan-capture paths decode the fields they need.
type toolPayload struct {
	SessionID      string          `json:"session_id"`
	TranscriptPath string          `json:"transcript_path"`
	CWD            string          `json:"cwd"`
	PermissionMode string          `json:"permission_mode"` // plan|default|acceptEdits|...
	ToolName       string          `json:"tool_name"`
	HookEventName  string          `json:"hook_event_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	ToolResponse   json.RawMessage `json:"tool_response"`
	Identity       hookIdentity    `json:"-"`
	Capture        *harvest.Push   `json:"-"` // pushed under peer_auth (pushed.go)
	// Project is where the fences placed a pushed capture (planCaptureRuns);
	// read only when Capture is set (captureProject).
	Project string `json:"-"`
	// Route is where the capture's conversation keeps its record
	// (planCaptureRuns, route.go): the note's project when routed, and the
	// session its events and plan metadata are filed under.
	Route captureRoute `json:"-"`
}

// subagentPayload is the normalized SubagentStart/SubagentStop shape. Both
// clients name session_id as the PARENT session on both events; the child is
// identified separately by agent_id. Both clients' SubagentStop distinguishes the
// parent transcript (transcript_path) from the child's (agent_transcript_path);
// Claude Code's smaller payload leaves the Codex-only fields (turn_id, model)
// empty, preserving its plan-capture path.
type subagentPayload struct {
	ParentSessionID      string        `json:"session_id"`
	TurnID               string        `json:"turn_id"`
	AgentID              string        `json:"agent_id"`
	AgentType            string        `json:"agent_type"`
	CWD                  string        `json:"cwd"`
	Model                string        `json:"model"`
	PermissionMode       string        `json:"permission_mode"`
	HookEventName        string        `json:"hook_event_name"`
	TranscriptPath       string        `json:"transcript_path"`
	AgentTranscriptPath  string        `json:"agent_transcript_path"`
	LastAssistantMessage string        `json:"last_assistant_message"`
	StopHookActive       bool          `json:"stop_hook_active"`
	Identity             hookIdentity  `json:"-"`
	Capture              *harvest.Push `json:"-"` // pushed under peer_auth (pushed.go)
	// Route is where the capture's conversation keeps its record
	// (captureSubagent, route.go).
	Route captureRoute `json:"-"`
}

// hookResponse is the Claude Code hook response envelope; the field names are
// load-bearing and case-sensitive.
type hookResponse struct {
	Continue           bool                `json:"continue"`
	SuppressOutput     bool                `json:"suppressOutput"`
	HookSpecificOutput *hookSpecificOutput `json:"hookSpecificOutput,omitempty"`
}

type hookSpecificOutput struct {
	HookEventName     string `json:"hookEventName"`
	AdditionalContext string `json:"additionalContext"`

	// PreToolUse's decision (toolrules.go): deny with its reason when a rule
	// refuses the call. Empty on every other answer, which leaves them out.
	PermissionDecision       string `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
}

func (h *Handler) sessionStart(w http.ResponseWriter, r *http.Request) {
	if !verifyBearer(r, h.apiKey) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	client, ok := requireRequestClient(w, r)
	if !ok {
		return
	}
	// Every answer from here on -- the briefing, the restricted account's
	// notice, the locked one -- names the daemon's release, which a client
	// computer's seam follows (build_notice.go).
	h.setServerBuild(w)
	body := readHookBody(w, r)
	p := decodeSessionStart(client, body)
	p.SessionID = namespacedExternalID(r, p.SessionID)
	p.Identity = identityFromRequest(r)
	host := h.hostOf(p.Identity)

	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	p.Capture = h.pushedCapture(ctx, client, body)
	use := useStart
	if p.AgentType != "" {
		use = useAct // a subagent's start resumes nothing
	}
	reach, reachProject := h.sessionReachFor(ctx, client, p.SessionID, use)
	// A family-shaped restricted account's start is recorded against its
	// process tree before anything is answered, whatever comes of its session
	// (tree.go): the process holds the conversation's text already.
	tied := h.markStart(ctx, client, p.SessionID, p.Source, p.Identity.AgentProcess)
	if reach == reachForeign {
		p.SessionID = ""
	}

	// Grow the repo->project map when this agent is working in a not-yet-mapped
	// repo, so the briefing below (and later tool calls) resolve to a real
	// project. Best-effort by the package's never-block-the-agent contract: on a
	// failure the mapping is simply not written, and every later cwd resolution
	// falls back to the global scope. That fallback is not desirable, only
	// preferable to failing session start, so it is logged rather than hidden --
	// the explicit session_start tool resolves the same cwd and does surface the
	// error, and that is the path where a wrong binding actually sticks.
	//
	// A remote agent that sent no repo root is the one case with its own stage:
	// nothing was written and nothing could be, because deriving the roots would
	// mean reading THIS machine's disk for another machine's path.
	//
	// A restricted local account never grows the map: it cannot create projects
	// at all, so the map is read for it (restrictedReaches), never grown.
	if growsRepoMap(ctx) {
		if _, moved, err := store.RegisterProjectForCWD(ctx, h.db, p.identity(host), h.localHost); err != nil {
			stage := "register-project"
			if errors.Is(err, store.ErrRemoteRootUnknown) {
				stage = "register-project-remote-root"
			}
			h.recordHookError(ctx, stage, client, err, "cwd", p.CWD, "host", host)
		} else if moved != nil {
			h.recordRepoMoved(ctx, client, moved)
		}
	}

	// A restricted local account works only in the projects it reaches.
	// Anywhere else -- an unmapped directory, the global scope, a closed
	// project's repository -- the session is not recorded and the notice says
	// so in words that never name the project, so a closed project reads
	// exactly like a directory nothing maps.
	if acct := access.AccountOf(ctx); acct != "" {
		project, ok := h.restrictedReaches(ctx, host, p.CWD)
		if !ok {
			notice := restrictedNoticeFor(acct, access.ReachShaped(ctx))
			if access.ReadOnly(ctx, project) {
				// A project its entry gives it to read only (open_read): it
				// reads it, so naming it tells nothing new, and no session of
				// its is placed there either.
				notice = restrictedReadOnlyNotice(acct, project)
			}
			h.writeContextResponse(ctx, w, "SessionStart", "session-start", client,
				p.SessionID, "", notice, false, nil)
			return
		}
		// What the briefing below reads -- the cwd's project, or the home a
		// resumed conversation stays in -- counts against the tree before it
		// is read; one that cannot be recorded reads nothing and starts no
		// session.
		if home, stays := h.startHome(ctx, client, host, p); stays {
			project = home
		}
		if !tied || !h.mayRead(ctx, client, p.SessionID, []string{project}, "session-start") {
			h.writeContextResponse(ctx, w, "SessionStart", "session-start", client,
				p.SessionID, "", untiedNotice(acct), false, nil)
			return
		}
	}

	// isolation.requests: a conversation whose home -- its ambient row's
	// project, after a move the child's -- is locked to the caller, its lease
	// ended, resumes there, metadata only, and is answered with the locked
	// notice and a request filed for it, wherever its cwd is (lockedStart).
	if reach == reachLocked && reachProject != "" && h.readGrantsOn(ctx) {
		h.lockedStart(ctx, w, client, host, r.Header, p, reachProject)
		return
	}

	// peer_auth: a project the owner has locked and this
	// connection holds no lease on gets the locked notice: the session is
	// recorded there, metadata only, and an access request is filed for it
	// (lockedStart).
	if locked, ok := h.lockedCWD(ctx, host, p.CWD); ok {
		// A session already locked elsewhere is not moved here: it keeps
		// its project, and this start records none.
		if reach == reachLocked && reachProject != locked {
			p.SessionID = ""
		}
		h.lockedStart(ctx, w, client, host, r.Header, p, locked)
		return
	}
	// A session in a locked project never moves out of it: resuming it here
	// would carry what it recorded there into this project.
	if reach == reachLocked {
		p.SessionID = ""
	}

	// The briefing describes where the session works: the cwd's project, as
	// always, or -- isolation.requests on -- the home a resumed conversation
	// stays in (startHome).
	in := retrieve.BriefingInput{CWD: p.CWD, Host: host, Source: p.Source, AgentType: p.AgentType}
	// Repo locks (features.RepoLocks): a main session's briefing shows its
	// checkout's locks and live peers; the session then records what it was
	// shown (recordRepoLocks, below). Off, the briefing asks nothing of it.
	in.RepoLocks = h.repoLockInput(ctx, client, host, p)
	var (
		briefing    string
		injectedIDs []string
		err         error
	)
	if home, ok := h.startHome(ctx, client, host, p); ok {
		briefing, injectedIDs, err = h.retrieve.ProjectBriefing(ctx, home, in)
	} else {
		briefing, injectedIDs, err = h.retrieve.Briefing(ctx, in)
	}
	if err != nil {
		h.recordHookError(ctx, "session-start-briefing", client, err)
		briefing, injectedIDs = "", nil // never block the agent
	}
	injected := briefing != ""
	// Ambient session: create or resume the client/full-id identity so work is recorded
	// without the agent calling session_start. Subagents share the parent's
	// session, so they get no ambient session of their own. Best-effort: a failure
	// just omits the ambient line.
	sessionID := ""
	if p.AgentType == "" {
		if id, name := h.ensureAmbientSessionIn(ctx, client, host, p, ""); name != "" {
			sessionID = id
			briefing = injectAmbientLine(briefing, name, h.boundTo(ctx, p.Identity.AgentProcess))
			h.recordTranscriptPath(ctx, client, id, p.TranscriptPath)
			h.setAmbientModel(ctx, client, host, p.SessionID, pushedModel(p.Model, p.Capture), p.TranscriptPath)
			h.recordRepoLocks(ctx, client, sessionID, in.RepoLocks)
		} else if h.shaped(ctx) {
			// Another process took the session over since it was judged: what
			// waits for it is that one's.
			p.SessionID, reach = "", reachForeign
		}
	} else {
		sessionID = h.ambientSessionID(ctx, client, p.SessionID)
	}
	// The seam this session's hooks run, or the relay its request came
	// through, an older release than the daemon (build_notice.go): a main
	// session's briefing says so. The expiry and claim notices injected below
	// go in front of it: they are about this session's own work.
	if p.AgentType == "" {
		briefing = h.injectBuildNotices(ctx, briefing, r.Header, host)
	}
	// A lease of this session's ending within access.ExpiryWarning: the
	// briefing says when, and how to ask again (only while a project is
	// locked; otherwise nothing is looked up).
	briefing = injectNotice(briefing, h.expiryNotice(ctx, sessionID))
	// A claim the conversation lost since it was last told (claimNotice): the
	// briefing leads with it, once. Only the main session's start carries it;
	// a subagent's would spend it on the child.
	if p.AgentType == "" {
		briefing = injectNotice(briefing, h.claimNotice(ctx, client, p.SessionID, reach))
		// The message board's messages waiting for the conversation
		// (board.go) go in front of the briefing, after every notice is in
		// it: a client that truncates keeps the head.
		_, messages := h.boardMessages(ctx, client, p.SessionID, reach, false)
		briefing = leadWith(messages, briefing)
		// A flagged session of this caller's whose end signal never came: a
		// crashed agent's next start is the likeliest next contact
		// (transcript.go). Under peer_auth, so is a conversation's owed usage
		// (usage_owed.go).
		h.keepPending(ctx, w, client, host, p.SessionID)
		h.askOwedUsage(ctx, w, client, host, p.SessionID)
	}
	// Cap after the ambient line is appended, then record and serialize the same
	// prepared bytes. A SessionStart carries no user prompt (prompt="").
	h.writeContextResponse(ctx, w, "SessionStart", "session-start", client,
		p.SessionID, "", briefing, injected, injectedIDs)
}

func (h *Handler) sessionEnd(w http.ResponseWriter, r *http.Request) {
	if !verifyBearer(r, h.apiKey) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	client, ok := requireRequestClient(w, r)
	if !ok {
		return
	}
	body := readHookBody(w, r)
	p := decodeSessionEnd(client, body)
	p.SessionID = namespacedExternalID(r, p.SessionID)
	p.Identity = identityFromRequest(r)

	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	p.Capture = h.pushedCapture(ctx, client, body)
	reach, lockedProject := h.sessionReachFor(ctx, client, p.SessionID, useEnd)
	if reach == reachForeign {
		p.SessionID = ""
	}
	// An end that outlived its agent (tree.go): the session is ended, keeps
	// the findings it has, and nothing is answered about it.
	outlived := reach == reachEnded

	// A session in a locked project (recorded there before any approval)
	// completes like any other, metadata only: nothing is harvested into it,
	// and a pushed harvest is refused with the notice.
	if reach == reachLocked && pushCarries(p.Capture) {
		h.refuseCapture(w, captureRefusedNotice("this session's findings and token totals", lockedProject))
	}
	// A harvest that lands nowhere (route.go) is answered with its one line too.
	if notice := h.completeClaudeSessions(ctx, client, p, reach == reachLocked, outlived); notice != "" && !outlived {
		h.refuseCapture(w, notice)
	}
	if outlived {
		reach = reachOK // its transcript is still the account's to keep
	}
	// A flagged session's transcript is kept from here, the last point at
	// which the whole conversation is on disk (transcript.go).
	h.snapshotAtEnd(ctx, w, client, h.hostOf(p.Identity), p.SessionID, p.TranscriptPath, reach, true)
	h.keepPending(ctx, w, client, h.hostOf(p.Identity), p.SessionID)
	h.askOwedUsage(ctx, w, client, h.hostOf(p.Identity), p.SessionID)
	// SessionEnd has no hookSpecificOutput variant in Claude Code's schema, so
	// the response is a bare ack -- emitting one fails root validation.
	writeHookAck(w)
}

// stop serves the Stop hook. Stop fires at every turn end. For Codex -- which has
// no SessionEnd event (design D5) -- it is the only end-ish signal, so it both
// heartbeats the ambient session and provisionally harvests the turn's last agent
// message into that session's findings; the idle reaper later expires the session
// with the findings already in place. For Claude Code it heartbeats and, while
// the Diary is on, asks for the conversation's usage (usage_live.go): the turn
// that just ended is on disk, and a turn that ran only tools no other hook sees
// would otherwise wait for the next prompt. Claude Code still harvests on its
// own SessionEnd, so a CC session's end path is untouched.
func (h *Handler) stop(w http.ResponseWriter, r *http.Request) {
	if !verifyBearer(r, h.apiKey) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	client, ok := requireRequestClient(w, r)
	if !ok {
		return
	}
	body := readHookBody(w, r)
	p := decodeStop(client, body)
	p.SessionID = namespacedExternalID(r, p.SessionID)
	p.Identity = identityFromRequest(r)
	host := h.hostOf(p.Identity)

	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	p.Capture = h.pushedCapture(ctx, client, body)
	reach, lockedProject := h.sessionReachOf(ctx, client, p.SessionID)
	if reach == reachForeign {
		p.SessionID = ""
	}

	// A Stop is proof the agent is alive this turn: heartbeat so the idle reaper
	// does not expire the session mid-work. Always, for every client.
	h.touchAmbient(ctx, client, p.SessionID)
	h.setAmbientModel(ctx, client, host, p.SessionID, pushedModel(p.Model, p.Capture), p.TranscriptPath)

	// A session in a locked project takes no findings until the owner
	// approves its access (metadata only): the heartbeat above is all, and a
	// pushed harvest is refused with the notice.
	if client == ClientCodex {
		switch {
		case reach != reachLocked:
			if notice := h.harvestCodexStop(ctx, host, p); notice != "" {
				h.refuseCapture(w, notice)
			}
		case pushCarries(p.Capture):
			h.refuseCapture(w, captureRefusedNotice("this turn's findings and token totals", lockedProject))
		}
		// Codex has no SessionEnd: a flagged session's rollout is kept from
		// each turn's end, copied again only once it grew (transcript.go).
		h.snapshotAtEnd(ctx, w, client, host, p.SessionID, p.TranscriptPath, reach, false)
		h.keepPending(ctx, w, client, host, p.SessionID)
	}

	// A Claude Code turn's end: ask for the conversation's usage before the
	// answer is written, and start a read of the daemon's own once it is.
	var readUsage func()
	if client == ClientClaudeCode {
		readUsage, _ = h.askLiveUsageDuring(ctx, w, client, p.SessionID, p.TranscriptPath)
	}

	// Stop has no hookSpecificOutput variant in Codex's schema (it can only
	// continue / decision:block / systemMessage), so the response is a bare ack --
	// Stop cannot inject.
	writeHookAck(w)
	if readUsage != nil {
		readUsage()
	}
}

// harvestCodexStop upserts the turn's last agent message onto the Codex ambient
// session as provisional findings. Best-effort by the package's never-block
// contract: a missing session id or DB, a turn with nothing to harvest, or a
// store error all leave the heartbeat above as the Stop's only effect, logged at
// debug rather than surfaced. Repeated Stops converge findings on the latest turn.
// notice is the one line for findings that landed nowhere (applyCodexStop).
func (h *Handler) harvestCodexStop(ctx context.Context, host string, p stopPayload) (notice string) {
	if h.db == nil || p.SessionID == "" {
		return ""
	}
	// Under peer_auth the daemon reads no rollout: `seam hook stop` read it and
	// pushed the same two values (pushed.go), which land the same way.
	if p.Capture != nil {
		return h.applyCodexStop(ctx, p.SessionID, p.Capture.Tokens, p.Model, p.Capture.Findings)
	}
	// Everything below reads the agent's rollout file. On another machine that
	// path either does not exist here or, worse, is a DIFFERENT session's
	// rollout under the same username and home layout -- so the turn is recorded
	// as skipped rather than harvested from the wrong file.
	if !h.localDiskOK(ctx, "codex-rollout", ClientCodex, host) {
		return ""
	}
	// Real token totals: the rollout carries a cumulative token_count every turn,
	// and what it grew by since the ledger last counted it is this turn's (Codex
	// has no SessionEnd, so this is the only place its usage lands): reading the
	// same total again credits nothing. Independent of findings -- a turn may
	// update one without the other.
	var tokens *core.TokenUsage
	if usage, ok := codexRolloutTokens(p.TranscriptPath); ok {
		tokens = &usage
	}
	return h.applyCodexStop(ctx, p.SessionID, tokens, p.Model, codexStopFindings(p.LastAssistantMessage, p.TranscriptPath))
}

// applyCodexStop records one Codex turn's harvest: the token counter's growth
// when there is any (credited to the bucket of the Stop under model, the one
// the Stop stated, on the ambient row: metadata), and the findings when the
// turn had assistant text ("" leaves the previous turn's in place) -- on the
// ambient row, as always, unless the conversation's record goes elsewhere
// (codexStopRouted).
func (h *Handler) applyCodexStop(ctx context.Context, externalSessionID string, tokens *core.TokenUsage, model, findings string) (notice string) {
	if tokens != nil {
		h.creditCodexTurn(ctx, externalSessionID, *tokens, strings.TrimSpace(model), time.Now().UTC())
	}
	if findings == "" {
		return "" // nothing this turn; the heartbeat kept the session alive
	}
	dest, err := store.RecordDestinationOf(ctx, h.db, ClientCodex.externalIdentity(), externalSessionID)
	if err != nil {
		// Where the record goes is unknown, so it goes nowhere this turn.
		h.recordHookError(ctx, "codex-stop-record-destination", ClientCodex, err, "external_session_id", externalSessionID)
		return ""
	}
	if dest.Kind != store.RecordDestAmbient {
		return h.codexStopRouted(ctx, externalSessionID, dest, findings)
	}
	// isolation.requests: the turn's findings go to the conversation's home,
	// its ambient row, only where the clearance clears it (homeRefused);
	// refused, the row says why instead, once.
	if home, ok := dest.Home(); ok && h.judgesClearance(ctx) {
		if refusal, line := h.homeRefused(ctx, ClientCodex, externalSessionID, home, "this turn's findings"); refusal != "" {
			if next := unrecordedFindings(dest.Ambient.Findings, line); line != "" && next != dest.Ambient.Findings {
				h.setCodexAmbientFindings(ctx, externalSessionID, next)
			}
			return refusal
		}
	}
	// The turn's findings are the conversation's own text: they carry its
	// stamps for the home (stamp.go), or do not land.
	if dest.HasAmbient && !h.stampFindings(ctx, ClientCodex, externalSessionID, dest.Ambient) {
		return ""
	}
	h.setCodexAmbientFindings(ctx, externalSessionID, findings)
	return ""
}

// codexStopRouted records a Codex turn of a conversation whose record does not
// go to its ambient row: the findings go to the isolated session it bound
// itself to unless the agent wrote that session's findings itself, and the
// ambient row keeps only the pointer -- or, withheld, every row takes the line
// saying why (endFindings has the same rules for a SessionEnd). Codex has no
// SessionEnd, so its findings are provisional every turn, there as here.
func (h *Handler) codexStopRouted(ctx context.Context, externalSessionID string, dest store.RecordDestination, findings string) (notice string) {
	now := time.Now().UTC()
	line := withheldLine(dest.Fenced)
	if dest.Kind == store.RecordDestLink {
		line = routedPointer(dest.Session.ProjectSlug)
	}
	// The ambient row takes the line in the harvest's place
	// (UpdateAmbientFindings, which reindexes that row's search mirror).
	if !dest.HasAmbient || dest.Ambient.Findings != line {
		h.setCodexAmbientFindings(ctx, externalSessionID, line)
	}
	if dest.Kind == store.RecordDestWithheld {
		for _, link := range dest.Links {
			if link.Status != core.SessionActive || !dest.Holds(link.ProjectSlug) || !hookFindings(link.Findings) {
				continue
			}
			if ok, _ := linkWritable(ctx, link, "this turn's findings"); ok {
				h.setLinkFindings(ctx, link, line, now)
			}
		}
		return withheldNotice("this turn's findings", dest.Fenced)
	}
	link := dest.Session
	if !hookFindings(link.Findings) {
		return ""
	}
	ok, refused := h.linkTakes(ctx, ClientCodex, externalSessionID, link, "this turn's findings")
	if !ok {
		return refused
	}
	if !h.stampFindings(ctx, ClientCodex, externalSessionID, link) {
		return ""
	}
	h.setLinkFindings(ctx, link, findings, now)
	return ""
}

// setCodexAmbientFindings writes a Codex turn's findings onto its active
// ambient row.
func (h *Handler) setCodexAmbientFindings(ctx context.Context, externalSessionID, findings string) {
	if _, err := store.UpdateAmbientFindings(
		ctx, h.db, ClientCodex.externalIdentity(), externalSessionID, findings, time.Now().UTC(),
	); err != nil {
		h.recordHookError(ctx, "codex-stop-findings-harvest", ClientCodex, err, "external_session_id", externalSessionID)
	}
}

// setLinkFindings writes a Codex turn's findings onto a linked session, unless
// they no longer read what the caller read (store.LinkUpdateFindings).
func (h *Handler) setLinkFindings(ctx context.Context, link core.Session, findings string, now time.Time) {
	if link.Findings == findings {
		return
	}
	if _, _, err := store.LinkUpdateFindings(ctx, h.db, link.ID, link.Findings, findings, false, now); err != nil {
		h.recordHookError(ctx, "codex-stop-link-findings", ClientCodex, err, "session", link.ID)
	}
}

// ensureAmbientSession creates (source startup) or resumes (any source) the
// ambient session for the agent's full external session identity, scoped to the
// cwd-resolved project. It returns the row's display name, or "" when there is
// no session id, no DB, or a store error (best-effort; never blocks the hook).
// The resume path is a store-side targeted UPDATE of only the fields this hook
// owns (status, project scope, recency) -- never a full-row read-modify-write,
// which could clobber the findings a concurrent transcript harvest wrote to the
// same session between the read and the write-back.
func (h *Handler) ensureAmbientSession(ctx context.Context, client Client, host string, p hookPayload) string {
	_, name := h.ensureAmbientSessionIn(ctx, client, host, p, "")
	return name
}

// ensureAmbientSessionIn is ensureAmbientSession returning the session's id as
// well as its name. locked names the project the caller is locked out of
// that the session may be recorded in anyway -- metadata
// only, findings refused until the owner approves (owner decision Q4); ""
// places a session only where the caller may write, as always.
func (h *Handler) ensureAmbientSessionIn(ctx context.Context, client Client, host string, p hookPayload, locked string) (id, name string) {
	if h.db == nil || p.SessionID == "" {
		return "", ""
	}
	externalClient := client.externalIdentity()
	project, err := store.ResolveProjectForCWD(ctx, h.db, host, p.CWD)
	if err != nil {
		h.recordHookError(ctx, "ambient-project-resolve", client, err, "cwd", p.CWD)
		project = ""
	}
	if locked != "" && project != locked {
		// lockedStart resuming a conversation whose locked home is elsewhere
		// (isolation.requests): the session is resumed where it is -- never
		// re-scoped out of the locked project, never created here.
		return h.resumeInPlace(ctx, client, p)
	}
	// peer_auth: a caller is never given a session where it may not write
	// (sessionStart answered those cases with a notice already -- this is the
	// backstop). The one exception is the locked project the caller named: the
	// owner's own, where the session is recorded but reaches nothing.
	placed, err := access.SessionScope(ctx, project)
	if err != nil {
		if locked == "" || project != locked || !access.Locked(ctx, project) {
			return "", ""
		}
		placed = project
	}
	project = placed

	// Resume: reactivate and re-scope, so a compact/resume continues the same
	// ambient session rather than forking a new one -- but only the caller's
	// own (ownAmbient): a session another principal started is never resumed.
	now := time.Now().UTC()
	if sess, own, exists := h.ownAmbient(ctx, client, p.SessionID); !own {
		return "", ""
	} else if exists {
		// A family-shaped restricted account's session names this process
		// before it moves or is live again: another process may have taken it
		// over since it was judged, and then it stays that one's.
		tree, ok := h.stampTree(ctx, client, sess.ID, p.SessionID, p.Identity.AgentProcess)
		if !ok {
			return "", ""
		}
		// isolation.requests: never into a project its home may not write.
		rescope := h.resumeScope(ctx, client, p.SessionID, project)
		resumed, found, err := store.ReactivateAmbientSession(
			ctx, h.db, externalClient, p.SessionID, rescope, now)
		if err != nil {
			h.recordHookError(ctx, "ambient-resume", client, err)
			return "", ""
		}
		if found {
			if !tree {
				h.stampAgentProcess(ctx, client, resumed.ID, p.Identity.AgentProcess)
			}
			return resumed.ID, resumed.Name
		}
	}

	name = ambientNameIn(ctx, client, p.SessionID)
	id, err = core.NewID()
	if err != nil {
		return "", ""
	}
	sess := core.Session{
		ID: id, Name: name, ProjectSlug: project, Status: core.SessionActive,
		ExternalSessionID: p.SessionID, ExternalClient: externalClient,
		CWD: p.CWD, Host: host, Source: p.Source, Ambient: true,
		Metadata: map[string]any{
			"claude_session_id": p.SessionID, "external_client": externalClient,
			"cwd": p.CWD, "host": host, "source": p.Source,
		},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.CreateSession(ctx, h.db, sess); err != nil {
		// Two SessionStart hooks racing the same full identity can both miss the
		// resume and collide on its UNIQUE identity/name. The loser resumes the
		// winner's row instead of dropping its ambient line. A display-name
		// collision belonging to another identity remains an error.
		// The winner is checked like any resume: a row another principal won
		// the race with stays its own.
		if errors.Is(err, store.ErrSessionIdentityExists) || errors.Is(err, store.ErrSessionNameExists) {
			won, own, exists := h.ownAmbient(ctx, client, p.SessionID)
			if !own || !exists {
				h.recordHookError(ctx, "ambient-create", client, err)
				return "", ""
			}
			tree, ok := h.stampTree(ctx, client, won.ID, p.SessionID, p.Identity.AgentProcess)
			if !ok {
				return "", ""
			}
			if existing, ok, rerr := store.ReactivateAmbientSession(
				ctx, h.db, externalClient, p.SessionID, project, now,
			); rerr == nil && ok {
				if !tree {
					h.stampAgentProcess(ctx, client, existing.ID, p.Identity.AgentProcess)
				}
				return existing.ID, existing.Name
			}
		}
		h.recordHookError(ctx, "ambient-create", client, err)
		return "", ""
	}
	if tree, _ := h.stampTree(ctx, client, id, p.SessionID, p.Identity.AgentProcess); !tree {
		h.stampAgentProcess(ctx, client, id, p.Identity.AgentProcess)
	}
	h.recordSession(ctx, core.EventSessionStarted, sess, map[string]any{"ambient": true})
	return id, name
}

// resumeInPlace resumes the caller's own ambient session the client's id
// names without re-scoping it (store.ReactivateAmbientSession with no
// project), stamped with the agent process the hook names; "" when there is
// none to resume. It never creates a session.
func (h *Handler) resumeInPlace(ctx context.Context, client Client, p hookPayload) (id, name string) {
	if _, own, exists := h.ownAmbient(ctx, client, p.SessionID); !own || !exists {
		return "", ""
	}
	resumed, found, err := store.ReactivateAmbientSession(
		ctx, h.db, client.externalIdentity(), p.SessionID, "", time.Now().UTC())
	if err != nil {
		h.recordHookError(ctx, "ambient-resume", client, err)
		return "", ""
	}
	if !found {
		return "", ""
	}
	h.stampAgentProcess(ctx, client, resumed.ID, p.Identity.AgentProcess)
	return resumed.ID, resumed.Name
}

// ownAmbient reports whether the ambient session a client's id names may be
// resumed by the principal the request speaks for (own), and whether it exists
// at all. A session belongs to the principal that started it
// (access.SessionAccountOK): a restricted account's hook never resumes,
// re-scopes or stamps the owner's session, nor the owner's hook a restricted
// account's, whatever id the hook body names. ReactivateAmbientSession
// re-scopes as it resumes, so the check comes before it, never after. A
// lookup failure fails closed (own false). Every session lacks an account
// while no restricted account is configured, so there own is always true.
//
// A family-shaped restricted account's is judged by its process too
// (familyReach, as for a start): one that another live process runs is not
// this caller's.
func (h *Handler) ownAmbient(ctx context.Context, client Client, externalID string) (sess core.Session, own, exists bool) {
	sess, found, err := store.AmbientSessionByExternalIdentity(ctx, h.db, client.externalIdentity(), externalID)
	if err != nil {
		h.recordHookError(ctx, "ambient-resume", client, err)
		return core.Session{}, false, false
	}
	if !found {
		return core.Session{}, true, false
	}
	own = access.SessionAccountOK(ctx, sess.Account)
	if r, shaped := h.marks.Reader(ctx, ""); own && shaped {
		own = h.familyReach(ctx, r, sess, sess, useStart) == reachOK
	}
	return sess, own, true
}

// stampAgentProcess records which agent process now runs an ambient session, so
// that agent's MCP connection binds to it (store.ActiveAmbientByAgentProcess).
// It runs on every start, including an empty identity from an older client: a
// session resumed there must stop naming the process it ran in before.
// Best-effort like the rest of the hook: a failure only costs the automatic
// binding, and the connection falls back to the ambient inference it always had.
// A family-shaped restricted account's session is stamped by stampTree
// instead, with the process the daemon picks.
func (h *Handler) stampAgentProcess(ctx context.Context, client Client, sessionID, proc string) {
	if err := store.SetSessionAgentProcess(ctx, h.db, sessionID, proc); err != nil {
		h.recordHookError(ctx, "ambient-agent-process", client, err)
	}
}

// completeClaudeSessions completes every active session owned by the ending
// client's full external identity: its ambient row (findings and final model
// harvested from the transcript) plus any explicit session_start linked to that
// client/id pair. Because a graceful SessionEnd is a KNOWN end, these close
// immediately rather than waiting out the idle TTL -- the reaper is only for
// sessions we get no end signal for. Task claims are released. When nothing is
// active (an explicit session_end already ran, or the reaper expired the
// session while its conversation stayed open) it completes nothing and records
// only the token counts, on the conversation's ambient row (usageAfterEnd).
// Never errors: the hook must always 200.
//
// metadataOnly completes a session recorded in a locked project before any
// approval: status, claims and leases only -- no transcript is read for it and
// no findings are written into it.
//
// Which row takes the harvest is where the conversation's record goes
// (store.RecordDestinationOf, route.go): its ambient row, as always, and
// always when that row is in an isolated project; or, once it bound itself to
// an isolated project with session_start, the session there -- also when that
// session is no longer active -- with a pointer left on the ambient row; or,
// its links reaching more than one isolated project, no row at all.
// notice is the one line for a harvest that landed nowhere, "" otherwise.
//
// outlived is an end whose session's process is gone (tree.go): it completes
// the sessions, and harvests only into a row that has no findings at all.
func (h *Handler) completeClaudeSessions(ctx context.Context, client Client, p endPayload, metadataOnly, outlived bool) (notice string) {
	if h.db == nil || p.SessionID == "" {
		return ""
	}
	sessions, err := store.ActiveSessionsByExternalIdentity(
		ctx, h.db, client.externalIdentity(), p.SessionID)
	if err != nil {
		h.recordHookError(ctx, "session-end-lookup", client, err)
		return ""
	}
	if len(sessions) == 0 {
		// Nothing active to complete (an explicit session_end already ran, or the
		// reaper expired the session while its conversation stayed open). Only
		// the token counts are still the end's to record, on that ambient row;
		// nothing else is harvested, so a remote end records a skipped capture
		// only for a conversation that has a row to count into.
		h.usageAfterEnd(ctx, client, p, metadataOnly)
		return ""
	}

	now := time.Now().UTC()
	// A one-turn Claude session can start before its transcript has an assistant
	// entry and end before another UserPromptSubmit gives setAmbientModel a chance
	// to sniff it. SessionEnd is the last reliable point at which the complete
	// transcript exists. Apply the final main-thread model to the ambient row and
	// any linked explicit session; an empty sniff preserves their prior values.
	// Every transcript read below is a read of the AGENT's disk. When the agent
	// is on another machine the daemon has no transcript to read, and the path it
	// would open belongs to someone else, so the session completes with whatever
	// the client already told us and the skips are recorded.
	host := h.hostOf(p.Identity)
	// Under peer_auth the transcript is never opened here: `seam hook
	// session-end` read it and pushed the same three values (pushed.go), which
	// land exactly where the daemon's own read would have put them.
	push := p.Capture
	pushed := !metadataOnly && push != nil
	localDisk := !metadataOnly && push == nil && h.localDiskOK(ctx, "session-end-transcript", client, host)
	finalModel := ""
	switch {
	case client == ClientClaudeCode && localDisk:
		finalModel = transcriptModel(p.TranscriptPath)
	case pushed:
		finalModel = push.Model
	}
	// The harvest: read once, lazily, only when a row takes it. Absent pushed
	// findings are the daemon's own default for a transcript with nothing to
	// harvest.
	harvested := ""
	harvest := func() string {
		if harvested == "" {
			if pushed {
				harvested = cmp.Or(push.Findings, harvestFallback)
			} else {
				harvested = harvestFindings(p.TranscriptPath)
			}
		}
		return harvested
	}
	// Where the conversation's record goes decides which row takes the
	// harvest. It is read only for an end that harvests; one that cannot be
	// read harvests nothing anywhere, rather than guess.
	harvesting, unread := localDisk || pushed, false
	var dest store.RecordDestination
	if harvesting {
		if dest, err = store.RecordDestinationOf(ctx, h.db, client.externalIdentity(), p.SessionID); err != nil {
			h.recordHookError(ctx, "session-end-record-destination", client, err)
			harvesting, unread = false, true
		}
	}
	// A link takes the harvest only where the caller may write it (linkTakes);
	// one whose findings the agent wrote itself keeps them, with nothing to say.
	linkOK := false
	if harvesting && dest.Kind == store.RecordDestLink && hookFindings(dest.Session.Findings) &&
		(!outlived || strings.TrimSpace(dest.Session.Findings) == "") {
		linkOK, notice = h.linkTakes(ctx, client, p.SessionID, dest.Session, "this conversation's findings")
	}
	// isolation.requests: the harvest goes to the conversation's home, its
	// ambient row -- after a move, the child -- only where the clearance clears
	// it (homeRefused). Refused, the row takes the not-recorded line instead,
	// and the hook answers with the notice. A family-shaped restricted
	// account's conversation is judged so whatever the switch says
	// (judgesClearance).
	unrecorded, homeShut := "", false
	if harvesting && h.judgesClearance(ctx) {
		if home, ok := dest.Home(); ok {
			if refusal, line := h.homeRefused(ctx, client, p.SessionID, home, "this conversation's findings"); refusal != "" {
				notice, unrecorded, homeShut = refusal, line, true
			}
		}
	}
	// The token counts, once for the conversation and before any row
	// completes (an active ambient row takes them as a heartbeat): metadata,
	// they land on its ambient row wherever the findings go, also when that
	// row is not among the active ones (session_end ended it while a linked
	// session is still open).
	if localDisk || pushed {
		h.harvestEndUsage(ctx, client, p.SessionID, p.TranscriptPath, push, localDisk, now)
	}
	for _, sess := range sessions {
		// UpdateSession deliberately does not write model (the live model setter is
		// targeted so another lifecycle write cannot clobber it). Stamp while the
		// row is still active, then mirror the successful value into sess so the
		// session.ended event immediately projects the same attribution.
		if finalModel != "" {
			if err := store.SetSessionModel(ctx, h.db, sess.ID, finalModel); err != nil {
				h.recordHookError(ctx, "session-end-model", client, err, "session", sess.ID)
			} else {
				sess.Model = finalModel
			}
		}
		sess.Status = core.SessionCompleted
		sess.UpdatedAt = now
		// Unrouted, the ambient row takes the harvest and explicit sessions keep
		// their session_update findings, as always (endFindings).
		took := sess.Ambient && !unread
		switch {
		case outlived && strings.TrimSpace(sess.Findings) != "":
			took = false // what is there stays
		case harvesting && homeShut && sess.Ambient:
			// The home may not take it: the not-recorded line (none when the
			// clearance could not be read, and the row keeps its findings).
			if unrecorded != "" {
				sess.Findings = unrecordedFindings(sess.Findings, unrecorded)
			}
			took = false
		case harvesting:
			findings, t, ok := endFindings(dest, linkOK, sess, harvest)
			// The harvest is the conversation's own text: the row that takes
			// it carries its stamps (stamp.go), or keeps what it had.
			if t && !h.stampFindings(ctx, client, p.SessionID, sess) {
				ok, t = false, false
			}
			if ok {
				sess.Findings = findings
			}
			took = t
		}
		if err := store.UpdateSession(ctx, h.db, sess); err != nil {
			h.recordHookError(ctx, "session-end-complete", client, err, "session", sess.ID)
			continue
		}
		h.endedSession(ctx, client, sess, p.Reason, took, now)
	}
	switch {
	case !harvesting:
	case dest.Kind == store.RecordDestWithheld:
		notice = withheldNotice("this conversation's findings", dest.Fenced)
	case linkOK && !slices.ContainsFunc(sessions, func(s core.Session) bool { return s.ID == dest.Session.ID }):
		h.harvestEndedLink(ctx, client, p.SessionID, dest.Session, p.Reason, harvest, now)
	}
	return notice
}

// endedSession closes out one session a SessionEnd completed: its task claims
// and repo locks are released, it leaves the message board's channels with
// what waited for it there expired, its leases on locked projects end, and its
// session.ended event is recorded under its own project. took is whether it
// took the conversation's harvest; the event carries the findings it ended
// with, so a row the harvest skipped never carries the harvest's text.
func (h *Handler) endedSession(ctx context.Context, client Client, sess core.Session, reason string, took bool, now time.Time) {
	released, rerr := store.ReleaseClaimsForSession(ctx, h.db, sess.ID, now)
	if rerr != nil {
		h.recordHookError(ctx, "session-end-release-claims", client, rerr, "session", sess.ID)
	}
	locksReleased, kerr := store.ReleaseRepoLocksForSession(ctx, h.db, sess.ID, now)
	if kerr != nil {
		h.recordHookError(ctx, "session-end-release-locks", client, kerr, "session", sess.ID)
	}
	if _, _, berr := store.EndBoardSession(ctx, h.db, sess.ID, now); berr != nil {
		h.recordHookError(ctx, "session-end-board", client, berr, "session", sess.ID)
	}
	// Its board conversations end with it (session_ended), each recorded.
	h.recordBoardConversationEnds(ctx, client, now)
	if h.revokeLeases != nil {
		if _, lerr := h.revokeLeases(ctx, sess.ID); lerr != nil {
			h.recordHookError(ctx, "session-end-revoke-leases", client, lerr, "session", sess.ID)
		}
	}
	payload := map[string]any{
		"ambient": sess.Ambient, "harvested": took, "linked": !sess.Ambient,
		"reason": reason, "claims_released": released,
		"findings": events.Truncate(sess.Findings, h.maxEventChars),
	}
	if locksReleased > 0 {
		payload["locks_released"] = locksReleased
	}
	h.recordSession(ctx, core.EventSessionEnded, sess, payload)
}

// harvestEndedLink gives the conversation's harvest to the isolated session
// its record goes to when that session is no longer active -- the idle reaper
// expired it, or an earlier end of this resumed conversation completed it --
// and ends it. The caller has judged that it may (linkTakes) and that its
// findings are the hooks' own; findings the agent wrote in the meantime are
// kept (store.LinkUpdateFindings is a compare-and-set). The harvest carries
// the conversation's stamps (externalSessionID names it), or does not land.
func (h *Handler) harvestEndedLink(ctx context.Context, client Client, externalSessionID string, link core.Session, reason string, harvest func() string, now time.Time) {
	if !h.stampFindings(ctx, client, externalSessionID, link) {
		return
	}
	ended, ok, err := store.LinkUpdateFindings(ctx, h.db, link.ID, link.Findings, harvest(), true, now)
	if err != nil {
		h.recordHookError(ctx, "session-end-link-harvest", client, err, "session", link.ID)
	}
	if ok {
		h.endedSession(ctx, client, ended, reason, true, now)
	}
}

// foreignSession reports whether the agent session a hook names belongs to a
// project the caller's OS account may not write, or to another principal
// (peer_auth). A hook identifies its session only by the client's session id,
// which travels in the body; under peer_auth that id must not be enough to act
// on -- resume, re-scope, complete, harvest into, or attribute to -- such a
// session. The callers blank the id instead, so every session-touching step
// downstream no-ops and the hook still answers. A lookup failure fails closed.
// With peer_auth off it is false without touching the database. A session in a
// project the owner has locked counts as foreign here too: every content path
// (plan capture, subagent reports, a taint mark, a Codex harvest) refuses it
// until the owner approves.
func (h *Handler) foreignSession(ctx context.Context, client Client, externalID string) bool {
	reach, _ := h.sessionReachOf(ctx, client, externalID)
	return reach != reachOK
}

// sessionReach is how far a hook may act on the session it names.
type sessionReach uint8

const (
	// reachOK: the caller may write the session's project (always, with
	// peer_auth off).
	reachOK sessionReach = iota
	// reachLocked: the owner's own session in a project it is locked out of
	// (peer_auth, no lease) -- recorded there metadata only, so a hook
	// may heartbeat, stamp and complete it, and write nothing into it.
	reachLocked
	// reachForeign: a session the caller may not act on -- one in a project it
	// may not write, or one another principal started (a restricted account's
	// for the owner, the owner's for a restricted account) -- or a lookup that
	// failed.
	reachForeign
	// reachEnded: a session of the caller's account whose agent process ended
	// (familyReach). Only a SessionEnd is answered it, and only to complete
	// the session.
	reachEnded
)

// sessionReachOf judges every session the hook's id names (its ambient row and
// any explicit session linked to it) against the caller's View: the farthest
// out of them decides. lockedProject is the ambient row's project when that
// row is the locked one. With peer_auth off it is reachOK without touching the
// database.
//
// A session another principal started is foreign whatever its project
// (access.SessionAccountOK): a restricted account and the owner both write an
// open project, and the project alone would let either act in the other's
// session. A restricted account's own session in an open project it reaches
// is reachOK (View.Writable).
//
// A family-shaped restricted account's sessions are its process trees', not
// the account's (familyReach). A hook that names one its own tree does not
// run, or one that is not on record, still speaks as that conversation as far
// as the daemon can tell, so what the conversation holds is carried to the
// caller's tree first (speaksAs).
func (h *Handler) sessionReachOf(ctx context.Context, client Client, externalID string) (reach sessionReach, lockedProject string) {
	return h.sessionReachFor(ctx, client, externalID, useAct)
}

// sessionReachFor is sessionReachOf for what the hook wants of the session.
func (h *Handler) sessionReachFor(ctx context.Context, client Client, externalID string, use sessionUse) (reach sessionReach, lockedProject string) {
	v, ok := access.FromContext(ctx)
	if !ok || h.db == nil || strings.TrimSpace(externalID) == "" {
		return reachOK, ""
	}
	reader, shaped := h.marks.Reader(ctx, "")
	reach, lockedProject, own := h.sessionReachIn(ctx, client, externalID, use, v, reader, shaped)
	// A start is recorded whole by markStart; a detached sender speaks as no
	// one.
	if shaped && !own && (use == useAct || use == useEnd) && !h.speaksAs(ctx, client, externalID) {
		return reachForeign, ""
	}
	return reach, lockedProject
}

// sessionReachIn judges the sessions externalID names for sessionReachFor.
// own is whether the conversation's ambient row names a process of the
// caller's chain.
func (h *Handler) sessionReachIn(ctx context.Context, client Client, externalID string, use sessionUse,
	v access.View, reader approval.Reader, shaped bool) (reach sessionReach, lockedProject string, own bool) {
	var ambientRow core.Session // the conversation's ambient row, once found below
	ambientID := ""
	judge := func(sess core.Session) sessionReach {
		project := sess.ProjectSlug
		switch {
		case !access.SessionAccountOK(ctx, sess.Account):
			return reachForeign
		case v.Writable(project) && shaped:
			return h.familyReach(ctx, reader, sess, ambientRow, use)
		case v.Writable(project):
			// A session holding a lease or a read grant is its own tree's to
			// end: another process naming its id would revoke that access.
			if h.holdsAccess(ctx, sess.ID) && !h.treeOwns(ctx, v, sess, ambientID) {
				return reachForeign
			}
			return reachOK
		case v.Locked(project) && h.sessionInChain(ctx, v, sess.ID):
			return reachLocked
		default:
			return reachForeign
		}
	}
	ambient, found, err := store.AmbientSessionByExternalIdentity(ctx, h.db, client.externalIdentity(), externalID)
	if err != nil {
		h.recordHookError(ctx, "peer-auth-session-lookup", client, err)
		return reachForeign, "", false
	}
	if found {
		reach = judge(ambient)
		if reach == reachLocked {
			lockedProject = ambient.ProjectSlug
		}
		own = shaped && h.sessionInChain(ctx, v, ambient.ID)
		if reach == reachForeign {
			return reachForeign, "", own
		}
		ambientID, ambientRow = ambient.ID, ambient
	}
	linked, err := store.ActiveSessionsByExternalIdentity(ctx, h.db, client.externalIdentity(), externalID)
	if err != nil {
		h.recordHookError(ctx, "peer-auth-session-lookup", client, err)
		return reachForeign, "", false
	}
	for _, sess := range linked {
		switch judge(sess) {
		case reachForeign:
			return reachForeign, "", own
		case reachLocked:
			reach = reachLocked
		case reachEnded:
			reach = reachEnded
		}
	}
	return reach, lockedProject, own
}

// sessionInChain reports whether the agent process stamped on session id is
// in the caller's kernel-verified chain: whether a session in a project locked
// to the caller is the caller's own pre-approval session. Only then may its
// hooks act on it (complete it, refuse its capture with the notice); a hook
// from any other tree -- a sibling, an orphan, a TCP caller, which has no
// chain -- that names it is foreign, or it could end another tree's leased
// session and revoke its lease. A failed lookup is foreign too.
func (h *Handler) sessionInChain(ctx context.Context, v access.View, id string) bool {
	chain := v.Principal().Chain
	if len(chain) == 0 {
		return false
	}
	procs, err := store.SessionAgentProcesses(ctx, h.db, []string{id})
	if err != nil {
		return false
	}
	stamped := procs[id].AgentProcess
	if stamped == "" {
		return false
	}
	for _, tok := range chain {
		if tok.AgentID() == stamped {
			return true
		}
	}
	return false
}

// treeOwns reports whether sess is the caller's own tree's session
// (sessionInChain). With isolation.requests on, an explicit session the
// conversation linked with session_start -- which nothing stamps with an agent
// process -- is the tree's own when the conversation's ambient row (ambientID,
// "" when none was found) is: it carries the row's external identity, so only
// the tree running that row may end it, and a lease or grant it holds no longer
// blanks its conversation's every hook.
func (h *Handler) treeOwns(ctx context.Context, v access.View, sess core.Session, ambientID string) bool {
	if h.sessionInChain(ctx, v, sess.ID) {
		return true
	}
	return !sess.Ambient && ambientID != "" && h.readGrantsOn(ctx) && h.sessionInChain(ctx, v, ambientID)
}

// holdsAccess reports whether session id holds a live lease or read grant. A
// lookup that fails counts as holding one, so the caller refuses.
func (h *Handler) holdsAccess(ctx context.Context, id string) bool {
	now := time.Now()
	if h.now != nil {
		now = h.now()
	}
	leases, err := store.AccessLeasesForSession(ctx, h.db, id, now)
	if err != nil || len(leases) > 0 {
		return true
	}
	grants, err := store.LiveAccessGrants(ctx, h.db, now)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(grants, func(g store.AccessGrant) bool { return g.SessionID == id })
}

// growsRepoMap reports whether a SessionStart may grow the repo->project map:
// for the owner and with peer_auth off, as always; never for a restricted local
// account (it cannot create projects -- the owner creates and maps them).
func growsRepoMap(ctx context.Context) bool {
	return access.AccountOf(ctx) == ""
}

// restrictedReaches reports whether a restricted account's cwd maps to a
// project it may work in: an open, unlocked project the map already places the
// cwd in (View.Writable). An unmapped cwd resolves to the global scope, which it
// may only read, a project its entry gives it to read only (View.ReadOnly) is
// no place for its session either, and a failed lookup fails closed. project
// is the project the cwd resolved to ("" when none did).
func (h *Handler) restrictedReaches(ctx context.Context, host, cwd string) (project string, ok bool) {
	if h.db == nil {
		return "", false
	}
	project, err := store.ResolveProjectForCWD(ctx, h.db, host, cwd)
	if err != nil {
		h.recordHookError(ctx, "ambient-project-resolve", "", err, "cwd", cwd)
		return "", false
	}
	return project, access.Writable(ctx, project)
}

// restrictedNotice is the SessionStart context for a restricted local account
// anywhere but an open project it reaches. It names no project: it reads the
// same in a confidential, sealed or locked project's repository as in a
// directory nothing maps, so it never tells the account which projects exist
// beyond its reach.
func restrictedNotice(account string) string {
	return "<seam-briefing>\nSeamless: this directory maps to no project account " + account + " may reach, " +
		"so this session is not recorded and Seamless refuses the writes it would place here; the global scope is " +
		"read-only for this account. " +
		"A restricted account works only in the owner's open projects: to work here with Seamless, the owner maps " +
		"this clone of an open project with `seamlessd map-repo --path <repo> --project <slug>`, and the next " +
		"session started in it is recorded.\n</seam-briefing>"
}

// restrictedNoticeFor is restrictedNotice, or for an account whose entry
// shapes its reach (access.ReachShaped) the wording that names no isolation
// state: it works only in the projects the owner gives it.
func restrictedNoticeFor(account string, shaped bool) string {
	if !shaped {
		return restrictedNotice(account)
	}
	return "<seam-briefing>\nSeamless: this directory maps to no project account " + account + " may reach, " +
		"so this session is not recorded and Seamless refuses the writes it would place here; this account does not " +
		"write the global scope. " +
		"It works only in the projects the owner gives it (project_list shows them): to work here with Seamless, the " +
		"owner maps this clone of one of them with `seamlessd map-repo --path <repo> --project <slug>`, and the next " +
		"session started in it is recorded.\n</seam-briefing>"
}

// restrictedReadOnlyNotice is the SessionStart context for a restricted local
// account whose cwd maps to a project its entry gives it to read only
// (access.ReadOnly, the open_read list): it reads that project, so the notice
// names it, and says the session is not recorded and nothing it writes goes
// there. It reads like restrictedNoticeFor's shaped words otherwise: no
// isolation state, and project_list for where it works.
func restrictedReadOnlyNotice(account, project string) string {
	return "<seam-briefing>\nSeamless: account " + account + " reads project " + project + " and does not write it, " +
		"so this session is not recorded and Seamless refuses the writes it would place here; this account does not " +
		"write the global scope either. Read " + project + " with project=" + project + " from a session in a project " +
		"this account writes (project_list shows them): to work in one with Seamless, start the agent in a clone the " +
		"owner maps to it.\n</seam-briefing>"
}

// lockedCWD reports the project a cwd resolves to when the owner has locked it
// and this connection holds no lease on it. A restricted local account never
// gets here: sessionStart answers it first (restrictedReaches), with a notice
// that names no project.
func (h *Handler) lockedCWD(ctx context.Context, host, cwd string) (project string, ok bool) {
	if _, on := access.FromContext(ctx); !on || h.db == nil {
		return "", false
	}
	project, err := store.ResolveProjectForCWD(ctx, h.db, host, cwd)
	if err != nil {
		return "", false
	}
	if access.Locked(ctx, project) {
		return project, true
	}
	return "", false
}

// ambientName constructs a collision-resistant display name for a NEW ambient
// session. It is never used to resolve lifecycle identity: store lookups use the
// full external id plus client. Existing legacy rows keep and return their
// historical names when resumed.
func ambientName(client Client, externalSessionID string) string {
	if externalSessionID == "" {
		return client.ambientPrefix()
	}
	prefix := externalSessionID
	if len(prefix) > ambientPrefixLen {
		prefix = prefix[:ambientPrefixLen]
	}
	digest := sha256.Sum256([]byte(externalSessionID))
	suffix := hex.EncodeToString(digest[:ambientDigestBytes])
	return client.ambientPrefix() + strings.ToLower(prefix) + "-" + suffix
}

// ambientNameIn is ambientName inside the caller's session namespace
// (access.QualifySessionName): a restricted account's ambient session is
// "<account>:cc/<handle>", the handle derived from the id its agent sent, as
// the owner's is. externalSessionID is the namespaced id
// (namespacedExternalID); the owner's names are exactly ambientName's.
func ambientNameIn(ctx context.Context, client Client, externalSessionID string) string {
	ns := access.SessionNamespace(ctx)
	if ns == "" {
		return ambientName(client, externalSessionID)
	}
	return access.QualifySessionName(ctx, ambientName(client, strings.TrimPrefix(externalSessionID, ns)))
}

// namespacedExternalID returns the session id a hook body names inside the
// caller's session namespace (access.QualifySessionName). A restricted
// account's agent ids are its own -- stored and looked up as "<account>:<id>"
// -- so an id another principal's agent holds reads exactly like a free one:
// it names, resumes and creates only the account's own ambient session. The
// owner's ids pass through exactly as sent. Every handler applies it once,
// right after decoding the body, so everything downstream sees one id.
func namespacedExternalID(r *http.Request, id string) string {
	return access.QualifySessionName(r.Context(), id)
}

// injectAmbientLine adds the "Seam session: cc/<handle> (ambient)" line to a briefing,
// placing it just before the closing tag, or wrapping a fresh minimal briefing
// when there was none. The line names the reading agent's own identity -- the
// value the briefing's "session=<your Seam session>" hints refer to -- and tells
// the agent the one thing it needs about binding.
//
// bound is whether the hook named the agent process. If it did, the agent's MCP
// connection names the same process and is bound to this session on its first
// call, so the line says no session_start is needed -- the misreading that sent
// agents into session_start with invented arguments. If it did not (an older
// client), the connection stays unbound and every call with several agents
// active is ambiguous, so the line gives the single call that fixes all of them:
// resuming this session by name binds the connection to it.
func injectAmbientLine(briefing, sessionName string, bound bool) string {
	line := "Seam session: " + sessionName + " (ambient) -- "
	if bound {
		line += "this agent's Seamless tool calls bind to it automatically; no session_start needed"
	} else {
		line += "if a tool reports an ambiguous scope, session, or agent, bind once with session_start name=" + sessionName
	}
	if briefing == "" {
		return "<seam-briefing>\n" + line + "\n</seam-briefing>"
	}
	const closeTag = "</seam-briefing>"
	if i := strings.LastIndex(briefing, closeTag); i >= 0 {
		head := strings.TrimRight(briefing[:i], "\n")
		return head + "\n" + line + "\n" + closeTag
	}
	return briefing + "\n" + line
}

func (h *Handler) userPromptSubmit(w http.ResponseWriter, r *http.Request) {
	if !verifyBearer(r, h.apiKey) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	client, ok := requireRequestClient(w, r)
	if !ok {
		return
	}
	body := readHookBody(w, r)
	p := decodePrompt(client, body)
	p.SessionID = namespacedExternalID(r, p.SessionID)
	if p.UserPrompt == "" {
		// The Diary's mid-session harvest needs no prompt text
		// (askLiveUsageBare); with the Diary off it looks nothing up.
		ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
		defer cancel()
		readUsage := h.askLiveUsageBare(ctx, w, client, p)
		h.writeContextResponse(r.Context(), w, "UserPromptSubmit", "user-prompt-submit",
			client, p.SessionID, "", "", false, nil)
		if readUsage != nil {
			readUsage()
		}
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()
	p.Capture = h.pushedCapture(ctx, client, body)
	// A session in a locked project is kept for what this hook does to it --
	// the heartbeat, the model, the injection's attribution -- all metadata;
	// the recall below reads by cwd, and a locked cwd recalls nothing.
	named := p.SessionID
	reach, _ := h.sessionReachOf(ctx, client, p.SessionID)
	if reach == reachForeign {
		p.SessionID = ""
	}

	// An earlier install's http UserPromptSubmit hook sends no identity: no
	// seam process computed one for it. The ambient session the SessionStart
	// hook already created carries the host, the same for either shape, and
	// that is the honest source here -- guessing "local" would read a remote
	// agent's transcript path off this machine.
	amb, ambFound := h.ambientRow(ctx, client, p.SessionID)
	p.Host = amb.Host

	h.touchAmbient(ctx, client, p.SessionID)
	h.setAmbientModel(ctx, client, p.Host, p.SessionID, pushedModel(p.Model, p.Capture), p.TranscriptPath)

	// The recall reads where the conversation works: the cwd's project, as
	// always, or -- isolation.requests on -- its home plus the targets of its
	// live grants (conversationScope).
	var (
		out         string
		injectedIDs []string
		err         error
	)
	readable := func() bool { return h.mayReadCWD(ctx, client, named, p.Host, p.CWD, "user-prompt-submit") }
	if home, also, ok := h.conversationScope(ctx, client, p.SessionID); ok {
		out, injectedIDs, err = h.retrieve.ProjectPromptRecall(ctx, home, also, p.UserPrompt)
		readable = func() bool {
			return h.mayRead(ctx, client, named, append([]string{home}, also...), "user-prompt-submit")
		}
	} else {
		out, injectedIDs, err = h.retrieve.PromptRecall(ctx, p.Host, p.CWD, p.UserPrompt)
	}
	if err != nil {
		h.recordHookError(ctx, "prompt-recall", client, err)
		out, injectedIDs = "", nil
	}
	// A family-shaped restricted account's recall counts against its process
	// tree before it is answered, or is not answered (tree.go).
	if out != "" && !readable() {
		out, injectedIDs = "", nil
	}
	if out == "" {
		// A recall miss: capture the prompt as its own hook.prompt event so the
		// Interactions feed can show "why didn't recall fire?" cases.
		h.recordHookPrompt(ctx, client, p.SessionID, p.UserPrompt)
	}
	recalled := out != ""
	// A claim the conversation lost since it was last told (claimNotice, once),
	// a repo lock whose holder changed since it was last told (repoLockNotice,
	// once per change), and a lease of this session's ending within
	// access.ExpiryWarning: the injection leads with them -- what was lost,
	// who holds the lock now, or when access ends and how to ask again.
	// The message board's messages waiting for the conversation (board.go)
	// follow the notices, ahead of the recall; a recap of the messages tool
	// results carried since the last prompt joins the notices.
	recap, messages := h.boardMessages(ctx, client, p.SessionID, reach, true)
	notice := joinNotices(h.claimNotice(ctx, client, p.SessionID, reach),
		h.repoLockNotice(ctx, client, p.SessionID, amb, ambFound, reach),
		h.expiryNotice(ctx, h.ambientSessionID(ctx, client, p.SessionID)), recap)
	out = leadWith(messages, out)
	if notice != "" {
		out = leadWith(injectNotice("", notice), out)
	}
	// The Diary's mid-session harvest (usage_live.go): while the feature is
	// on, at most once per usageLiveInterval, the conversation's usage is kept
	// current -- asked of `seam hook` in a header, or read by the daemon once
	// it has answered. With the Diary off it asks, reads and writes nothing.
	readUsage := h.askLiveUsage(ctx, w, client, p, amb, ambFound, reach)
	h.writeContextResponse(ctx, w, "UserPromptSubmit", "user-prompt-submit", client,
		p.SessionID, p.UserPrompt, out, recalled, injectedIDs)
	if readUsage != nil {
		readUsage()
	}
}

// recordInjection logs a retrieval.injected event carrying the exact text that
// was injected, so the console can show what an agent actually received. itemIDs
// are the memory ULIDs surfaced by this injection; recording them (as the recall
// tool does) feeds the read-after-inject funnel so the auto-briefing counts, not
// just recall-tool hits. The event is stamped with the ambient session's seamless
// ULID and project (best-effort) so the Interactions feed can group it under the
// right agent; the Claude session id still rides in the payload. prompt (empty for
// SessionStart) is the user turn that triggered a recall injection; content is the
// full emitted block, stored verbatim with bounded cap metadata.
//
// With isolation.requests on the event is filed where the conversation's record
// goes (eventRef), and where that is nowhere it keeps the ids and sizes of what
// was injected and none of the text: no prompt, an empty content, and
// text_withheld.
//
// The write runs behind the answer (recordBehind); where it is filed is looked
// up before it (eventRefFor).
func (h *Handler) recordInjection(ctx context.Context, hook string, client Client, claudeSessionID, prompt string, prepared preparedHookContext, itemIDs []string) {
	if h.events == nil {
		return
	}
	ref := h.eventRefFor(ctx, client, claudeSessionID)
	h.recordBehind(ctx, func(ctx context.Context) {
		sessionID, project, bare := ref(ctx)
		h.recordInjectionAt(ctx, hook, client, claudeSessionID, prompt, prepared, itemIDs, sessionID, project, bare)
	})
}

// recordInjectionIn is recordInjection filed under the given session and
// project: a routed plan capture's injection (planCaptureContext) carries what
// the isolated project's recall surfaced, so it is filed under the session
// there (captureRef), never under the ambient row. Its caller runs it, and
// the lookup that names the session, in record.
func (h *Handler) recordInjectionIn(ctx context.Context, hook string, client Client, claudeSessionID, prompt string, prepared preparedHookContext, itemIDs []string, sessionID, project string) {
	h.recordInjectionAt(ctx, hook, client, claudeSessionID, prompt, prepared, itemIDs, sessionID, project, false)
}

// recordInjectionAt is recordInjectionIn, bare when the event must carry none
// of the conversation's text (recordInjection).
func (h *Handler) recordInjectionAt(ctx context.Context, hook string, client Client, claudeSessionID, prompt string, prepared preparedHookContext, itemIDs []string, sessionID, project string, bare bool) {
	if h.events == nil {
		return
	}
	if bare {
		prompt, prepared.content = "", ""
	}
	// A post-assembly cap can remove memory lines without retaining a structured
	// id-to-line map, so on truncation the list is a superset of what reached the
	// model -- item_ids_exact records that. The ids are still credited, because
	// item_ids is the only source of last_injected_at (store.RebuildRetrievalStats),
	// which feeds store.StaleMemories and the gardener's archive proposals.
	// Dropping them makes an actively injected memory read as never injected and
	// proposes archiving it; over-crediting a trimmed line merely keeps it alive
	// one more staleness cycle. Err toward the recoverable direction.
	originalItemCount := len(itemIDs)
	itemIDsExact := !prepared.truncated || originalItemCount == 0
	payload := map[string]any{
		"hook": hook, "claude_session_id": claudeSessionID,
		"external_client":           client.externalIdentity(),
		"content":                   prepared.content,
		"item_ids":                  itemIDs,
		"item_ids_exact":            itemIDsExact,
		"original_item_count":       originalItemCount,
		"original_estimated_tokens": prepared.originalEstimatedTokens,
		"emitted_estimated_tokens":  prepared.emittedEstimatedTokens,
		"truncated":                 prepared.truncated,
	}
	if prompt != "" {
		payload["prompt"] = events.Truncate(prompt, h.maxEventChars)
	}
	if bare {
		payload["text_withheld"] = true
	}
	if _, err := h.events.Record(ctx, core.Event{
		Kind:        core.EventInjected,
		SessionID:   sessionID,
		ProjectSlug: project,
		Payload:     payload,
	}); err != nil {
		h.recordHookError(ctx, "record-injection", client, err)
	}
}

// recordHookPrompt logs a hook.prompt event for a UserPromptSubmit that matched
// no memory -- the recall-miss case. Matched prompts ride on the retrieval.injected
// event instead (no duplicate row), so BuildRetrievalReport (which counts injected
// rows) is unaffected. Session stamping mirrors recordInjection; a prompt
// whose conversation's record goes nowhere (isolation.requests, eventRef) is
// not recorded at all, as the event would be the prompt and nothing else.
// The write runs behind the answer (recordBehind); where it is filed is looked
// up before it (eventRefFor).
func (h *Handler) recordHookPrompt(ctx context.Context, client Client, claudeSessionID, prompt string) {
	if h.events == nil || prompt == "" {
		return
	}
	ref := h.eventRefFor(ctx, client, claudeSessionID)
	h.recordBehind(ctx, func(ctx context.Context) {
		sessionID, project, bare := ref(ctx)
		if bare {
			return
		}
		if _, err := h.events.Record(ctx, core.Event{
			Kind:        core.EventHookPrompt,
			SessionID:   sessionID,
			ProjectSlug: project,
			Payload: map[string]any{
				"hook": "user-prompt-submit", "claude_session_id": claudeSessionID,
				"external_client": client.externalIdentity(),
				"prompt":          events.Truncate(prompt, h.maxEventChars), "matched": false,
			},
		}); err != nil {
			h.recordHookError(ctx, "record-hook-prompt", client, err)
		}
	})
}

// touchAmbient heartbeats the ambient session for a client's full external
// identity, keeping it live for the idle reaper. Every hook that carries
// a session id is proof the agent is alive, so prompt/tool hooks bump updated_at
// between the MCP tool calls that heartbeat it via the connection binding --
// covering a long, quiet turn that makes no seamless MCP calls. Best-effort: a
// no-op when the DB or id is absent, or the session is not active. No answer
// waits for it (recordBehind).
func (h *Handler) touchAmbient(ctx context.Context, client Client, claudeSessionID string) {
	if h.db == nil || claudeSessionID == "" {
		return
	}
	now := time.Now().UTC()
	h.recordBehind(ctx, func(ctx context.Context) {
		if err := store.TouchAmbientSession(ctx, h.db, client.externalIdentity(), claudeSessionID, now); err != nil {
			h.recordHookError(ctx, "ambient-heartbeat", client, err)
		}
	})
}

// setAmbientModel records which LLM powers the ambient session's agent, stored
// verbatim as the provider names it ("claude-fable-5", "gpt-5.5"). Codex hook
// payloads carry the model directly; Claude Code's do not, so its sessions
// fall back to tail-sniffing the transcript for the last main-thread assistant
// entry's model id. Called on session-start, every prompt, and stop; SessionEnd
// performs one final transcript sniff before freezing the row. A mid-session
// model switch therefore updates the row (SetAmbientSessionModel no-ops when the
// value is unchanged). Best-effort by the package's never-block contract:
// nothing sniffable leaves the previous attribution in place, a store error only
// logs, and no answer waits for the write (recordBehind).
func (h *Handler) setAmbientModel(ctx context.Context, client Client, host, claudeSessionID, model, transcriptPath string) {
	if h.db == nil || claudeSessionID == "" {
		return
	}
	model = strings.TrimSpace(model)
	// A model the client STATED is good from any machine; sniffing one out of a
	// transcript means opening a file, so that half is host-gated.
	if model == "" && client == ClientClaudeCode && h.modelSniffOK(ctx, client, host, claudeSessionID) {
		model = transcriptModel(transcriptPath)
	}
	if model == "" {
		return
	}
	h.recordBehind(ctx, func(ctx context.Context) {
		if err := store.SetAmbientSessionModel(ctx, h.db, client.externalIdentity(), claudeSessionID, model); err != nil {
			h.recordHookError(ctx, "ambient-model", client, err)
		}
	})
}

// ambientRef resolves the ambient session for a client's full external identity
// to its Seamless ULID and project, best-effort. It returns
// empty strings when the DB is absent, the id is empty, or no such session exists
// -- the event then carries no session attribution rather than failing the hook.
func (h *Handler) ambientRef(ctx context.Context, client Client, claudeSessionID string) (sessionID, project string) {
	if h.db == nil || claudeSessionID == "" {
		return "", ""
	}
	sess, ok, err := store.AmbientSessionByExternalIdentity(
		ctx, h.db, client.externalIdentity(), claudeSessionID)
	if err != nil {
		h.recordHookError(ctx, "ambient-ref-lookup", client, err)
		return "", ""
	}
	if !ok {
		return "", ""
	}
	return sess.ID, sess.ProjectSlug
}

// ambientModel returns the model recorded on the client's ambient session, or
// "" when unknown (no DB, no id, no session, or a lookup failure -- logged, per
// ambientRef). Plan capture stamps it onto the notes it writes.
func (h *Handler) ambientModel(ctx context.Context, client Client, claudeSessionID string) string {
	if h.db == nil || claudeSessionID == "" {
		return ""
	}
	sess, ok, err := store.AmbientSessionByExternalIdentity(
		ctx, h.db, client.externalIdentity(), claudeSessionID)
	if err != nil {
		h.recordHookError(ctx, "ambient-model-lookup", client, err)
		return ""
	}
	if !ok {
		return ""
	}
	return sess.Model
}

// ambientDisplayName returns the stored human handle for an ambient identity,
// preserving a legacy pre-digest name in provenance. Before a row exists (or on
// a best-effort lookup failure), it falls back to the deterministic new-name
// constructor; neither path is used for lifecycle mutation.
func (h *Handler) ambientDisplayName(ctx context.Context, client Client, externalSessionID string) string {
	if externalSessionID == "" {
		return client.ambientPrefix() + "unknown"
	}
	if h.db != nil {
		sess, ok, err := store.AmbientSessionByExternalIdentity(
			ctx, h.db, client.externalIdentity(), externalSessionID)
		if err != nil {
			h.recordHookError(ctx, "ambient-display-name-lookup", client, err)
		} else if ok {
			return sess.Name
		}
	}
	return ambientNameIn(ctx, client, externalSessionID)
}

// hostOf resolves the machine a hook call speaks for: the host the client sent,
// or this daemon's own when it sent none. An older `seam` sends no host and can
// only be talking to a daemon on its own box, so treating absent as local is
// what keeps every existing install byte-for-byte unchanged.
func (h *Handler) hostOf(id hookIdentity) string {
	if host := strings.ToLower(strings.TrimSpace(id.Host)); host != "" {
		return host
	}
	return h.localHost
}

// featureOn resolves an optional feature live, like every other surface: the
// file/env base with the console's stored override over it, so a toggle needs
// no restart. A failed read keeps the last good override (effectiveFeatures).
func (h *Handler) featureOn(ctx context.Context, key features.Key) bool {
	return features.Enabled(h.effectiveFeatures(ctx), key)
}

// effectiveFeatures is the optional features featureOn reads: the file/env
// base with the console's stored override over it. A read that fails keeps
// the handle's last good override (store.LiveFeaturesConfig): falling back to
// the file/env config would turn off, for that request, a feature the owner
// turned on only in the console. With nothing read or saved yet, the base.
func (h *Handler) effectiveFeatures(ctx context.Context) config.Features {
	cfg, _, err := store.LiveFeaturesConfig(ctx, h.db, h.features)
	if err != nil {
		h.logger.Warn("hooks: features override unreadable", "error", err)
	}
	return cfg
}

// readGrantsOn reports whether access requests are on for this hook: the
// config's isolation.requests (Config.ReadGrants), or the family_fences
// feature, read live like featureOn (features.RequestsOn), so the console's
// toggle applies from the next hook without a restart.
func (h *Handler) readGrantsOn(ctx context.Context) bool {
	if h.readGrants || h.db == nil {
		return h.readGrants
	}
	return features.RequestsOn(h.readGrants, h.effectiveFeatures(ctx))
}

// identity builds the store's placement input from a SessionStart payload. The
// roots come from the client, which is the only process that can see them; the
// daemon fills them in from its own disk only for its own host (see
// store.RegisterProjectForCWD).
func (p hookPayload) identity(host string) store.CWDIdentity {
	return store.CWDIdentity{
		Host:     host,
		CWD:      p.CWD,
		RepoRoot: p.Identity.RepoRoot,
		MainRoot: p.Identity.MainRoot,
		Origin:   p.Identity.Origin,
	}
}

// sameHost reports whether a hook's machine is this daemon's, which is the
// precondition for reading any path the agent named. An empty host is an older
// client (see hostOf) and counts as local.
//
// It is a HOST check and deliberately not a "does the file exist" check: two
// devices with the same username and home layout produce the same transcript and
// plan-file paths, so a missing-file test would sometimes find a real file --
// the wrong one -- and capture another machine's session as this one's.
func (h *Handler) sameHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "" || host == h.localHost
}

// localDiskOK reports whether the daemon may read the agent's filesystem for
// this hook, recording the skip when it may not. what is a stable curated label
// for the capture being skipped (the aggregation key, like a hook.error stage);
// the host rides in the payload.
//
// Under peer_auth the answer is always no. The daemon then runs as its own OS
// account, so every path a hook names is a path some OTHER account chose -- and
// the daemon can read its own data directory. A transcript_path, plan file or
// rollout pointing (or symlinked) into it would have the daemon read a locked
// project's files and file the result as the caller's findings or notes: the
// confused deputy the whole boundary exists to rule out. Nothing is opened, and
// nothing is recorded per call either (it would be every call). The captures
// this skips are made by `seam hook` instead, which runs as the owner beside
// the agent, and pushed in the hook body (pushed.go): the daemon still opens
// nothing.
func (h *Handler) localDiskOK(ctx context.Context, what string, client Client, host string) bool {
	if _, peerAuth := access.FromContext(ctx); peerAuth {
		h.logger.Debug("hooks: peer_auth, skipping agent-disk capture", "what", what)
		return false
	}
	if h.sameHost(host) {
		return true
	}
	h.recordRemoteSkip(ctx, what, client, host)
	return false
}

// recordRemoteSkip records that a daemon-side filesystem capture was skipped
// because the agent is on another machine. It is INFO, not a warning: on a
// shared daemon this is the design working, and the event exists so doctor and
// the console can say plainly what a remote device does not get.
func (h *Handler) recordRemoteSkip(ctx context.Context, what string, client Client, host string) {
	h.logger.Info("hooks: remote host, skipping local capture", "what", what, "host", host)
	if h.events == nil {
		return
	}
	payload := map[string]any{"stage": "remote-host-skip", "what": what, "host": host}
	if client != "" {
		payload["client"] = client.externalIdentity()
	}
	h.record(ctx, func(ctx context.Context) {
		if _, err := h.events.Record(ctx, core.Event{
			Kind: core.EventHookError, Payload: payload,
		}); err != nil {
			h.logger.Debug("hooks: record remote-host skip", "what", what, "error", err)
		}
	})
}

// gitHead is the capture stamp's commit hash, gated on the agent's machine. A
// remote agent's repo is not on this disk, and a same-named checkout here would
// stamp a commit from an unrelated history -- so the stamp is left empty, which
// renders as "unknown" (shortHead) and which plans.StampHead and the gardener's
// ship-evidence pass already treat as absent.
func (h *Handler) gitHead(ctx context.Context, id hookIdentity, cwd string, push *harvest.Push) string {
	if push != nil {
		// Under peer_auth the repository is never read here: `seam hook` read
		// the head beside the agent and pushed it (pushed.go).
		return push.GitHead
	}
	if !h.localDiskOK(ctx, "git-stamp", ClientClaudeCode, h.hostOf(id)) {
		return ""
	}
	return gitread.Head(cwd)
}

// ambientRow returns the client's ambient session, for the hooks that may carry
// no identity of their own (an earlier install's http UserPromptSubmit, for
// which no seam process computes one): its Host is the machine the hook speaks
// for -- "" when there is no such session, which hostOf/sameHost read as
// local, the same as an older client -- and its metadata the repo-lock record
// (repoLockNotice).
// found is false with no database or id, no such session, or a failed lookup
// (recorded).
func (h *Handler) ambientRow(ctx context.Context, client Client, claudeSessionID string) (core.Session, bool) {
	if h.db == nil || claudeSessionID == "" {
		return core.Session{}, false
	}
	sess, ok, err := store.AmbientSessionByExternalIdentity(
		ctx, h.db, client.externalIdentity(), claudeSessionID)
	if err != nil {
		h.recordHookError(ctx, "ambient-host-lookup", client, err)
		return core.Session{}, false
	}
	if !ok {
		return core.Session{}, false
	}
	return sess, true
}

// recordRepoMoved surfaces the automatic remap RegisterProjectForCWD performs
// when a moved repo's new location adopts its existing project: an INFO log for
// the daemon and a repo.moved event for the console's activity feed, so the
// owner can see the map healed itself rather than minting a duplicate project.
func (h *Handler) recordRepoMoved(ctx context.Context, client Client, moved *store.RepoMapAdoption) {
	h.logger.Info("hooks: repo moved, adopted existing project",
		"project", moved.Slug, "new_path", moved.NewPath, "old_paths", moved.OldPaths)
	if h.events == nil {
		return
	}
	h.record(ctx, func(ctx context.Context) {
		if _, err := h.events.Record(ctx, core.Event{
			Kind:        core.EventRepoMoved,
			ProjectSlug: moved.Slug,
			Payload: map[string]any{
				"slug": moved.Slug, "new_path": moved.NewPath, "old_paths": moved.OldPaths,
			},
		}); err != nil {
			h.recordHookError(ctx, "record-repo-moved", client, err)
		}
	})
}

// recordHookError logs a swallowed hook-stage failure (the package's fail-open
// contract: warn and continue) and, best-effort, emits a hook.error event so
// the gardener's tool-error pass can notice failures that recur. stage is a
// stable curated label -- it is the aggregation key, so it must never embed
// per-request values; those ride in attrs (log only) and the payload's error
// text. Emission never affects fail-open: with no recorder, or a recorder
// failure, the log line is all that happens. client may be zero (an internal
// caller with no request client in scope); the payload then omits it. hook and
// call name the hook call (asCall): one that ran out of time fails at every
// step it still makes, and a reader counts it once.
//
// The event outlives ctx (record): the most common failure is ctx itself
// ending, the hook's deadline spent or its client gone, and a write on ctx
// would fail with it.
func (h *Handler) recordHookError(ctx context.Context, stage string, client Client, err error, attrs ...any) {
	h.logger.Warn("hooks: "+stage, append(attrs, "error", err)...)
	if h.events == nil {
		return
	}
	payload := map[string]any{"stage": stage, "error": firstLine(err.Error())}
	if client != "" {
		payload["client"] = client.externalIdentity()
	}
	if c, ok := ctx.Value(hookCallKey{}).(hookCall); ok {
		payload["hook"], payload["call"] = c.hook, c.id
	}
	h.record(ctx, func(ctx context.Context) {
		if _, rerr := h.events.Record(ctx, core.Event{
			Kind: core.EventHookError, Payload: payload,
		}); rerr != nil {
			h.logger.Debug("hooks: record hook error", "stage", stage, "error", rerr)
		}
	})
}

// firstLine returns the first line of s, trimmed -- the compact error text a
// hook.error payload carries (mirroring the mcp middleware's tool.call errors,
// which the same gardener pass consumes).
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// recordSession appends a session lifecycle event for an ambient session.
// The write outlives the hook's deadline (record).
func (h *Handler) recordSession(ctx context.Context, kind core.EventKind, sess core.Session, payload map[string]any) {
	if h.events == nil {
		return
	}
	h.record(ctx, func(ctx context.Context) {
		if _, err := h.events.Record(ctx, core.Event{
			Kind: kind, SessionID: sess.ID, ProjectSlug: sess.ProjectSlug, Payload: payload,
		}); err != nil {
			h.recordHookError(ctx, "record-session-event", "", err, "kind", kind)
		}
	})
}

func writePreparedHookResponse(w http.ResponseWriter, event string, prepared preparedHookContext) {
	w.Header().Set("Content-Type", "application/json")
	//nolint:errcheck // the 200 is already committed; a failed write means the
	// agent hung up and there is no second channel to report it on.
	_ = json.NewEncoder(w).Encode(hookResponse{
		Continue:       true,
		SuppressOutput: true,
		HookSpecificOutput: &hookSpecificOutput{
			HookEventName: event, AdditionalContext: prepared.content,
		},
	})
}

// writeHookAck confirms a hook that carries no additional context. SessionEnd
// (and other events without a hookSpecificOutput variant) must omit that field
// entirely, or Claude Code's schema validation rejects the whole response.
func writeHookAck(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	//nolint:errcheck // see writePreparedHookResponse: the response is already committed.
	_ = json.NewEncoder(w).Encode(hookResponse{Continue: true, SuppressOutput: true})
}

// verifyBearer reports whether the request presents the owner's key: the
// shared key, or a paired device's own credential the daemon's edge matched
// (devices.Bearer, the one verifier every bearer surface shares). A peer_auth
// socket request needs no key: the kernel named its caller before it got here
// (cmd/seamlessd), and that is the authentication.
func verifyBearer(r *http.Request, key string) bool {
	if access.PeerAuthenticated(r.Context()) {
		return true
	}
	return devices.Bearer(r, key)
}
