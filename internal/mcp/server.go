// Package mcp hosts the Seamless MCP tool surface over streamable HTTP with a
// single static bearer key. It adds what v1 lacked: a per-connection session
// binding, so an agent calls session_start once and later memory/recall/notes
// calls inherit the session's project scope without repeating it. Every stored
// identity is a ULID; names and slugs are only ergonomic handles.
package mcp

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/agentguide"
	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/capture"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/files"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/llm"
	"github.com/arctop/seamless/internal/mcp/mcpversion"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/transcripts"
	"github.com/arctop/seamless/internal/validate"
	"github.com/arctop/seamless/internal/warrants"
)

const (
	// ServerName is the server name advertised in the MCP initialize handshake.
	// Exported for docsgen, which mirrors the handshake identity into the
	// published server card's serverInfo (docs/.well-known/mcp/server-card.json).
	ServerName    = "Seamless"
	serverVersion = "0.0.0-dev"

	// ToolCount is the number of MCP tools registered. doctor asserts the actual
	// registered count (Server.NumTools) equals it. P2 minimal loop = 15; P3 adds
	// tasks (4) + trials (3) = 22; P4 adds gardener (2) + capture_url +
	// usage_summary = 26; plans-as-composition adds tasks_claim + tasks_release = 28;
	// gardener_request = 29; gardener_split = 30; favorite_set = 31;
	// memory_edit + notes_edit = 33; the repo locks' locks_list, locks_declare,
	// locks_acquire and locks_release (tools_locks.go) = 37; the tell feature's
	// session_tell = 38; the message board's board_post, board_read and
	// board_channel (tools_board.go) = 41; session_tell retired with the tell
	// feature, which the message board replaced = 40; the repo locks' landing
	// queue, locks_land (tools_locks_land.go) = 41; gardener_propose, the
	// structured intake (tools_gardener_propose.go) = 42; gardener_request and
	// gardener_split, which asked a chat model for what gardener_propose
	// files, retired = 40.
	//
	// It is the count of every server that registers no access_request: one
	// under peer_auth that locks no project. A server that registers it
	// (RegistersAccessRequest: a project locked, or no peer_auth, where it is
	// listed only while access requests are on) also registers the tools in
	// LockedOnlyTools: LockedToolCount.
	ToolCount = 40

	// LockedToolCount is the number of MCP tools a server registers while it
	// registers access_request (RegistersAccessRequest): ToolCount plus
	// access_request. ToolCountWith picks between the two.
	LockedToolCount = ToolCount + 1

	// maxRequestBodyBytes bounds the streamable-HTTP POST body before mcp-go
	// buffers it. MCP calls are compact JSON-RPC envelopes; 1 MiB leaves ample
	// room for long note bodies while preventing caller-controlled unbounded
	// allocation at the transport boundary.
	maxRequestBodyBytes int64 = 1 << 20

	// globalNamespace is the reserved project token an agent passes to
	// deliberately target the global (cross-project) scope, instead of relying on
	// an empty project (which is easy to hit by accident). "_global" -- the
	// on-disk directory name -- is accepted as a synonym.
	globalNamespace = validate.GlobalProject

	// allProjectsToken is the reserved word an agent reaches for when it means
	// every project on the machine. No tool takes it as one, so it is refused
	// wherever a project is named: as an ordinary slug, a write that meant
	// "everywhere" would register a project called "all" and land in that.
	allProjectsToken = validate.AllProjects
)

// errNoSession is returned when a session-scoped tool is called with neither a
// bound session nor an explicit one.
var errNoSession = errors.New("no active session: this connection is not bound to one -- pass " +
	"session=<the cc/... or cx/... on your briefing's 'Seam session' line>, or bind it with session_start")

// errNoScope is returned by resolveWriteScope for a durable create with no
// explicit project, no bound session, and no ambient session at all to inherit
// from -- so the write would silently land in the global scope. The agent must
// choose.
var errNoScope = errors.New(
	"ambiguous scope: no bound or ambient session to infer the project from; " +
		"name the scope with project=<slug> or project=global, or bind this connection once " +
		"with session_start project=<slug>")

// errAmbiguousScope is returned when a durable create has no explicit project and
// no bound session, and active ambient sessions span multiple projects
// (concurrent agents in different repos). Inheriting the machine-latest ambient
// here is exactly how a write bleeds into another agent's project, so the caller
// must disambiguate with project=.
// errAmbiguousSession is returned by resolveSession when a session_update/end
// gives no explicit session_id or session name, has no bound session, and more
// than one active ambient session -- across projects, or two agents' cc/* or cx/*
// ambients in the same repo -- could be the target. Guessing here would complete or
// overwrite another agent's session, so the caller must name it explicitly.
var errAmbiguousSession = errors.New(
	"ambiguous session: no bound session, and multiple active ambient sessions " +
		"could be the target; name yours with session=<the cc/... or cx/... on your briefing's 'Seam session' line> " +
		"or session_id=<ULID>, or bind this connection once with session_start name=<that same name>")

var errAmbiguousScope = errors.New(
	"ambiguous scope: no bound session, and active ambient sessions span multiple " +
		"projects (concurrent agents); name the scope with project=<slug> or project=global, " +
		"or bind this connection once with session_start (name=<the cc/... or cx/... on your " +
		"briefing's 'Seam session' line>, or project=<slug>)")

// errUnownedScope is errAmbiguousScope's twin for a caller that named its agent
// process but owns no live session: the active ambient sessions are other
// agents', which the fallback never infers into (store.AmbientScope), and
// answering from the global scope instead would silently narrow a call meant for
// a project -- the outcome errAmbiguousScope exists to refuse. The usual causes
// are an agent that already ended its own session and `seam` run by hand in a
// terminal, so the remedy names both ways out.
var errUnownedScope = errors.New(
	"ambiguous scope: this connection is not bound to a session, and the active ones belong to other " +
		"agents; name the scope with project=<slug> or project=global, or bind this connection once with " +
		"session_start (project=<slug>, or name=<the cc/... or cx/... on your briefing's 'Seam session' line>)")

// errAmbiguousActor is returned by resolveActor when an identity-sensitive task
// operation (a claim, a release, or a mutation of a task under a live claim) has
// no bound session and more than one active ambient session could be the caller
// -- concurrent agents in the same project. Guessing the actor here would record a
// claim under, or release/mutate a claim held by, the WRONG agent's session,
// locking the true holder out of its own task (the cross-agent claim-bleed bug);
// so the caller must name itself. Its cc/<id> or cx/<id> ambient name is printed
// in the session briefing.
var errAmbiguousActor = errors.New(
	"ambiguous agent: no bound session and multiple agents are active, so the acting " +
		"session cannot be inferred; name yourself with session=<the cc/... or cx/... on your briefing's " +
		"'Seam session' line> or session_id=<ULID>, or bind this connection once with session_start " +
		"name=<that same name>")

// writeScopeHelp is the tail resolveWriteScope appends to either scope error. It
// carries the two facts an agent stuck at this decision cannot get anywhere else,
// and whose absence reliably produces the wrong answer:
//
// A new slug is a legal choice. resolveWriteScope registers whatever slug it is
// given, so "will an unmapped slug error?" -- the question with no cheap way to be
// answered at the call site -- is settled here as "no". An agent that cannot
// answer it treats naming a new project as the risky move.
//
// global is not the neutral fallback it looks like. It reads as the conservative
// pick (it claims nothing about which project owns the item) while being the one
// choice with machine-wide blast radius: a global memory is injected into EVERY
// project's briefing, indefinitely. The safe-looking option is the expensive one,
// so the error says so rather than leaving the two to look symmetric.
//
// The isolation clause is the one exception to both facts, and it ships here
// because the promise above is otherwise false for a fenced caller: a session
// bound to a confidential or sealed project cannot write outside it, so neither
// a new slug nor global is available to it. Guidance and behavior land together
// or the guidance is a lie (see the constraint memory
// write-scope-registers-the-project-it-names).
const writeScopeHelp = "an unknown slug CREATES that project, so a new project is always " +
	"an available choice and never an error; project=global is not a neutral fallback -- it puts " +
	"the item in EVERY project's briefing, so choose it only for genuinely cross-project knowledge; " +
	"the exception is a session bound to a confidential or sealed project, which can write only into " +
	"that project"

// restrictedWriteScopeHelp is writeScopeHelp for a restricted local account
// (peer_auth.restricted): neither of writeScopeHelp's two facts holds for it.
// It may not create a project -- the owner creates and maps them -- and the
// global scope is read-only for it, so the help it gets names what it may do.
const restrictedWriteScopeHelp = "this connection is restricted account %s: it writes only into open projects " +
	"that already exist -- an unknown slug is refused, never created -- and the global scope is read-only for it, " +
	"so name one of the projects below with project=<slug>"

// shapedWriteScopeHelp is restrictedWriteScopeHelp for a restricted account
// whose entry shapes its reach (access.ReachShaped): it names no isolation
// state, as every text such an account reads (decision B-D9).
const shapedWriteScopeHelp = "this connection is restricted account %s: it writes only into the projects " +
	"project_list shows -- an unknown slug is refused, never created -- and never into the global scope, " +
	"so name one of the projects below with project=<slug>"

// writeScopeHelpFor is the scope-error help for the caller in ctx:
// writeScopeHelp, or restrictedWriteScopeHelp (shapedWriteScopeHelp) for a
// restricted account.
func writeScopeHelpFor(ctx context.Context) string {
	if account := access.AccountOf(ctx); account != "" {
		if access.ReachShaped(ctx) {
			return fmt.Sprintf(shapedWriteScopeHelp, account)
		}
		return fmt.Sprintf(restrictedWriteScopeHelp, account)
	}
	return writeScopeHelp
}

// maxScopeErrorProjects caps the slug list a scope error carries, so a machine
// with many projects still returns an error an agent can actually read.
const maxScopeErrorProjects = 30

// writeProjectArgDesc documents the project argument on every tool that resolves
// scope through resolveWriteScope. It is one string rather than five hand-worded
// ones because the fact an agent needs BEFORE it calls -- that naming a new
// project is an ordinary working choice, and that global is not the free default
// it resembles -- is precisely the fact that would go stale in four of five copies.
// The scope error carries the same guidance; this is the half that prevents the
// bad call rather than correcting it.
const writeProjectArgDesc = "project slug; defaults to the bound/ambient session's project. " +
	"An unknown slug CREATES that project -- naming a new one is normal and never an error. " +
	"Pass project=global ONLY for knowledge that belongs in EVERY project's briefing; it is not a " +
	"neutral default. With no session and no explicit project the call is rejected as ambiguous. " +
	"A session bound to a confidential or sealed project can write ONLY into that project."

// normalizeProject maps the reserved global tokens to the internal empty-string
// global scope, and leaves every other slug untouched.
func normalizeProject(explicit string) string {
	switch explicit {
	case globalNamespace, "_global":
		return ""
	default:
		return explicit
	}
}

// validateProjectArg normalizes an explicit project argument and rejects slugs
// unsafe as a path segment (separators, "..", null bytes). The project becomes a
// directory under the memory/ and notes/ trees, and validate.PathWithinDir only
// guards the data-dir boundary: an unvalidated slug like "../notes/_global" cleans
// to a path INSIDE the data dir but outside its tree, letting one item clobber
// another tree's files. Every tool taking a project/slug argument resolves it
// through here (via resolveReadScope/resolveWriteScope or directly).
//
// It also rejects "all" (allProjectsToken), as project_create does: the word
// says every project, no tool takes it as one, and resolveWriteScope registers
// the slug it is handed, so letting it through would answer "write this
// everywhere" with a new project of that name. The two ways to name a project
// scope agree on what a project may be called.
func validateProjectArg(explicit string) (string, error) {
	return validate.Project(explicit)
}

// Config wires the MCP server's dependencies.
type Config struct {
	DB       *sql.DB
	Files    *files.Manager
	Retrieve *retrieve.Service
	Events   *events.Recorder
	Gardener *gardener.Service // may be nil (gardener_apply is then unavailable)
	Embedder llm.Embedder      // may be nil (memory_write dedup hint is then skipped)
	// Screening backs the screening optional feature. nil means writes are
	// never screened, whatever the feature toggle says.
	Screening *screening.Service
	APIKey    string
	// SocketURL is the peer_auth socket's server_url (unix:///path), "" with
	// no socket. With it and no APIKey -- the key retired for passkey
	// sign-in -- a TCP request is refused with a pointer to the socket.
	SocketURL string
	Version   string // build version advertised in the MCP handshake; defaults to serverVersion
	// ToolEventMaxChars caps each captured field (tool.call args value/result,
	// session findings) of a logged Interactions event at this many runes. 0 =
	// unlimited (the default): content is logged in full.
	ToolEventMaxChars int
	// CaptureAllowedPorts are the destination ports capture_url may dial
	// (config.Capture.AllowedPorts). Empty means the capture package's 80/443
	// default, never "any port".
	CaptureAllowedPorts []int
	// Programs names a process as this machine's kernel does, for the process
	// trees of family-shaped restricted accounts (approval.Marks). Nil is the
	// kernel's own answer (access.ProgramOf); tests name theirs.
	Programs func(access.ProcessToken) string
	// Jobs is the daemon's memory of the jobs whose reads are on record
	// (approval.Jobs), shared with the hooks; nil gives this server its own.
	Jobs *approval.Jobs
	// LocalHost is this daemon's own machine name (config.Hostname). It is the
	// host a caller that sends no X-Seamless-Host header is attributed to: an
	// older seam, or a client on this very box. Empty means "this machine has
	// not named itself", which matches every session row written before host
	// scoping existed.
	LocalHost string
	// RecordCommits offers session_end's and tasks_update's commits argument
	// (config commits.record). Off -- the zero value -- both tools are
	// registered without it, exactly the schemas they had before commit
	// records, and nothing reaches the commit_records table.
	RecordCommits bool
	// Approvals is the daemon's approval service while peer_auth locks a
	// project: a call refused at a lock files an access request (locked.go),
	// session_end revokes the session's leases, and the tool results of a
	// leased connection carry the project's briefing once and the expiry
	// warnings. Nil -- nothing locked -- changes nothing.
	Approvals Approvals
	// Grants is the daemon's read grants, which serve wires always: while
	// access requests are on (IsolationRequests, or the family_fences feature,
	// read live per call; requests.go) a read refused at a confidential
	// project's fence files an access request, every tool call carries its
	// holder's grants, and recall searches a granted project (grants.go).
	// While they are off, and with Grants nil, nothing changes.
	Grants Grants
	// IsolationRequests is the config's isolation.requests (file and env):
	// with Grants set, access requests are on while it is, and while the
	// family_fences feature is on (features.RequestsOn).
	IsolationRequests bool
	// OfferAccessRequest registers and offers the access_request tool
	// (access_request.go): set while peer_auth locks a project, and while the
	// config's isolation.requests is on without peer_auth
	// (OffersAccessRequest). A server without peer_auth whose read grants are
	// wired registers it too, and lists it only while access requests are on
	// (offerRequests). Off with neither -- the zero value -- the tool does not
	// exist: tools/list, NumTools (ToolCount) and every refusal are exactly as
	// before.
	OfferAccessRequest bool
	// OfferFamilyChange registers the family_change tool (tools_family.go):
	// set while a family-shaped peer_auth.restricted entry may tighten its
	// family (tighten: true). The tool is offered to that account alone, while
	// family_fences is on. Off -- the zero value, every other install -- the
	// tool does not exist, and it is never part of Catalog or ToolCount.
	OfferFamilyChange bool
	// Warrants is the warrants feature's service (internal/warrants), set
	// while peer_auth is on: every requester and executor is an account the
	// socket names. With it the six warrant tools are registered
	// (tools_warrants.go), listed and callable only while the feature is on;
	// an executor's connection is offered those and no other tool. Nil --
	// every install without peer_auth, and the zero value -- they do not
	// exist: tools/list, NumTools and the catalog are exactly as before.
	Warrants *warrants.Service
	// OfferTasksFile registers the tasks_file tool (tools_tasks_file.go),
	// with a warrants service: set while some warrants.executors entry has a
	// file_tasks block. It is offered to such an executor alone, while
	// warrants are on. Off -- the zero value, every other install -- the
	// tool does not exist, and it is never part of Catalog or ToolCount.
	OfferTasksFile bool
	// Conversations is the approval service's board conversation half, set
	// while peer_auth is on: with it the board_conversation tool is
	// registered (tools_board_conversation.go), listed and callable only
	// while the message board is on. Nil -- every install without peer_auth,
	// and the zero value -- the tool does not exist: tools/list, NumTools and
	// the catalog are exactly as before.
	Conversations Conversations
	// DialogWait bounds an in-session approval dialog (elicit.go), counted
	// from the start of the tool call; 0 means 110 seconds. DialogPoll is how
	// often the waiting dialog reads its request; 0 means half a second. Both
	// exist for tests.
	DialogWait, DialogPoll time.Duration
	// DialogBound, when set, makes a dialog's bounded context in place of
	// context.WithDeadline(ctx, stopAt), stopAt being the bound DialogWait
	// sets. It exists for tests whose dialog must reach its bound only once
	// the client has answered, however long a loaded machine takes to get
	// there: the test ends the context itself. Its context must report stopAt
	// as its deadline and end with context.DeadlineExceeded at the bound, as
	// a deadline does.
	DialogBound func(ctx context.Context, stopAt time.Time) (context.Context, context.CancelFunc)
	// Now is the clock the lease notices read; nil means time.Now.
	Now func() time.Time
	// Board is the message board's limits (config board:, MB5): each post is
	// judged by them while the board is on. A zero field is its default
	// (config.Board.Resolved), so the zero value is the shipped limits.
	Board config.Board
	// Features is the file/env optional-features config (config.Config.Features).
	// It is only the BASE: the stored override row layers over it per request in
	// effectiveFeatures, so a console toggle needs no restart. The zero value is
	// every optional feature off, which is also config.Defaults().
	Features config.Features
	// ServeStatelessMCP also serves the stateless MCP revision (2026-07-28 and
	// later). Off, the transport advertises only the revisions that keep
	// Mcp-Session-Id and a newer client negotiates down (see Handler). It is
	// off in production until a client we serve stops negotiating down; the
	// tests turn it on to keep the stateless path -- the session= handle in
	// place of the connection binding -- working ahead of that day.
	ServeStatelessMCP bool
	// Transcripts keeps flagged sessions' transcript copies (session_update
	// and session_end's verdict). nil records the flag and keeps no copy.
	Transcripts *transcripts.Service
	Logger      *slog.Logger
}

// Server hosts the MCP tools and their per-connection session bindings.
type Server struct {
	mcp       *mcpserver.MCPServer
	cfg       Config
	logger    *slog.Logger
	fetcher   *capture.URLFetcher // SSRF-safe URL fetch backing capture_url
	marks     approval.Marks      // what a family-shaped account's process tree reads (restricted_family.go)
	toolNames []string            // registered tool names, in registration order

	// toolSchemas is validateMiddleware's lookup: tool name -> declared input
	// schema. Written only by addTool during New (before the server serves) and
	// read-only thereafter, so it needs no lock.
	toolSchemas map[string]mcp.ToolInputSchema
	// readTools are the tools whose annotation says they only read (hintRead),
	// written and read as toolSchemas is; repeats counts their repeats.
	readTools map[string]bool
	repeats   repeatLog

	mu        sync.Mutex
	bindings  map[string]binding // mcp client-session id -> binding
	lastSweep time.Time          // last opportunistic bindings sweep (guarded by mu)

	// grantMu guards grantSeen: the read grants a tool result already
	// announced (grants.go), by grant id, with their expiry.
	grantMu   sync.Mutex
	grantSeen map[string]time.Time

	// dialogMu guards dialogs: the approval dialogs open right now, by MCP
	// client session and request (elicit.go), so a connection never gets two
	// for one request at once.
	dialogMu sync.Mutex
	dialogs  map[string]struct{}

	// approverMu guards approverEnds: the Touch ID dialogs waiting on the
	// helper the bridge launched (elicit.go), by dialog key (MCP session and
	// request); an entry lives while its dialog waits. approverOnce registers
	// the bridge's core.ApproverEndedNotification handler the first time a
	// dialog waits on one.
	approverMu   sync.Mutex
	approverEnds map[string]chan string
	approverOnce sync.Once

	// moves are the move children whose briefing this server found sent
	// (conversation.go, moveNews).
	moves moveSeen

	// boardRecap holds the board messages each session was handed in tool
	// results since its last prompt (board_deliver.go).
	boardRecap boardRecapLog
	// boardRefusals coalesces board.refused per sender session and reason
	// (board_events.go).
	boardRefusals boardRefusalLimiter
}

// NumTools returns the number of registered MCP tools. doctor asserts it equals
// ToolCount, catching a tool that was written but never wired into registerTools.
func (s *Server) NumTools() int { return len(s.toolNames) }

// addTool registers one tool and records its name (so NumTools stays accurate)
// and its input schema (so validateMiddleware can enforce it).
//
// Recording the schema HERE, in the same statement that creates the tool, is what
// makes validation impossible to forget: a tool cannot exist without its schema
// being recorded, because there is no other way to register one.
func (s *Server) addTool(t mcp.Tool, h mcpserver.ToolHandlerFunc) {
	t = withSessionHandle(t)
	s.toolNames = append(s.toolNames, t.Name)
	s.toolSchemas[t.Name] = t.InputSchema
	if h := t.Annotations.ReadOnlyHint; h != nil && *h {
		if s.readTools == nil {
			s.readTools = map[string]bool{}
		}
		s.readTools[t.Name] = true
	}
	s.mcp.AddTool(t, h)
}

// toolSchema returns a registered tool's declared input schema.
func (s *Server) toolSchema(name string) (mcp.ToolInputSchema, bool) {
	schema, ok := s.toolSchemas[name]
	return schema, ok
}

// binding is the session context inherited by later tool calls on a connection.
type binding struct {
	sessionID string    // ULID of the bound session; "" marks a session-less (lab-only) entry
	project   string    // resolved project slug ("" = global)
	lab       string    // current research lab (set by lab_open), inherited by trial_record
	touchedAt time.Time // last set/lookup; the sweep's staleness signal for session-less bindings
	// account is the restricted account (access.AccountOf) whose session_start
	// made the binding, "" for everyone else. A session belongs to the
	// principal that started it, and so does a binding to one: a request
	// speaking for anyone else that reaches this entry -- by presenting the
	// same MCP session id -- is not bound by it (resolveBinding).
	account string
	// process is the agent process whose session_start made the binding
	// (callerAgentProcess), "" for a client that named none. It says that the
	// session is that agent's own on its other connections too, the seam
	// commands its shell runs (agentBound).
	process string
}

// New constructs a Server and registers the tool surface.
func New(cfg Config) *Server {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	version := cfg.Version
	if version == "" {
		version = serverVersion
	}
	s := &Server{
		cfg:          cfg,
		logger:       logger,
		marks:        approval.Marks{DB: cfg.DB, Programs: cfg.Programs, Now: cfg.Now, Jobs: cmp.Or(cfg.Jobs, &approval.Jobs{})},
		fetcher:      capture.NewURLFetcher(cfg.CaptureAllowedPorts),
		bindings:     make(map[string]binding),
		toolSchemas:  make(map[string]mcp.ToolInputSchema),
		grantSeen:    make(map[string]time.Time),
		dialogs:      make(map[string]struct{}),
		approverEnds: make(map[string]chan string),
	}
	opts := []mcpserver.ServerOption{
		mcpserver.WithInstructions(agentguide.MCPInstructions),
		mcpserver.WithToolCapabilities(false),
		mcpserver.WithRecovery(),
		// mcp-go applies middlewares in reverse registration order, so the runtime
		// nesting is auth(log(validate(handle(handler)))):
		//
		//   - auth outermost: an unauthorized caller reaches neither the logger nor
		//     the validator, so a bad key never earns schema feedback.
		//   - the access requests switch (requests.go) just inside auth: read
		//     once per call, so every check below agrees on it.
		//   - validate inside log: a rejected call IS recorded. A silent rejection
		//     is the same observability hole as a silent coercion -- the operator
		//     would see "the agent stopped calling tasks_add" rather than "the agent
		//     is misspelling depends_on".
		//   - the session= handle innermost: it resolves an argument, so it runs
		//     only on a call validate accepted, and its refusal of a handle that
		//     names no session is logged like any other.
		//   - the lease notices (locked.go) just inside auth and OUTSIDE log: a
		//     locked project's briefing they append must not be copied into the
		//     tool.call event, which is filed under whatever project the call
		//     was bound to. Off (nothing locked) they add nothing.
		//   - the move notice (conversation.go) beside them, outside log for the
		//     same reason: it carries a moved conversation's new home's
		//     briefing. Off (isolation.requests unset) it adds nothing.
		//   - the read grants (grants.go) innermost, after the session= handle:
		//     the grants a call carries are its own binding's. Off
		//     (isolation.requests unset) they add nothing.
		//   - the grant notices (grants.go) outside the approval dialog, so they
		//     speak of the grants as the call leaves them, a grant its dialog
		//     approved or replaced included; inside the session= handle, for
		//     the same binding. Off, as for the grants, they add nothing.
		//   - the approval dialog (elicit.go) around the lock requester and the
		//     grants, so it sees the request either filed during the call. Off
		//     (no approval service, or not the peer_auth socket) it adds nothing.
		//   - the client's capabilities (client_caps.go) just outside it, so
		//     after a daemon restart the dialog and the remedies read what the
		//     connection declared. Off, as for the dialog, it adds nothing.
		//   - the claim notices (claim_notice.go) just inside log, whose slots
		//     name the session a call is credited to: they tell that session of
		//     a claim it lost, in ids, a slug and times as the grant notices
		//     do, so the tool.call event may keep them. None pending, nothing
		//     added.
		//   - the verdict on the call's binding (result_notices.go) outside
		//     every layer that adds to a result: a call refused for its
		//     binding is answered with the refusal alone, and takes nothing.
		mcpserver.WithToolHandlerMiddleware(s.authMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.requestsMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.bindingVerdictMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.leaseNoticeMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.moveNoticeMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.logMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.claimNoticeMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.validateMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.sessionHandleMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.clientCapsMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.grantNoticeMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.dialogMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.lockRequestMiddleware),
		mcpserver.WithToolHandlerMiddleware(s.grantsMiddleware),
		// The optional-feature gate. It is a FILTER, not a middleware, because
		// mcp-go applies filters at both tools/list and tools/call -- so a
		// disabled feature's tools are neither advertised nor callable, with one
		// piece of logic. See exposedTools for the semantics and the tradeoff.
		mcpserver.WithToolFilter(s.exposedTools),
	}
	// The one hook, and only while a dialog is possible: every other install's
	// server is built without any.
	if s.keepsClientCaps() {
		hooks := &mcpserver.Hooks{}
		hooks.AddAfterInitialize(s.saveClientCaps)
		opts = append(opts, mcpserver.WithHooks(hooks))
	}
	s.mcp = mcpserver.NewMCPServer(ServerName, version, opts...)
	s.registerTools()
	return s
}

// Handler returns the streamable-HTTP handler for /api/mcp. Authentication is
// enforced outside mcp-go so every protocol method -- initialize, discovery,
// SSE, termination, and tool calls -- is rejected before the dependency reads
// a body or creates a session. Authorized POST bodies are capped before mcp-go
// buffers them. The tool middleware remains as defense in depth for any future
// non-HTTP transport or direct in-process dispatch.
func (s *Server) Handler() http.Handler {
	// Serve only the MCP revisions that still have protocol-level sessions,
	// unless ServeStatelessMCP says otherwise. The stateless core 2026-07-28
	// introduced (SEP-2567, SEP-2575) ignores Mcp-Session-Id and runs each
	// request in a throwaway session, so the binding session_start keys by that
	// id (setBinding) lasts one call, and a caller must thread its session=
	// handle instead (session_handle.go). A newer client is refused with the
	// supported list, so it can negotiate down to the handshake. mcp-go's own
	// client returns that refusal instead (since v1.3.0), so Seamless's clients
	// ask for mcpversion.Client, one of these, from the start.
	var opts []mcpserver.StreamableHTTPOption
	if !s.cfg.ServeStatelessMCP {
		opts = append(opts, mcpserver.WithStreamableHTTPProtocolVersions(mcpversion.Served()...))
	}
	transport := mcpserver.NewStreamableHTTPServer(s.mcp, opts...)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The bearer key, or the kernel: a peer_auth socket connection was
		// authenticated by its peer uid before it got here (cmd/seamlessd), and
		// carries no key at all.
		if !verifyBearer(r, s.cfg.APIKey) && !access.PeerAuthenticated(r.Context()) {
			if s.cfg.APIKey == "" && s.cfg.SocketURL != "" {
				// No key exists to present: say where MCP is served, and send
				// no Bearer challenge, which no key could answer.
				http.Error(w, "forbidden: this daemon serves MCP only on its socket; set server_url: "+s.cfg.SocketURL+
					" and run seamlessd install-hooks", http.StatusForbidden)
				return
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			// Reject a known-oversized body without consuming any of it. The
			// MaxBytesReader below is still required for chunked/unknown-length
			// bodies and for a dishonest Content-Length.
			if r.ContentLength > maxRequestBodyBytes {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
		}
		ctx := context.WithValue(r.Context(), authedKey{}, true)
		// The caller's machine, stashed for the tools that place a working
		// directory or look for a sibling ambient session. It rides as a header
		// rather than a tool argument because it is a property of the CONNECTION,
		// not of any one call -- and because every tool would otherwise have to
		// declare and forward it. session_start may still override it explicitly.
		if host := strings.ToLower(strings.TrimSpace(r.Header.Get(HostHeader))); host != "" {
			ctx = context.WithValue(ctx, hostKey{}, host)
		}
		// The agent process that launched this client, which binds the
		// connection to that agent's ambient session (see agent_binding.go).
		ctx = s.withAgentProcess(ctx, strings.TrimSpace(r.Header.Get(AgentProcessHeader)))
		// The seam CLI, said on every request so a daemon restart, which
		// forgets the client name its initialize gave, cannot turn its
		// connection into an agent's (claim_notice.go, fromSeamCLI).
		if strings.TrimSpace(r.Header.Get(ClientHeader)) == SeamCLIClient {
			ctx = context.WithValue(ctx, seamCLIHeaderKey{}, true)
		}
		transport.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) registerTools() {
	s.addTool(s.sessionStartToolFor(), s.handleSessionStart)
	s.addTool(sessionUpdateTool(), s.handleSessionUpdate)
	s.addTool(s.offerCommits(sessionEndTool()), s.handleSessionEnd)

	s.addTool(memoryWriteTool(), s.handleMemoryWrite)
	s.addTool(memoryAppendTool(), s.handleMemoryAppend)
	s.addTool(memoryEditTool(), s.handleMemoryEdit)
	s.addTool(memoryReadTool(), s.handleMemoryRead)
	s.addTool(memoryDeleteTool(), s.handleMemoryDelete)

	s.addTool(recallTool(), s.handleRecall)

	s.addTool(notesCreateTool(), s.handleNotesCreate)
	s.addTool(notesReadTool(), s.handleNotesRead)
	s.addTool(notesUpdateTool(), s.handleNotesUpdate)
	s.addTool(notesEditTool(), s.handleNotesEdit)
	s.addTool(notesAppendTool(), s.handleNotesAppend)
	s.addTool(notesDeleteTool(), s.handleNotesDelete)

	s.addTool(projectListTool(), s.handleProjectList)
	s.addTool(projectCreateTool(), s.handleProjectCreate)

	s.addTool(tasksAddTool(), s.handleTasksAdd)
	s.addTool(s.tasksUpdateToolFor(), s.handleTasksUpdate)
	s.addTool(tasksReadyTool(), s.handleTasksReady)
	s.addTool(tasksListTool(), s.handleTasksList)
	s.addTool(tasksClaimTool(), s.handleTasksClaim)
	s.addTool(tasksReleaseTool(), s.handleTasksRelease)

	s.addTool(labOpenTool(), s.handleLabOpen)
	s.addTool(trialRecordTool(), s.handleTrialRecord)
	s.addTool(trialQueryTool(), s.handleTrialQuery)

	s.addTool(gardenerProposalsTool(), s.handleGardenerProposals)
	s.addTool(gardenerProposeTool(), s.handleGardenerPropose)
	s.addTool(gardenerApplyTool(), s.handleGardenerApply)

	s.addTool(captureURLTool(), s.handleCaptureURL)
	s.addTool(usageSummaryTool(), s.handleUsageSummary)

	s.addTool(favoriteSetTool(), s.handleFavoriteSet)

	// The repo locks, from their one table (tools_locks.go).
	s.lkRegister()

	// The message board feature (tools_board.go).
	s.addTool(boardPostTool(), s.handleBoardPost)
	s.addTool(boardReadTool(), s.handleBoardRead)
	s.addTool(boardChannelTool(), s.handleBoardChannel)

	// Registered last, and only while a project is locked or the advisory
	// tier's read grants are wired (registersAccessRequest), so a server
	// without either registers Catalog minus LockedOnlyTools, in order. The
	// live list words it, or leaves it out, as access requests stand for the
	// request (offerRequests).
	if s.registersAccessRequest() {
		s.addTool(accessRequestTool(), s.handleAccessRequest)
	}

	// Outside the catalog: registered only while an account may tighten its
	// family (OfferFamilyChange), and offered to it alone (offerFamilyChange).
	if s.cfg.OfferFamilyChange {
		s.addTool(familyChangeTool(), s.handleFamilyChange)
	}

	// The warrant tools, only with a warrants service (peer_auth on); the
	// feature switch decides live whether they answer (warrantFilter).
	if s.cfg.Warrants != nil {
		s.registerWarrantTools()
	}

	// Outside the catalog: board conversations, only with the approval
	// service under peer_auth (Conversations), listed and callable while the
	// message board is on (offerBoardConversation).
	if s.cfg.Conversations != nil {
		s.addTool(boardConversationTool(), s.handleBoardConversation)
	}

	// Outside the catalog: registered only while an executor's entry may
	// file tasks (OfferTasksFile), and offered to such an executor alone
	// (warrantFilter).
	if s.offersTasksFile() {
		s.addTool(tasksFileTool(), s.handleTasksFile)
	}
}

// ---------------------------------------------------------------------------
// Auth
// ---------------------------------------------------------------------------

type authedKey struct{}

// HostHeader carries the calling agent's machine name on every MCP request.
// `seam mcp-headers` emits it, the mcp-proxy bridge and the CLI's own dial set
// it; a client that sends none is attributed to the daemon's own host, which is
// what keeps a loopback install unchanged.
const HostHeader = "X-Seamless-Host"

type hostKey struct{}

// callerHost is the machine an MCP call speaks for: the X-Seamless-Host header
// when present, else this daemon's own host. It is never a guess at some other
// machine -- an absent header means a client that predates host scoping, and
// such a client can only be talking to a daemon on its own box.
func (s *Server) callerHost(ctx context.Context) string {
	if host, _ := ctx.Value(hostKey{}).(string); host != "" {
		return host
	}
	return s.cfg.LocalHost
}

// authMiddleware rejects any tool call whose HTTP request did not present the
// valid static key (tool errors are returned as results, not Go errors).
func (s *Server) authMiddleware(next mcpserver.ToolHandlerFunc) mcpserver.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if v, _ := ctx.Value(authedKey{}).(bool); !v {
			return mcp.NewToolResultError("unauthorized: valid bearer key required"), nil
		}
		return next(ctx, req)
	}
}

// verifyBearer reports whether the request presents the owner's key: the
// shared key (a constant-time compare; an empty configured key matches
// nothing), or a paired device's own credential the daemon's edge matched
// (devices.Bearer, the one verifier every bearer surface shares).
func verifyBearer(r *http.Request, key string) bool {
	return devices.Bearer(r, key)
}

// ---------------------------------------------------------------------------
// Session binding
// ---------------------------------------------------------------------------

// mcpSessionID returns the streamable-HTTP client session id, or "" if the
// transport is stateless (in which case tools fall back to explicit args).
func (s *Server) mcpSessionID(ctx context.Context) string {
	if cs := mcpserver.ClientSessionFromContext(ctx); cs != nil {
		return cs.SessionID()
	}
	return ""
}

func (s *Server) setBinding(ctx context.Context, sessionID, project string) {
	// The freshly bound session is the call's target: stash it so
	// session_start's own tool.call carries the binding it just created --
	// uniformly with session_update/end, and even on a stateless transport
	// (no client session id, so no bindings entry to read back).
	stashAttribution(ctx, sessionID, project)
	id := s.mcpSessionID(ctx)
	if id == "" {
		return
	}
	s.mu.Lock()
	s.bindings[id] = binding{sessionID: sessionID, project: project, touchedAt: time.Now(),
		account: access.AccountOf(ctx), process: callerAgentProcess(ctx)}
	s.mu.Unlock()
	s.maybeSweepBindings(ctx)
}

// getBinding returns the call's session binding: the session its session=
// handle names (session_handle.go), else the session an explicit session_start
// bound to the connection, else the ambient session the calling agent process
// owns (processSession). The handle wins because it is this call's own explicit
// choice, and it is the only binding a stateless connection has. The
// session_start binding beats the process one because it is the agent's own
// choice -- a named session, or another project -- made on top of the session
// its hook started.
//
// A session-less entry -- created by setBindingLab on a connection that never
// ran session_start -- is not a binding: reporting it as bound would hand
// resolveWriteScope/resolveReadScope an empty project (the global scope) and
// shadow the ambient fallback, silently globalizing unscoped writes after a bare
// lab_open. Such entries are visible only through rawBinding.
//
// Under peer_auth a binding to a project this connection's OS account may not
// reach is no binding at all, whichever of the three routes produced it: the
// session= handle and the process binding already refuse such sessions, and
// this is the last word for an explicit binding made before the policy changed.
// A binding to a project the owner has locked is no binding
// here either -- nothing may read or write through it -- but lockedBinding
// still finds it, so the call is refused at the lock instead of inferred
// somewhere else.
//
// A session belongs to the principal that started it (core.Session.Account,
// access.SessionAccountOK), so none of the three routes binds a call to
// another principal's session: the session= handle refuses one outright
// (sessionByRef), the process binding skips one (listedProcessSession), and an
// explicit binding counts only for the principal whose session_start made it.
// Whichever route would have bound to a foreign session, the call proceeds
// unbound, exactly as with no binding at all.
func (s *Server) getBinding(ctx context.Context) (binding, bool) {
	b, ok := s.resolveBinding(ctx)
	if ok && !access.Visible(ctx, b.project) {
		return binding{}, false
	}
	return b, ok
}

func (s *Server) resolveBinding(ctx context.Context) (binding, bool) {
	b, _, ok := s.bindingFrom(ctx)
	return b, ok
}

// bindingFrom is resolveBinding with the route that produced the binding.
func (s *Server) bindingFrom(ctx context.Context) (binding, bindingSource, bool) {
	if b, ok := handleBinding(ctx); ok {
		return b, boundByHandle, true
	}
	if b, ok := s.rawBinding(ctx); ok && b.sessionID != "" && b.account == access.AccountOf(ctx) {
		return b, boundExplicitly, true
	}
	if sess, ok := s.listedProcessSession(ctx); ok {
		return binding{sessionID: sess.ID, project: sess.ProjectSlug}, boundByProcess, true
	}
	return binding{}, 0, false
}

// clearBinding drops the connection's explicit session binding, keeping any lab
// affinity. session_start calls it when it hands the connection back to the
// agent's own process-bound session, so that a session chosen earlier does not
// keep shadowing it.
func (s *Server) clearBinding(ctx context.Context) {
	id := s.mcpSessionID(ctx)
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.bindings[id]
	if !ok {
		return
	}
	if b.lab == "" {
		delete(s.bindings, id)
		return
	}
	b.sessionID, b.project = "", ""
	s.bindings[id] = b
}

// rawBinding returns the connection's bindings entry whether or not it carries
// a session, refreshing its touchedAt. Only lab affinity reads through it --
// a lab is legitimately bound on a connection with no session.
func (s *Server) rawBinding(ctx context.Context) (binding, bool) {
	id := s.mcpSessionID(ctx)
	if id == "" {
		return binding{}, false
	}
	s.mu.Lock()
	b, ok := s.bindings[id]
	if ok {
		b.touchedAt = time.Now()
		s.bindings[id] = b
	}
	s.mu.Unlock()
	s.maybeSweepBindings(ctx)
	return b, ok
}

// agentBound reports whether a connection of the agent process this call comes
// from is bound to sessionID by session_start. Such a binding belongs to one
// connection, and each seam command an agent's shell runs dials its own, so
// this is how the shell of an agent that moved to another session is known for
// that session's. Like the binding, it does not outlive the daemon.
func (s *Server) agentBound(ctx context.Context, sessionID string) bool {
	proc, account := callerAgentProcess(ctx), access.AccountOf(ctx)
	if proc == "" || sessionID == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.bindings {
		if b.sessionID == sessionID && b.process == proc && b.account == account {
			return true
		}
	}
	return false
}

// evictSessionBindings drops every connection binding pointing at sessionID.
// session_end calls it the moment a session completes, so a long-lived daemon
// does not keep a binding for a session that is over; sessions ended by other
// paths (the SessionEnd hook, the idle reaper) are caught by the sweep instead.
func (s *Server) evictSessionBindings(sessionID string) {
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	for id, b := range s.bindings {
		if b.sessionID == sessionID {
			delete(s.bindings, id)
		}
	}
	s.mu.Unlock()
}

// bindingSweepInterval gates the opportunistic bindings sweep: at most one tool
// call per interval pays for the single SQLite lookup the sweep costs.
const bindingSweepInterval = 5 * time.Minute

// bindingIdleTTL is the sweep's fallback for session-less bindings (a lab_open
// with no session_start): with no session whose lifecycle can end them, they are
// evicted after going untouched this long. It mirrors ambientFallbackWindow --
// past that, the connection would no longer inherit anything useful anyway.
const bindingIdleTTL = ambientFallbackWindow

// maybeSweepBindings opportunistically evicts stale connection bindings, at most
// once per bindingSweepInterval. A binding is stale when its session is no longer
// active (completed via session_end or the SessionEnd hook, or expired by the
// idle reaper -- the transport never tells us a client went away) or, for a
// session-less binding, untouched past bindingIdleTTL. Without eviction the map
// grows by one entry per MCP connection for the daemon's lifetime. The DB read
// runs outside the lock; the delete pass re-checks each entry under the lock so
// a binding replaced or refreshed mid-sweep survives.
func (s *Server) maybeSweepBindings(ctx context.Context) {
	if s.cfg.DB == nil {
		return
	}
	now := time.Now()
	type sample struct{ id, sessionID string }
	s.mu.Lock()
	if now.Sub(s.lastSweep) < bindingSweepInterval || len(s.bindings) == 0 {
		s.mu.Unlock()
		return
	}
	s.lastSweep = now
	samples := make([]sample, 0, len(s.bindings))
	sessionIDs := make([]string, 0, len(s.bindings))
	for id, b := range s.bindings {
		samples = append(samples, sample{id: id, sessionID: b.sessionID})
		if b.sessionID != "" {
			sessionIDs = append(sessionIDs, b.sessionID)
		}
	}
	s.mu.Unlock()

	active, err := store.ActiveSessionIDs(ctx, s.cfg.DB, sessionIDs)
	if err != nil {
		s.logger.Warn("mcp: binding sweep", "error", err)
		return
	}

	s.mu.Lock()
	for _, smp := range samples {
		b, ok := s.bindings[smp.id]
		if !ok || b.sessionID != smp.sessionID {
			continue // re-bound mid-sweep; the fresh binding is not ours to judge
		}
		stale := (smp.sessionID != "" && !active[smp.sessionID]) ||
			(smp.sessionID == "" && now.Sub(b.touchedAt) >= bindingIdleTTL)
		if stale {
			delete(s.bindings, smp.id)
		}
	}
	s.mu.Unlock()
}

// ambientFallbackWindow bounds how stale an ambient (cc/* or cx/*) session may be and
// still absorb writes from an unbound connection. On a single-owner machine the
// ambiguity window is acceptable; a shorter window would drop provenance for a
// long-running session that has gone quiet.
const ambientFallbackWindow = 6 * time.Hour

// resolveReadScope resolves the project for a read or by-name lookup (recall,
// memory_read/append/delete, tasks_list/ready). It prefers an explicit project
// (global token normalized), then the bound session's project, then a single
// unambiguous ambient project. It differs from resolveWriteScope only in the
// empty case: a read with nothing to infer from legitimately targets the global
// scope, so it returns ("", nil) there rather than errNoScope. It still refuses
// with errAmbiguousScope when active ambient sessions span multiple projects --
// otherwise it would silently narrow the read to global and hide the intended
// project's items, the read-side twin of the cross-agent write bleed.
func (s *Server) resolveReadScope(ctx context.Context, explicit string) (string, error) {
	if explicit != "" {
		project, err := validateProjectArg(explicit)
		if err != nil {
			return "", err
		}
		// An explicit project= is the whole read fence for recall and every
		// by-name lookup: naming an isolated project is exactly how a session
		// bound elsewhere would read it.
		if err := s.fenceRead(ctx, project); err != nil {
			return "", err
		}
		return project, nil
	}
	if b, ok := s.getBinding(ctx); ok {
		return b.project, nil
	}
	if b, ok := s.lockedBinding(ctx); ok {
		return "", s.lockedScopeRefusal(ctx, b.project)
	}
	sess, ok, ambiguity, fenced := s.ambientFallback(ctx)
	if ok {
		return sess.ProjectSlug, nil
	}
	// The fence outranks the ambiguity help: an agent refused an isolated project
	// needs a binding, not advice about naming scopes.
	if fenced != nil {
		return "", fenced
	}
	if ambiguity != nil {
		return "", s.scopeErr(ctx, ambiguity, "")
	}
	return "", nil
}

// scopeErr decorates a scope sentinel with the guidance an agent needs to answer
// it: the caller's path-specific help (write only -- a read creates nothing, so
// telling a reader that a new slug would be created is advice for a different
// question), plus the slugs that actually exist. It wraps rather than replaces,
// so errors.Is still sees the sentinel.
func (s *Server) scopeErr(ctx context.Context, base error, help string) error {
	tail := ""
	if help != "" {
		tail += "; " + help
	}
	if known := s.knownProjects(ctx); known != "" {
		tail += "; known projects: " + known
	}
	if tail == "" {
		return base
	}
	return fmt.Errorf("%w%s", base, tail)
}

// knownProjects renders the active project slugs for a scope error, so an agent
// picking a project can match one that exists instead of coining a near-duplicate
// of it -- the failure mode registering unknown slugs would otherwise invite.
// Retired projects (emptied by a split) are real slugs but not ones to write into,
// so they are left out. Best-effort: on a store failure the error simply carries
// no list, rather than trading a scope error the agent can act on for a database
// error it cannot.
func (s *Server) knownProjects(ctx context.Context) string {
	ps, err := store.ListProjects(ctx, s.cfg.DB)
	if err != nil {
		s.logger.Warn("mcp: scope error project list", "error", err)
		return ""
	}
	slugs := make([]string, 0, len(ps))
	for _, p := range ps {
		if p.RetiredAt != nil {
			continue
		}
		// A project the owner has locked is listed, and marked: its name is the
		// owner's own, and an agent that means it can ask for access.
		if access.Locked(ctx, p.Slug) {
			slugs = append(slugs, p.Slug+" (locked)")
			continue
		}
		// A project this connection's OS account may not reach is not one to
		// suggest -- and under peer_auth its name is none of this caller's business.
		if !access.Visible(ctx, p.Slug) {
			continue
		}
		slugs = append(slugs, p.Slug)
	}
	if len(slugs) == 0 {
		return ""
	}
	if len(slugs) > maxScopeErrorProjects {
		extra := len(slugs) - maxScopeErrorProjects
		slugs = append(slugs[:maxScopeErrorProjects:maxScopeErrorProjects],
			fmt.Sprintf("(+%d more -- project_list)", extra))
	}
	return strings.Join(slugs, ", ")
}

// resolveWriteScope is resolveReadScope for durable creates (memory/note/task/
// captured-note/trial): it returns the same project, but errors with errNoScope
// instead of defaulting to global when nothing pins the scope. An explicit project
// -- including project=global -- is always unambiguous, as is any bound session
// or a single-project ambient fallback. When active ambient sessions span
// multiple projects (concurrent agents), it refuses to guess rather than bleed
// the write into the wrong project.
//
// A named slug is also registered, so a durable create into a not-yet-known
// project produces a first-class project instead of an orphan scope. The file and
// its index row land under the slug either way; what was missing was the
// projects-table row, leaving the project invisible to project_list and the
// console until some unrelated path (a session_start in a mapped repo,
// map-repo, an import) happened to backfill it. The gap was silent and
// self-fulfilling: an agent had no way to tell a new-project write from a broken
// one, so it avoided naming a new project and reached for project=global -- the
// one scope that bleeds into every project's briefing. Registering here is what
// lets writeScopeHelp promise that a new slug works.
//
// It registers a typo'd slug too. That is not a regression but the same orphan
// made visible: the typo already created a scope on disk, and a project_list the
// console renders is where a wrong one can be noticed and merged, rather than
// lingering as a directory nothing lists. EnsureProject is idempotent, and a
// no-op for the global scope.
//
// The clearance rule (isolation.requests) holds whichever way the scope was
// found: an explicit project meets it in fenceWrite (store.CanWriteKind), and a
// scope inherited from the binding, an ambient session or the peer's home
// meets it here -- otherwise a conversation holding fenced content could
// rebind (session_start, or session= naming another session) and write
// wherever it landed, global included.
//
// kind is the item kind the tool writes (core.ItemKind*): a fenced family's
// standing flow carries only the kinds it names (access.FlowKinds), so the
// fence and the clearance judge the write by it.
func (s *Server) resolveWriteScope(ctx context.Context, explicit, kind string) (string, error) {
	project, err := s.resolveWriteScopeUnconfined(ctx, explicit, kind)
	if err != nil || explicit != "" {
		return project, err
	}
	if !access.WriteClearedKind(ctx, project, kind) {
		ferr := &fenceRefusal{reason: screening.RefusedFenceWrite, err: s.clearanceRefusal(ctx, project)}
		s.noteRefusal(ctx, ferr, project)
		return "", ferr
	}
	return project, nil
}

// resolveWriteScopeUnconfined is resolveWriteScope before the clearance rule
// is applied to an inherited scope.
func (s *Server) resolveWriteScopeUnconfined(ctx context.Context, explicit, kind string) (string, error) {
	if explicit != "" {
		project, err := validateProjectArg(explicit)
		if err != nil {
			return "", err
		}
		// The fence runs BEFORE EnsureProject: registration is a durable side
		// effect, so a fenced caller naming a new slug must be refused without
		// leaving the project it was not allowed to create behind. This one funnel
		// carries the fence for all five durable creates.
		if err := s.fenceWriteKind(ctx, project, kind); err != nil {
			return "", err
		}
		if _, err := store.EnsureProject(ctx, s.cfg.DB, project, project); err != nil {
			return "", err
		}
		return project, nil
	}
	if b, ok := s.getBinding(ctx); ok {
		return b.project, nil
	}
	if b, ok := s.lockedBinding(ctx); ok {
		return "", s.lockedScopeRefusal(ctx, b.project)
	}
	sess, ok, ambiguity, fenced := s.ambientFallback(ctx)
	if ok {
		return sess.ProjectSlug, nil
	}
	// Deliberately without writeScopeHelp: its promise that an unknown slug
	// creates that project does not hold for a caller the fence just refused, and
	// an error that offers an unavailable escape hatch teaches the wrong lesson.
	if fenced != nil {
		return "", fenced
	}
	if ambiguity != nil {
		return "", s.scopeErr(ctx, ambiguity, writeScopeHelpFor(ctx))
	}
	return "", s.scopeErr(ctx, errNoScope, writeScopeHelpFor(ctx))
}

// setBindingLab records the current research lab on the connection's binding, so
// a later trial_record can inherit it. It is a no-op on a stateless transport
// (no client session id) -- such callers pass lab explicitly. On a connection
// with no session binding it deliberately creates a session-less entry: that
// preserves lab affinity, and getBinding refuses to report the entry as a
// session binding, so it cannot leak an empty project into scope resolution.
func (s *Server) setBindingLab(ctx context.Context, lab string) {
	id := s.mcpSessionID(ctx)
	if id == "" {
		return
	}
	s.mu.Lock()
	b := s.bindings[id]
	b.lab = lab
	b.touchedAt = time.Now()
	s.bindings[id] = b
	s.mu.Unlock()
}

// boundLab returns the connection's current lab, or "". It reads the raw
// entry, not the session binding: lab affinity survives on a connection that
// never ran session_start.
func (s *Server) boundLab(ctx context.Context) string {
	if b, ok := s.rawBinding(ctx); ok {
		return b.lab
	}
	return ""
}

// boundSession returns the bound session's ULID, a single unambiguous ambient
// session's ULID (write-scope fallback), or "". It backs provenance/telemetry
// stamping (memory SourceSession, event SessionID, created_by), where collapsing a
// project's concurrent ambients to the most recent is an acceptable best-effort
// attribution. Identity-sensitive task ownership (claim/release/update-under-lock)
// must NOT use it -- see resolveActor, which refuses to guess.
func (s *Server) boundSession(ctx context.Context) string {
	if b, ok := s.getBinding(ctx); ok {
		return b.sessionID
	}
	if sess, ok, _, _ := s.ambientFallback(ctx); ok { //nolint:errcheck // stamping is best-effort: a fenced refusal yields "" (no source session), the same degraded-provenance answer as no ambient at all
		return sess.ID
	}
	return ""
}

// boundSessionModel returns the model id recorded on the session boundSession
// resolves to, or "". It stamps knowledge attribution (Memory.Model,
// Note.Model) at write time -- read from the session row on every write, not
// cached in the binding, because the hooks update the session's model in place
// when the agent switches models mid-session. Best-effort like boundSession:
// no session, no recorded model, or a lookup failure all yield "" (attribution
// must never block a write); the failure is logged rather than silently eaten.
func (s *Server) boundSessionModel(ctx context.Context) string {
	id := s.boundSession(ctx)
	if id == "" {
		return ""
	}
	sess, ok, err := store.SessionByID(ctx, s.cfg.DB, id)
	if err != nil {
		s.logger.Warn("model attribution: session lookup", "session_id", id, "error", err)
		return ""
	}
	if !ok {
		return ""
	}
	return sess.Model
}

// resolveActor resolves the session ULID that OWNS an identity-sensitive task
// operation -- a claim, a release, or a mutation of a task under a live claim. It
// is the strict counterpart of boundSession: where boundSession may collapse a
// project's concurrent ambients to the most recently updated one (fine for
// stamping provenance), an actor must never be GUESSED, because the guess becomes
// claimed_by -- or is compared against it -- and a wrong guess locks the true
// holder out of its own task (the cross-agent claim-bleed bug).
//
// Resolution mirrors resolveSession: an explicit session_id (ULID) or session name
// the agent passes to name itself, then the connection binding, then -- only for
// the solo-agent case -- the single active ambient. Concurrent same-project
// ambients are ambiguous (errAmbiguousActor): the agent disambiguates with the
// cc/<id> or cx/<id> its briefing prints. Because the sole-ambient case resolves the same
// ULID on every call, a solo agent's identity survives a lost binding (reconnect,
// daemon restart) with no re-session_start -- the binding is a cache here, not the
// source of truth.
//
// ok is false with a nil error only when there is no session at all to act as. An
// explicit session_id/session that does not resolve is a loud error, not a silent
// fall-through -- naming a bad identity should fail, not attribute elsewhere.
func (s *Server) resolveActor(ctx context.Context, req mcp.CallToolRequest) (string, bool, error) {
	if id := argString(req, "session_id"); id != "" {
		sess, ok, err := sessionByID(ctx, s.cfg.DB, id)
		if err != nil {
			return "", false, err
		}
		if !ok {
			return "", false, fmt.Errorf("session_id %q not found", id)
		}
		if access.Locked(ctx, sess.ProjectSlug) {
			return "", false, s.lockedScopeRefusal(ctx, sess.ProjectSlug)
		}
		return sess.ID, true, nil
	}
	if ref := argString(req, "session"); ref != "" {
		sess, ok, err := sessionByRef(ctx, s.cfg.DB, ref)
		if err != nil {
			return "", false, err
		}
		if !ok {
			return "", false, errSessionRefNotFound(ref)
		}
		if access.Locked(ctx, sess.ProjectSlug) {
			return "", false, s.lockedScopeRefusal(ctx, sess.ProjectSlug)
		}
		return sess.ID, true, nil
	}
	if b, ok := s.getBinding(ctx); ok {
		return b.sessionID, true, nil
	}
	// A session in a locked project acts as nothing until the owner approves
	// its access: refused at the lock, never stood in for by another agent.
	if b, ok := s.lockedBinding(ctx); ok {
		return "", false, s.lockedScopeRefusal(ctx, b.project)
	}
	sess, ok, ambiguous, err := s.ambientSessionTarget(ctx)
	if err != nil {
		return "", false, err
	}
	if ambiguous {
		return "", false, errAmbiguousActor
	}
	return sess.ID, ok, nil
}

// ambientFallback returns the ambient session an unbound connection's writes
// should attribute to. Because such a connection carries no project signal (MCP
// tool calls receive no cwd, and no session_start ran), attribution is only safe
// when active ambient sessions are confined to a single project: it then returns
// that project's most recently updated cc/* or cx/* session. When they span multiple
// projects -- concurrent agents in different repos, the cross-agent-bleed case --
// it returns ambiguity=errAmbiguousScope and ok=false so the caller must name a
// project rather than have one guessed. A caller that named its agent process is
// never inferred into another agent's session (store.AmbientScope); when other
// agents' sessions are all there is, it gets ambiguity=errUnownedScope rather
// than a silent answer from the global scope. It is only consulted when there is
// no binding.
//
// It also never resolves INTO an isolated project: fenced non-nil is the refusal
// to guess a caller into one. Everything above is inference from circumstantial
// evidence -- whichever agent last touched a hook session, with nothing tying it
// to this connection -- and inference must not be what grants access to a project
// whose whole point is that outsiders cannot reach it. Being right most of the
// time is enough for provenance and wrong once is enough for a leak, so the
// isolated case takes an explicit binding instead.
func (s *Server) ambientFallback(ctx context.Context) (sess core.Session, ok bool, ambiguity error, fenced error) {
	projects, scope, othersOnly, err := s.ambientProjectsNearestFirst(ctx)
	if err != nil {
		s.logger.Warn("mcp: ambient fallback projects", "error", err)
		return core.Session{}, false, nil, nil
	}
	switch {
	case len(projects) > 1:
		return core.Session{}, false, errAmbiguousScope, nil
	case len(projects) == 0 && othersOnly:
		return core.Session{}, false, errUnownedScope, nil
	case len(projects) == 0:
		// Nothing to inherit at all: not an ambiguity, just no inference.
		return core.Session{}, false, nil, nil
	}
	// "Would a session bound elsewhere be allowed to read this project?" is the
	// same question as "may an unbound connection be resolved into it?", so the
	// probe is CanRead from the global scope rather than a second policy rule.
	visible, err := store.CanRead(ctx, s.cfg.DB, "", projects[0])
	if err != nil {
		// Decline rather than grant: a fence that fails open on a database error
		// is not a fence.
		s.logger.Warn("mcp: ambient fallback isolation", "error", err)
		return core.Session{}, false, nil, nil
	}
	if !visible {
		return core.Session{}, false, nil, s.ambientFenceErr(ctx, projects[0])
	}
	sess, ok, err = store.LatestActiveAmbientSessionForProject(ctx, s.cfg.DB, scope, projects[0], ambientFallbackWindow)
	if err == nil && ok && !s.inferable(ctx, sess) {
		// The latest is another principal's (a restricted account's, or the
		// owner's when a restricted account calls), or another process tree's
		// of a family-shaped account: never inferred into (inferable). The
		// caller's own latest session in the project, if any, is the answer.
		sess, ok, err = s.latestOwnAmbient(ctx, scope, projects[0])
	}
	if err != nil {
		s.logger.Warn("mcp: ambient fallback lookup", "error", err)
		return core.Session{}, false, nil, nil
	}
	return sess, ok, nil, nil
}

// latestOwnAmbient is store.LatestActiveAmbientSessionForProject narrowed to
// the sessions the caller may be inferred into (inferable): the most
// recently updated one, in the same order.
func (s *Server) latestOwnAmbient(ctx context.Context, scope store.AmbientScope, project string) (core.Session, bool, error) {
	sessions, err := store.ActiveAmbientSessionsForProject(ctx, s.cfg.DB, scope, project, ambientFallbackWindow)
	if err != nil {
		return core.Session{}, false, err
	}
	for _, sess := range sessions {
		if s.inferable(ctx, sess) {
			return sess, true, nil
		}
	}
	return core.Session{}, false, nil
}

// ambientProjectsNearestFirst asks the CALLER's own machine first and widens to
// every host only when that machine has nothing active. Narrow-first is what
// keeps two devices working in identically-named directories from reading as one
// ambiguous pair; widening afterwards is what keeps a single-machine install --
// and a client that sends no host at all -- behaving exactly as before. The
// returned scope is the filter the follow-up session lookups must reuse, so a
// widened search does not re-narrow halfway through.
//
// The scope also carries the caller's agent process, when it named one, so the
// inference never lands on another agent's session (store.AmbientScope): this
// path runs only after the process binding found nothing, which for an
// identified caller means its own session ended or is ambiguous -- and the sole
// remaining ambient is then someone else's.
//
// othersOnly reports that the caller filter is the reason nothing was found:
// other agents' sessions are active, so a fallback to the global scope would
// silently narrow a call the caller meant for some project. The callers turn it
// into a refusal instead.
//
// Under peer_auth the inference only ever sees projects this connection's OS
// account may reach: a session in any other project is not a candidate at all,
// so it can neither be inferred into nor make an otherwise single answer
// ambiguous.
func (s *Server) ambientProjectsNearestFirst(ctx context.Context) (projects []string, scope store.AmbientScope, othersOnly bool, err error) {
	scope = store.AmbientScope{Host: s.callerHost(ctx), Caller: callerAgentProcess(ctx)}
	projects, err = s.activeAmbientProjects(ctx, scope)
	if err != nil || len(projects) > 0 {
		return projects, scope, false, err
	}
	if scope.Host != "" {
		scope.Host = ""
		projects, err = s.activeAmbientProjects(ctx, scope)
		if err != nil || len(projects) > 0 {
			return projects, scope, false, err
		}
	}
	if scope.Caller == "" {
		return nil, scope, false, nil
	}
	others, err := s.activeAmbientProjects(ctx, store.AmbientScope{})
	return nil, scope, len(others) > 0, err
}

// activeAmbientProjects is store.ActiveAmbientProjects narrowed to the projects
// this connection's OS account may reach (all of them with peer_auth off).
//
// Under peer_auth it is also narrowed to the projects holding a session this
// caller may be inferred into (inferable, own_session.go): a restricted
// account works in open projects beside the owner, and neither one's sessions
// are candidates for the other's inference, so they can neither be inferred
// into nor make an otherwise single answer ambiguous. Nor are another process
// tree's sessions candidates for a family-shaped account's call, in an open
// project or a fenced one: a tree with no session of its own is inferred
// into nothing, and names its session or starts one. That costs a lookup per candidate project,
// so it runs only where a second principal can exist at all; with peer_auth off
// the session pick (ambientFallback, ambientSessionTarget) still never lands on
// a session some account started.
func (s *Server) activeAmbientProjects(ctx context.Context, scope store.AmbientScope) ([]string, error) {
	projects, err := store.ActiveAmbientProjects(ctx, s.cfg.DB, scope, ambientFallbackWindow)
	if err != nil {
		return nil, err
	}
	projects = slices.DeleteFunc(projects, func(p string) bool { return !access.Visible(ctx, p) })
	if _, peer := access.FromContext(ctx); !peer || len(projects) == 0 {
		return projects, nil
	}
	kept := projects[:0]
	for _, p := range projects {
		sessions, err := store.ActiveAmbientSessionsForProject(ctx, s.cfg.DB, scope, p, ambientFallbackWindow)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(sessions, func(sess core.Session) bool { return s.inferable(ctx, sess) }) {
			kept = append(kept, p)
		}
	}
	return kept, nil
}

// record appends an event best-effort; a logging failure never fails a tool.
func (s *Server) record(ctx context.Context, kind core.EventKind, sessionID, project, itemID string, payload map[string]any) {
	if s.cfg.Events == nil {
		return
	}
	if _, err := s.cfg.Events.Record(ctx, core.Event{
		Kind: kind, SessionID: sessionID, ProjectSlug: project, ItemID: itemID, Payload: payload,
	}); err != nil {
		s.logger.Warn("mcp: record event", "kind", kind, "error", err)
	}
}
