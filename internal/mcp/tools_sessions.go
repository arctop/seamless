package mcp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
)

func sessionStartTool() mcp.Tool {
	return mcp.NewTool("session_start", hintSet(),
		mcp.WithDescription("Bind this connection to a work session and return its project briefing. "+
			"Claude Code and Codex agents running the Seamless hooks are bound to their own session automatically "+
			"(the 'Seam session' line in the briefing) and do not need this. Call it to bind a client without hooks, "+
			"to move this connection to another project, or to resume a named session. Later calls inherit the "+
			"session's project, so they need no project argument."),
		mcp.WithString("project", mcp.Description("Project slug to bind. Defaults to the project of the git repository "+
			"cwd is in, then to your own session's project. If cwd is in a repository too, the two must agree. "+
			"project=global binds the global scope; an unknown slug creates that project.")),
		mcp.WithString("cwd", mcp.Description("Absolute working directory. The git repository it is in decides the project, "+
			"and a repository maps itself to a project on its first session -- no setup step (`seamlessd map-repo` only "+
			"overrides the derived slug)")),
		mcp.WithString("name", mcp.Description("Resume the session with this name: a sess/* name from an earlier call, "+
			"or the cc/... or cx/... on your briefing's 'Seam session' line. A new name starts a separate session under "+
			"that name; omit it to use your own session, or a fresh one")),
		mcp.WithString("model", mcp.Description("Model id powering this agent, exactly as the provider names it (e.g. claude-fable-5, gpt-5.5). Stamped onto memories/notes this session writes; hooks keep it current for Claude Code/Codex sessions, so pass it mainly from other clients")),
		// Machine identity. Only a client on a DIFFERENT machine than the daemon
		// needs these: cwd alone is ambiguous across devices, and the daemon will
		// not read its own disk to resolve another machine's path. A local client
		// sends none of them and nothing changes.
		mcp.WithString("host", mcp.Description("Machine this agent runs on (hostname). Defaults to the X-Seamless-Host header, then to the daemon's own host; pass it only when dialing a daemon on another machine")),
		mcp.WithString("repo_root", mcp.Description("Absolute git repository root enclosing cwd, resolved on YOUR machine. Required when host is not the daemon's: the daemon cannot read your filesystem to find it")),
		mcp.WithString("main_worktree_root", mcp.Description("Absolute root of the repository's MAIN checkout when repo_root is a linked worktree; defaults to repo_root")),
		mcp.WithString("repo_origin", mcp.Description("The repository's origin remote URL, which is how the same repo checked out on two machines is recognized as one project")),
	)
}

// sessionStartToolFor is session_start as this server registers it: the
// catalog's, word for word. While access requests are on, tools/list adds
// what they change for a conversation its agent-process identity names
// (sessionStartRequestsWords, offerRequests), as the switch stands for each
// request.
func (s *Server) sessionStartToolFor() mcp.Tool {
	return sessionStartTool()
}

// scopeSource says how session_start arrived at the project it bound, so the
// result can tell the agent -- in the one place it is guaranteed to look -- what
// it got and what it did not need to do.
type scopeSource int

const (
	scopeFromCWD     scopeSource = iota // the repository cwd is in (or no project at all)
	scopeFromArg                        // the project argument
	scopeFromSession                    // the session being resumed
	scopeFromOwn                        // the agent's own process-bound session
)

func (s *Server) handleSessionStart(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	name := argString(req, "name")
	cwd := argString(req, "cwd")
	model := strings.TrimSpace(argString(req, "model"))
	// Explicit arg beats the connection header beats the daemon's own host: the
	// arg is the only one an agent can correct when its transport strips headers.
	host := strings.ToLower(strings.TrimSpace(argString(req, "host")))
	if host == "" {
		host = s.callerHost(ctx)
	}
	// A session the call names is judged first, by the project it is in and
	// whatever the call pins it to: before the cwd or the project argument
	// registers anything, its row is reactivated or the connection is bound.
	if name != "" {
		if err := s.mayResume(ctx, name, strings.TrimSpace(argString(req, "project")), host, cwd); err != nil {
			return errResult("session_start", err)
		}
	}
	// Resolve the cwd to a project. A not-yet-mapped git repo gets a new
	// repo->project mapping and projects-table row, but only once the start is
	// judged (registerScope, below): a refused start registers nothing.
	placed, err := s.placeCWD(ctx, store.CWDIdentity{
		Host:     host,
		CWD:      cwd,
		RepoRoot: strings.TrimSpace(argString(req, "repo_root")),
		MainRoot: strings.TrimSpace(argString(req, "main_worktree_root")),
		Origin:   strings.TrimSpace(argString(req, "repo_origin")),
	})
	project, warning := placed.Slug, ""
	switch {
	case errors.Is(err, store.ErrRemoteRootUnknown):
		// A session on another machine that named no repo root. The session is
		// still worth having -- it just cannot be placed in a project, and saying
		// so is far better than failing the call or inventing a scope.
		warning = "host " + host + " is not this daemon's machine and sent no repo_root, " +
			"so this cwd could not be mapped to a project: the session is global. " +
			"Pass repo_root (and main_worktree_root/repo_origin) resolved on your own machine."
		s.logger.Warn("session_start: remote cwd without a repo root", "host", host, "cwd", cwd)
		project = ""
	case err != nil:
		return errResult("session_start", err)
	}

	// A project argument names the scope outright -- the way agents expect to
	// start a session, and the only way for a client with no meaningful cwd (the
	// Claude app's chat surface). It is checked against the cwd rather than
	// silently preferred: the two disagreeing is a caller mistake worth one
	// round-trip, not a coin flip.
	how := scopeFromCWD
	if raw := strings.TrimSpace(argString(req, "project")); raw != "" {
		named, created, err := s.sessionProjectArg(ctx, raw, cwd, project)
		if err != nil {
			return errResult("session_start", err)
		}
		project, how = named, scopeFromArg
		warning = "" // the project argument placed the session, so an unplaceable cwd no longer matters
		if created {
			warning = "project " + raw + " did not exist and was created; if that was a typo, " +
				"session_start again with the project you meant"
		}
	}
	// peer_auth: a session lands only where this connection's OS account may
	// write. The owner is refused a locked project it holds no lease on.
	//
	// A restricted account (peer_auth.restricted) has no project of its own to
	// land in and cannot create one, so a cwd that places it nowhere it may
	// write -- unmapped, outside any repository, or mapped to a project it does
	// not reach -- is refused. The refusal waits for the one thing that can
	// still place the call: a session of its own being resumed or adopted
	// below, which brings its project with it. (A project argument it may not
	// write was refused already, by sessionProjectArg.)
	var unplaced error
	if _, perr := access.SessionScope(ctx, project); perr != nil {
		account := access.AccountOf(ctx)
		if account == "" || how == scopeFromArg {
			return errResult("session_start", perr)
		}
		unplaced = restrictedPlacementRefusal(account, cwd, access.ReachShaped(ctx))
		project, warning = "", ""
	}
	// Whether the caller chose a scope at all. A cwd outside any repository chose
	// nothing, and neither did a call with no cwd and no project.
	pinned := how == scopeFromArg || project != ""

	// The session the call names, when it already exists: resumed below, once
	// this connection may work in it.
	var existing core.Session
	resumes := false
	if name != "" {
		existing, resumes, err = store.SessionByName(ctx, s.cfg.DB, name)
		if err != nil {
			return errResult("session_start", err)
		}
	}
	if resumes {
		if access.Locked(ctx, existing.ProjectSlug) {
			// The owner's own session, in a project locked to this connection:
			// resuming it is working in that project, so it is refused at the
			// lock, with the request that would open it.
			return errResult("session_start", s.lockedScopeRefusal(ctx, existing.ProjectSlug))
		}
		if !access.Visible(ctx, existing.ProjectSlug) {
			return errResult("session_start", fmt.Errorf("session %q is not reachable from this connection: "+
				"it belongs to a project this OS account may not reach -- choose another name", name))
		}
		// A session belongs to the principal that started it: resuming
		// another's -- the owner's by a restricted account, or a restricted
		// account's by the owner -- would be working in it.
		if !access.SessionAccountOK(ctx, existing.Account) {
			return errResult("session_start", access.SessionAccountRefusal(name))
		}
	}

	// isolation.requests: a conversation identified by its agent process
	// binds only its home, or an open project while it holds nothing fenced;
	// into a fenced project it files the move or grant request its home and
	// that project call for, and into an open one it is refused once it holds
	// fenced content (sessionStartReach). Everyone else binds as before.
	if c, ok := identifiedConversation(ctx); ok {
		if err := s.sessionStartReach(ctx, c, sessionStartDest(c, name, pinned, project, existing, resumes)); err != nil {
			return errResult("session_start", err)
		}
	}
	named := ""
	if how == scopeFromArg {
		named = project
	}
	if err := s.registerScope(ctx, placed, named); err != nil {
		return errResult("session_start", err)
	}

	// Resume a named session if it already exists.
	if resumes {
		if !pinned {
			project, how = existing.ProjectSlug, scopeFromSession
		}
		if unplaced != nil && !access.Writable(ctx, project) {
			return errResult("session_start", unplaced)
		}
		// Reactivate: a resumed session is live again. Without this a
		// completed/expired session stays terminal -- the per-call heartbeat
		// (TouchSession) only touches active sessions, so the idle reaper and
		// every active-session surface would treat the resumed agent as gone.
		prior := existing
		existing.Status = core.SessionActive
		existing.UpdatedAt = time.Now().UTC()
		if err := store.UpdateSession(ctx, s.cfg.DB, existing); err != nil {
			return errResult("session_start", err)
		}
		s.setBinding(ctx, existing.ID, project)
		noteSessionStart(ctx, project, nil, &prior)
		onceStartStands(ctx, func() {
			s.stampSessionModel(ctx, existing.ID, model)
			s.record(ctx, core.EventSessionStarted, existing.ID, project, "", map[string]any{"resumed": true})
		})
		return jsonResult(s.withStatelessHint(ctx, withWarning(withAccount(map[string]any{
			"session_id": existing.ID, "name": existing.Name,
			"project": project, "resumed": true, "scope": scopeNote(project, how),
			"briefing": s.briefing(ctx, req, host, project, "resume", existing.ID),
		}, existing.Account), warning), existing.Name, project, existing.ProjectSlug))
	}

	// The caller's own session, identified by the agent process that launched
	// this connection (agent_binding.go). Claude Code and Codex agents are already
	// bound to it, so this call only hands the connection back to it -- dropping a
	// session chosen by an earlier session_start -- and says the call was not
	// needed. A caller pinning a DIFFERENT project falls through to a fresh
	// session there instead: re-scoping its own session would leave the hooks,
	// which keep describing the repository it runs in, at odds with the binding.
	own, hasOwn := s.processSession(ctx)
	if hasOwn && !s.inferable(ctx, own) {
		// Another tree's, whose process the client names (claimedProcess): it
		// is not handed back. A call that says nothing else asks for it, and
		// is refused as one bound to it is; one that names a project starts a
		// session of its own.
		if name == "" && !pinned {
			noteBindingJudged(ctx, true)
			return errResult("session_start", familyBindingRefusal(ctx, own.ProjectSlug))
		}
		hasOwn = false
	}
	if name == "" && hasOwn && (!pinned || project == own.ProjectSlug) {
		if unplaced != nil && !access.Writable(ctx, own.ProjectSlug) {
			return errResult("session_start", unplaced)
		}
		s.clearBinding(ctx)
		stashAttribution(ctx, own.ID, own.ProjectSlug)
		noteSessionStart(ctx, own.ProjectSlug, nil, nil)
		onceStartStands(ctx, func() {
			s.stampSessionModel(ctx, own.ID, model)
			s.record(ctx, core.EventSessionStarted, own.ID, own.ProjectSlug, "",
				map[string]any{"resumed": true, "adopted": true, "agent_process": true})
		})
		return jsonResult(withWarning(withAccount(map[string]any{
			"session_id": own.ID, "name": own.Name,
			"project": own.ProjectSlug, "resumed": true, "scope": scopeNote(own.ProjectSlug, scopeFromOwn),
			"briefing": s.briefing(ctx, req, host, own.ProjectSlug, "explicit", own.ID),
		}, own.Account), warning))
	}

	// Without an agent process to identify the caller (an older seam, or a
	// client Seamless did not launch), fall back to adopting the sole active
	// ambient session sharing the cwd: with no explicit name and exactly one
	// candidate, the SessionStart hook most likely created it for this agent, so
	// resume that row instead of minting a second sess/* one. Zero or many
	// candidates fall through to a fresh session, and so does a caller pinning a
	// DIFFERENT project, as above: a session's project is its home, which a start
	// elsewhere never moves. A caller that DID name its process never gets here:
	// it owns no live ambient (or several), and a sole same-cwd ambient would then
	// be some other agent's.
	if name == "" && callerAgentProcess(ctx) == "" {
		if ambient, ok := s.soleAmbientByCWD(ctx, host, cwd); ok && (!pinned || project == ambient.ProjectSlug) {
			project = ambient.ProjectSlug
			if unplaced != nil && !access.Writable(ctx, project) {
				return errResult("session_start", unplaced)
			}
			prior := ambient
			ambient.UpdatedAt = time.Now().UTC()
			if err := store.UpdateSession(ctx, s.cfg.DB, ambient); err != nil {
				return errResult("session_start", err)
			}
			s.setBinding(ctx, ambient.ID, project)
			noteSessionStart(ctx, project, nil, &prior)
			onceStartStands(ctx, func() {
				s.stampSessionModel(ctx, ambient.ID, model)
				s.record(ctx, core.EventSessionStarted, ambient.ID, project, "",
					map[string]any{"resumed": true, "adopted": true})
			})
			return jsonResult(s.withStatelessHint(ctx, withWarning(withAccount(map[string]any{
				"session_id": ambient.ID, "name": ambient.Name,
				"project": project, "resumed": true, "scope": scopeNote(project, how),
				"briefing": s.briefing(ctx, req, host, project, "explicit", ambient.ID),
			}, ambient.Account), warning), ambient.Name, project, ambient.ProjectSlug))
		}
	}

	// Nothing of its own placed a restricted account's session: nothing is
	// created.
	if unplaced != nil {
		return errResult("session_start", unplaced)
	}
	// A name in a restricted account's namespace is that account's: the owner
	// may name its session there (and is refused it, above), never start one.
	if account, reserved := access.ReservedSessionName(ctx, name); reserved {
		return errResult("session_start", access.ReservedSessionNameRefusal(name, account))
	}
	id, err := core.NewID()
	if err != nil {
		return errResult("session_start", err)
	}
	if name == "" {
		name = "sess/" + shortID(id)
	}
	// A restricted account's session is stored, and reported, inside its own
	// namespace (store.CreateSession would qualify it anyway).
	name = access.QualifySessionName(ctx, name)
	now := time.Now().UTC()
	externalSessionID, externalClient := s.linkedExternalIdentity(ctx, host, cwd)
	sess := core.Session{
		ID: id, Name: name, ProjectSlug: project, Status: core.SessionActive,
		CWD: cwd, Host: host, Source: "explicit", Model: model,
		ExternalSessionID: externalSessionID, ExternalClient: externalClient,
		// The principal starting it, which store.CreateSession would stamp
		// anyway; set here so the result can say so.
		Account:   access.AccountOf(ctx),
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.CreateSession(ctx, s.cfg.DB, sess); err != nil {
		return errResult("session_start", err)
	}
	// No conversation holds it: a family-shaped restricted account's label
	// counts it through the process tree that started it (treeProcess).
	if externalSessionID == "" {
		if proc := treeProcess(ctx); proc != "" {
			if err := store.SetSessionTreeProcess(ctx, s.cfg.DB, id, proc); err != nil {
				return errResult("session_start", err)
			}
		}
	}
	s.setBinding(ctx, id, project)
	noteSessionStart(ctx, project, &sess, nil)
	s.record(ctx, core.EventSessionStarted, id, project, "", nil)
	return jsonResult(s.withStatelessHint(ctx, withWarning(withAccount(map[string]any{
		"session_id": id, "name": name, "project": project, "scope": scopeNote(project, how),
		"briefing": s.briefing(ctx, req, host, project, "explicit", id),
	}, sess.Account), warning), name, project, project))
}

// restrictedPlacementRefusal is session_start's refusal for a restricted
// account whose call nothing places in a project it may write: no project
// argument, and a cwd that is outside any repository, in one the owner has not
// mapped, or in one mapped to a project the account does not reach. It reads
// the same for all three, so it never tells the account which repositories are
// mapped to projects beyond its reach.
func restrictedPlacementRefusal(account, cwd string, shaped bool) error {
	rule := "the global scope is read-only for account " + account + ": a restricted account works only in " +
		"open projects that already exist -- name one with project=<slug> (project_list lists the ones it reaches)"
	if shaped {
		rule = "account " + account + " does not write the global scope: it works only in the projects project_list " +
			"shows -- name one with project=<slug>"
	}
	if cwd == "" {
		return errors.New("no cwd or project was given, and " + rule)
	}
	return errors.New("this cwd is not in a repository the owner has mapped to a project account " + account +
		" reaches, and " + rule + ", or ask the owner to map this repository to one (`seamlessd map-repo`)")
}

// withAccount adds the restricted account a session belongs to
// (core.Session.Account) to a session result, when it has one. The owner's
// sessions carry none, so their results are exactly what they were.
func withAccount(out map[string]any, account string) map[string]any {
	if account != "" {
		out["account"] = account
	}
	return out
}

// sessionProjectArg resolves session_start's project argument: validated like
// every project argument (validateProjectArg is the path-traversal defense),
// and refused when it contradicts the repository cwd is in. A new project is
// registered once the start is judged (registerScope) -- the same rule a durable
// write follows (constraint write-scope-registers-the-project-it-names), so
// naming one is an ordinary choice rather than an error that sends the agent to
// the global scope. created reports that it is new, which the caller surfaces so
// a typo is seen.
func (s *Server) sessionProjectArg(ctx context.Context, raw, cwd, cwdProject string) (project string, created bool, err error) {
	project, err = validateProjectArg(raw)
	if err != nil {
		return "", false, err
	}
	// Named outright, so refused outright rather than redirected: before the
	// conflict check (which would name the cwd's project).
	if !access.Writable(ctx, project) {
		// A tab that may ask for this project (DA-T3) files its request
		// here, and the refusal names it.
		if err, ok := s.tabStartRefusal(ctx, project); ok {
			return "", false, err
		}
		return "", false, access.Refusal(ctx, project)
	}
	// A restricted account is never told the project a cwd maps to when it may
	// not reach that project: the argument places it, and the mapping is the
	// owner's (the same reason restrictedPlacementRefusal names no project).
	hidden := access.AccountOf(ctx) != "" && !access.Visible(ctx, cwdProject)
	if cwdProject != "" && project != cwdProject && !hidden {
		return "", false, fmt.Errorf("project %q conflicts with cwd %q, which is in project %q: "+
			"pass one or the other (cwd places the session in its repository's project)", raw, cwd, cwdProject)
	}
	if project == "" {
		return "", false, nil
	}
	_, exists, err := store.ProjectBySlug(ctx, s.cfg.DB, project)
	if err != nil {
		return "", false, err
	}
	return project, !exists, nil
}

// registerScope records where a judged session_start works: the repository its
// cwd is in (placed) and the project it named, when it named one. A moved repo
// adopts its existing project here; that remap is surfaced as an event so the
// console shows the map healed itself.
func (s *Server) registerScope(ctx context.Context, placed store.CWDPlacement, named string) error {
	// A restricted account registers nothing: it cannot create a project, and
	// the map is the owner's.
	if access.AccountOf(ctx) != "" {
		return nil
	}
	if err := placed.Register(ctx, s.cfg.DB); err != nil {
		return err
	}
	if m := placed.Moved; m != nil {
		s.record(ctx, core.EventRepoMoved, "", placed.Slug, "", map[string]any{
			"slug": m.Slug, "new_path": m.NewPath, "old_paths": m.OldPaths,
		})
	}
	_, err := store.EnsureProject(ctx, s.cfg.DB, named, named)
	return err
}

// placeCWD resolves a session_start cwd to its project and writes nothing: a
// not-yet-mapped repository is placed in the project registerScope registers for
// it. A restricted account (peer_auth.restricted) only reads the map: it cannot
// create a project, so a repository the owner has not mapped places it nowhere.
func (s *Server) placeCWD(ctx context.Context, id store.CWDIdentity) (store.CWDPlacement, error) {
	if access.AccountOf(ctx) != "" {
		project, err := store.ResolveProjectForCWD(ctx, s.cfg.DB, id.Host, id.CWD)
		return store.CWDPlacement{Slug: project}, err
	}
	return store.PlaceCWD(ctx, s.cfg.DB, id, s.cfg.LocalHost)
}

// stampSessionModel records a self-reported model id on a resumed/adopted
// session. Best-effort: attribution must never fail a session_start, so an
// error logs and the session simply keeps its previous (possibly empty) model.
// No-op on an empty model -- the hooks' sniffed value survives an agent that
// does not pass one.
func (s *Server) stampSessionModel(ctx context.Context, sessionID, model string) {
	if model == "" {
		return
	}
	if err := store.SetSessionModel(ctx, s.cfg.DB, sessionID, model); err != nil {
		s.logger.Warn("session_start: set model", "error", err)
	}
}

// scopeNote explains, in the session_start result, how project scope was
// resolved -- so an agent sees what it got and what it did not need to do. The
// own-session case says outright that the call was unnecessary: that is the
// lesson that keeps a Claude Code or Codex agent from calling it again. The cwd
// case says the repo->project mapping is automatic, so `seamlessd map-repo` is
// never mistaken for a required setup step (the map grows itself on a repo's
// first session; see store.RegisterProjectForCWD).
func scopeNote(project string, how scopeSource) string {
	switch {
	case how == scopeFromOwn:
		where := fmt.Sprintf("project %q", project)
		if project == "" {
			where = "the global scope"
		}
		return "This is your own session (" + where + "). Claude Code and Codex bind it to your tool calls " +
			"automatically, so you did not need session_start for it; call session_start only to move to " +
			"another project or resume a named session."
	case project == "" && how == scopeFromArg:
		return "global scope, as named: unscoped writes from this connection land in EVERY project's briefing."
	case project == "":
		return "global scope: no project argument, and this cwd is not inside a git repo, so nothing mapped. " +
			"Pass project=<slug> here, or on each durable write, to target a project."
	case how == scopeFromArg:
		return fmt.Sprintf("project %q, as named.", project)
	case how == scopeFromSession:
		return fmt.Sprintf("project %q, the resumed session's.", project)
	default:
		return fmt.Sprintf("project %q. Repo->project mapping is automatic -- a repo maps itself to a "+
			"project on its first session, so there is no setup step. `seamlessd map-repo` only "+
			"overrides a repo's derived slug.", project)
	}
}

// briefing assembles the session_start briefing for the project the session was
// bound to, degrading to "" on error. The project is passed rather than
// re-derived from the cwd, because a project argument, a resumed session and the
// agent's own session all bind projects the cwd does not name. The failure is
// logged (it was previously discarded silently): a broken briefing should never
// fail a session_start, but it must not vanish without a trace.
//
// With repo locks on, it carries the lock lines and live peers of the checkout
// the call names, as a SessionStart hook's briefing does, and records what it
// showed on the session (sessionRepoLocks), so a client without hooks is told
// about the lock and counts as a peer of the repository too.
func (s *Server) briefing(ctx context.Context, req mcp.CallToolRequest, host, project, source, sessionID string) string {
	locks := s.sessionRepoLocks(ctx, req, sessionID)
	briefing, _, err := s.cfg.Retrieve.ProjectBriefing(ctx, project,
		retrieve.BriefingInput{Host: host, Source: source, RepoLocks: locks})
	if err != nil {
		s.logger.Warn("session_start: briefing", "error", err)
		return ""
	}
	if locks != nil && locks.Result.On {
		if err := store.RecordSessionRepoLocks(ctx, s.cfg.DB, sessionID, locks.Result.Aliases, locks.Result.Seen); err != nil {
			s.logger.Warn("session_start: record repo locks", "session_id", sessionID, "error", err)
		}
	}
	return briefing
}

// sessionRepoLocks is a session_start briefing's request for the repo locks of
// the checkout the call names: its cwd, or repo_root, main_worktree_root and
// repo_origin, read as the lock tools read them (lkAliases), so the daemon
// reads a checkout from its own disk only where lkLocalDisk allows. The
// reader's own sessions are the one started or resumed here and, for an
// agent's connection, the agent's own. nil with no session or database; the
// briefing calls its functions only while repo locks are on.
func (s *Server) sessionRepoLocks(ctx context.Context, req mcp.CallToolRequest, sessionID string) *retrieve.RepoLockInput {
	if sessionID == "" || s.cfg.DB == nil {
		return nil
	}
	return &retrieve.RepoLockInput{
		Aliases: func() []core.RepoLockAlias {
			aliases, _, named, err := s.lkAliases(ctx, req)
			if err != nil || !named {
				return nil
			}
			return aliases
		},
		Self: func() []string {
			self := []string{sessionID}
			if own, ok := s.processSession(ctx); ok && own.ID != sessionID {
				self = append(self, own.ID)
			}
			return self
		},
	}
}

// linkedExternalIdentity resolves the client/id pair to stamp on a freshly
// created explicit session, so a graceful SessionEnd closes it alongside its
// ambient rather than leaving it for the idle reaper. The agent's own
// process-bound session is the exact answer. A caller that named its process but
// owns no single live session gets no link -- any other candidate would be some
// other agent's. Only a caller that named no process falls back to the sole
// same-cwd ambient. Ambiguity yields empty values so the session falls back to
// the reaper instead of risking a link to the wrong agent. Best-effort.
func (s *Server) linkedExternalIdentity(ctx context.Context, host, cwd string) (externalSessionID, externalClient string) {
	if own, ok := s.processSession(ctx); ok && s.inferable(ctx, own) {
		return own.ExternalSessionID, own.ExternalClient
	}
	if callerAgentProcess(ctx) != "" {
		return "", ""
	}
	ambient, ok := s.soleAmbientByCWD(ctx, host, cwd)
	if !ok {
		return "", ""
	}
	return ambient.ExternalSessionID, ambient.ExternalClient
}

// soleAmbientByCWD returns the single active ambient (cc/* or cx/*) session sharing cwd --
// the unambiguous this-agent case. Zero or many candidates (no ambient yet, or two
// agents in one cwd) report ok=false so callers fall back to a fresh session rather
// than risking a cross-agent match. Best-effort: a lookup error logs and reports no
// match.
func (s *Server) soleAmbientByCWD(ctx context.Context, host, cwd string) (core.Session, bool) {
	ambients, err := store.ActiveAmbientByCWD(ctx, s.cfg.DB, host, cwd)
	if err != nil {
		s.logger.Warn("session_start: ambient lookup", "error", err)
		return core.Session{}, false
	}
	// A session in a project this OS account may not reach is never a candidate
	// (peer_auth), nor is a session another principal started in a project both
	// reach, nor, for a family-shaped account, one its own process tree did not
	// start, in an open project as in a fenced one (inferable): sharing a
	// directory makes no session the caller's.
	ambients = slices.DeleteFunc(ambients, func(a core.Session) bool {
		return !access.Visible(ctx, a.ProjectSlug) || !s.inferable(ctx, a)
	})
	if len(ambients) != 1 {
		return core.Session{}, false
	}
	return ambients[0], true
}

// sessionArgDesc documents the `session` argument of session_update/session_end.
// The default is the connection's own session -- bound automatically for a
// Claude Code or Codex agent -- so the argument is the exception, and it says
// so: the old wording ("pass it whenever you have not run session_start") taught
// agents that session_start was a prerequisite.
const sessionArgDesc = "Session to operate on: a name (the cc/<id> or cx/<id> on your briefing's 'Seam session' line, " +
	"or a sess/* name) or a session ULID. Defaults to this connection's session -- bound automatically for Claude Code " +
	"and Codex agents -- so pass it only to act on another session, or when a call reports the session as ambiguous"

func sessionUpdateTool() mcp.Tool {
	return mcp.NewTool("session_update", hintSet(),
		mcp.WithDescription("Record interim progress on the current session (working findings so far), or flag the session with verdict. Uses the bound session unless you pass one."),
		mcp.WithString("findings", mcp.Description("Working findings / progress note so far; required unless you pass verdict")),
		mcp.WithString(verdictParam, enumOf(core.SessionVerdicts), mcp.Description(sessionVerdictArgDesc)),
		mcp.WithString(verdictReasonParam, mcp.Description(sessionReasonArgDesc)),
		mcp.WithString("session", mcp.Description(sessionArgDesc)),
		mcp.WithString("session_id", mcp.Description("Session ULID to operate on; takes precedence over session and the bound session")),
	)
}

func (s *Server) handleSessionUpdate(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	findings := argString(req, "findings")
	flag, err := sessionFlagArgs(req)
	if err != nil {
		return errResult("session_update", err)
	}
	if findings == "" && !flag.set {
		return errResult("session_update", errors.New("findings is required, unless you pass verdict to flag the session"))
	}
	sess, ok, err := s.resolveSession(ctx, req)
	if err != nil {
		return errResult("session_update", err)
	}
	if !ok {
		return errResult("session_update", errNoSession)
	}
	// Findings are project knowledge, not just caller identity: they persist into
	// the session's project and its future briefings. So writing them into a
	// session resolved by an explicit session_id/session -- or inherited from an
	// ambient the connection never bound to -- is a write into THAT project, and
	// takes the same fence a note or a task does. Both directions bite: an outside
	// agent must not inject text into a sealed project's briefings, and an agent
	// inside a confidential project must not park its findings in another
	// project's session, which is the project=global leak wearing a session id.
	// favorite_set kind=session already fences on this same project, and
	// overwriting a session's findings is strictly more consequential than
	// starring it. resolveSession's precedence is untouched: the fence judges what
	// it resolved, it does not resolve anything itself.
	if err := s.fenceWrite(ctx, sess.ProjectSlug); err != nil {
		return errResult("session_update", err)
	}
	// The resolved session -- possibly an explicit session_id/session naming a
	// session this connection is not bound to -- is what this call operates on;
	// attribute its tool.call there, not to the binding/ambient guess.
	stashAttribution(ctx, sess.ID, sess.ProjectSlug)
	if findings != "" {
		// The findings' stamps go first (their only home is the index): a stamp
		// that cannot be recorded leaves the findings unwritten, and a write that
		// fails after it leaves only a warning the session's conversation earned.
		// A flag alone is metadata, and stamps nothing.
		if err := s.stampWorkItem(ctx, core.ItemKindSession, sess.ID, sess.ProjectSlug); err != nil {
			return errResult("session_update", fmt.Errorf("the findings were not recorded, because their provenance stamp could not be: %w", err))
		}
		sess.Findings = findings
		sess.UpdatedAt = time.Now().UTC()
		if err := store.UpdateSession(ctx, s.cfg.DB, sess); err != nil {
			return errResult("session_update", err)
		}
	}
	out := withAccount(map[string]any{"session_id": sess.ID, "status": string(sess.Status)}, sess.Account)
	if flag.set {
		answer, err := s.applySessionFlag(ctx, sess, flag, sess.Status != core.SessionActive)
		if err != nil {
			return errResult("session_update", err)
		}
		out["flag"] = answer
	}
	return jsonResult(out)
}

func sessionEndTool() mcp.Tool {
	return mcp.NewTool("session_end", hintSet(),
		mcp.WithDescription("Complete the current session, persisting its findings for future briefings, and optionally flag it with verdict. Uses the bound session unless you pass one."),
		mcp.WithString("findings", mcp.Required(), mcp.Description("Final findings: what was learned, decided, or left open. Prefer a tight summary (briefings show a short preview), but long findings are stored in full -- they are not rejected.")),
		mcp.WithArray("mishaps", mcp.WithStringItems(), mcp.Description(mishapsArgDesc)),
		mcp.WithString(verdictParam, enumOf(core.SessionVerdicts), mcp.Description(sessionVerdictArgDesc)),
		mcp.WithString(verdictReasonParam, mcp.Description(sessionReasonArgDesc)),
		mcp.WithString("session", mcp.Description(sessionArgDesc)),
		mcp.WithString("session_id", mcp.Description("Session ULID to operate on; takes precedence over session and the bound session")),
		mcp.WithArray(commitsParam, mcp.WithStringItems(), mcp.Description(sessionCommitsArgDesc)),
	)
}

func (s *Server) handleSessionEnd(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	findings := argString(req, "findings")
	if findings == "" {
		return errResult("session_end", errors.New("findings is required and must not be empty"))
	}
	// Commit records: read before anything changes, so a bad id refuses the
	// whole call and the session stays open for a corrected one.
	commits, err := s.commitsArg(req)
	if err != nil {
		return errResult("session_end", err)
	}
	// The flag, likewise: a bad verdict or reason refuses the whole call.
	flag, err := sessionFlagArgs(req)
	if err != nil {
		return errResult("session_end", err)
	}
	sess, ok, err := s.resolveSession(ctx, req)
	if err != nil {
		return errResult("session_end", err)
	}
	if !ok {
		return errResult("session_end", errNoSession)
	}
	// Whether the session had ended before this call: ending it here is not
	// a flag after the end, so the copy waits for the end signal that follows.
	endedBefore := sess.Status != core.SessionActive
	// Fenced exactly like session_update, and for more: an end also completes the
	// session and releases every task claim it holds, so an unfenced one lets a
	// caller outside a sealed project reach into it and drop another agent's work
	// back on the queue. The fence runs before the attribution stash so a refused
	// call is attributed to the caller, not to the session it was refused.
	//
	// With isolation.requests on, a conversation's own session still ends when
	// only the clearance rule refuses its project (unrecordedEnd): ending it
	// writes nothing of what the conversation holds, and its claims, leases and
	// grants must end with it. Its findings and mishaps are then not
	// recorded, and the answer says so.
	withheld := ""
	if err := s.fenceWrite(ctx, sess.ProjectSlug); err != nil {
		line, ok := s.unrecordedEnd(ctx, sess, err)
		if !ok {
			return errResult("session_end", err)
		}
		withheld = line
		// Its tool.call event is filed under the session's project: none of
		// what the call carried goes there.
		withholdCallText(ctx)
	}
	// Stash before completing: once the session flips to completed and its
	// bindings are evicted, neither the binding nor the active-only ambient
	// fallback can see it, and the tool.call (plus heartbeat) would land on a
	// surviving sibling session.
	stashAttribution(ctx, sess.ID, sess.ProjectSlug)
	now := time.Now().UTC()
	// A session records its own commits, behind the same fence as the rest of
	// the end, and before the end: a record refused at its bound leaves the
	// session open, so the retry without the commits still ends it.
	if len(commits) > 0 {
		if _, err := store.RecordSessionCommits(ctx, s.cfg.DB, sess.ID, sess.ID, commits, now); err != nil {
			return errResult("session_end", err)
		}
	}
	mishaps := argStrings(req, "mishaps")
	withheldMishaps := 0
	if withheld != "" {
		findings, withheldMishaps, mishaps = withheld, len(mishaps), nil
	} else if err := s.stampWorkItem(ctx, core.ItemKindSession, sess.ID, sess.ProjectSlug); err != nil {
		// Recorded findings carry the conversation's stamps, first, as
		// session_update's do; a withheld end records nothing it holds.
		return errResult("session_end", fmt.Errorf("the session was not ended, because its findings' provenance stamp could not be recorded: %w", err))
	}
	// The flag lands before the end, so a flag that fails leaves the session
	// open for the retry. A withheld end records nothing the conversation
	// holds: the flag's reason is its text, so the flag goes unrecorded with
	// the findings (flag_withheld).
	var flagAnswer map[string]any
	if flag.set && withheld == "" {
		if flagAnswer, err = s.applySessionFlag(ctx, sess, flag, endedBefore); err != nil {
			return errResult("session_end", fmt.Errorf("the session was not ended, because its flag could not be recorded: %w", err))
		}
	}
	sess.Status = core.SessionCompleted
	sess.Findings = findings
	sess.UpdatedAt = now
	if err := store.UpdateSession(ctx, s.cfg.DB, sess); err != nil {
		return errResult("session_end", err)
	}
	// A Claude Code conversation goes on reporting nothing until its
	// SessionEnd harvest, which may come late or never (the Claude app runs
	// none for a session it stops): its usage is owed from here, and the
	// daemon reads it later (store.MarkUsageOwed marks only such a
	// conversation's ambient row). Best-effort: the session has ended.
	if _, err := store.MarkUsageOwed(ctx, s.cfg.DB, sess.ID, now); err != nil {
		s.logger.Warn("mcp: session_end: mark usage owed", "session", sess.ID, "error", err)
	}
	// The session is over: drop every connection binding pointing at it, so the
	// bindings map does not grow one dead entry per ended session on a
	// long-lived daemon (sessions ended by the hook or the reaper are swept
	// separately -- see maybeSweepBindings).
	s.evictSessionBindings(sess.ID)
	// Release any task claims this session still holds so its in-flight work
	// returns to the queue rather than sitting claimed by a departed agent.
	// Keyed off the resolved sess.ID (not the connection binding) because
	// session_end may complete an ambient session this connection isn't bound to.
	released, err := store.ReleaseClaimsForSession(ctx, s.cfg.DB, sess.ID, now)
	if err != nil {
		return errResult("session_end", err)
	}
	// Its repo locks return with its claims, live or lapsed.
	locksReleased, err := store.ReleaseRepoLocksForSession(ctx, s.cfg.DB, sess.ID, now)
	if err != nil {
		return errResult("session_end", err)
	}
	// It leaves the board's channels, and what waited for it there expires.
	if _, _, err := store.EndBoardSession(ctx, s.cfg.DB, sess.ID, now); err != nil {
		return errResult("session_end", err)
	}
	// Its board conversations end with it (session_ended), each recorded.
	s.settleBoardConversations(ctx)
	// The session's leases on locked projects end with it, and its read
	// grants.
	s.revokeSessionLeases(ctx, sess.ID)
	s.revokeSessionGrants(ctx, sess.ID)
	// Self-reported mishaps land as one durable agent.mishap event each -- the
	// only record of an action no telemetry can observe (the agent confessing it
	// is the signal). Recorded before session.ended so the session's timeline
	// reads in order. Each text is scanned once, here at ingestion, for active
	// memories it names (mishapMemoryIDs); matches persist in the payload as
	// item_ids, so nothing ever re-matches against a corpus that has since
	// changed. The linkage feeds the briefing's mishap promotion
	// (store.RecentMishapItemIDs) and deliberately NOT the utility score. An
	// entry that opens with its type adds it to the payload (mishapPayload),
	// and the attribution its prefix names in parentheses with it; the
	// description stays the entry as written.
	corpus := s.mishapMatchCorpus(ctx, sess.ProjectSlug, len(mishaps))
	untyped := 0
	for _, m := range mishaps {
		payload := mishapPayload(m, s.cfg.ToolEventMaxChars, corpus)
		if _, typed := payload["type"]; !typed {
			untyped++
		}
		s.record(ctx, core.EventAgentMishap, sess.ID, sess.ProjectSlug, "", payload)
	}
	ended := map[string]any{"claims_released": released, "findings": events.Truncate(findings, s.cfg.ToolEventMaxChars)}
	out := withAccount(map[string]any{"status": "completed", "session_id": sess.ID, "claims_released": released,
		"mishaps_recorded": len(mishaps)}, sess.Account)
	if untyped > 0 {
		out["mishaps_untyped"] = untyped
	}
	if locksReleased > 0 {
		ended["locks_released"] = locksReleased
		out["locks_released"] = locksReleased
	}
	if len(commits) > 0 {
		ended["commits_recorded"] = len(commits)
		out["commits_recorded"] = len(commits)
	}
	if withheld != "" {
		out["findings_withheld"] = withheld
		if withheldMishaps > 0 {
			out["mishaps_withheld"] = withheldMishaps
		}
	}
	switch {
	case flagAnswer != nil:
		out["flag"] = flagAnswer
	case flag.set:
		out["flag_withheld"] = true
	}
	s.record(ctx, core.EventSessionEnded, sess.ID, sess.ProjectSlug, "", ended)
	return jsonResult(out)
}

// mishapMatchCorpus loads the active memories a mishap report may name: the
// session project's own plus global scope, the same visibility rule every other
// read uses -- another project's memory never matches. Skipped entirely when
// there are no mishaps. Best-effort: linkage must never fail a session_end, so
// a load error logs and the reports come through unlinked.
func (s *Server) mishapMatchCorpus(ctx context.Context, project string, mishapCount int) []core.Memory {
	if mishapCount == 0 {
		return nil
	}
	mems, err := store.ActiveMemories(ctx, s.cfg.DB, project)
	if err != nil {
		s.logger.Warn("session_end: load memories for mishap linkage", "error", err)
		return nil
	}
	return mems
}

// resolveSession loads the session the request targets: an explicit session_id
// (ULID) first, then a session name, then the connection's bound session, and
// only then a single unambiguous active ambient session. Accepting an id as well
// as a name stops a session_id= argument from being silently ignored and dropping
// to the fallback -- the call-site mistake behind an overwrite of the wrong
// agent's session. The fallback is stricter than for reads/writes: it refuses
// (errAmbiguousSession) whenever more than one active ambient session could be the
// one meant -- including two agents' ambients in the SAME repo -- because
// completing the wrong session is destructive, not merely mis-scoped.
func (s *Server) resolveSession(ctx context.Context, req mcp.CallToolRequest) (core.Session, bool, error) {
	if id := argString(req, "session_id"); id != "" {
		sess, ok, err := sessionByID(ctx, s.cfg.DB, id)
		if err == nil && !ok {
			err = fmt.Errorf("session_id %q not found", id)
		}
		return sess, ok, err
	}
	if ref := argString(req, "session"); ref != "" {
		sess, ok, err := sessionByRef(ctx, s.cfg.DB, ref)
		if err == nil && !ok {
			err = errSessionRefNotFound(ref)
		}
		return sess, ok, err
	}
	if b, ok := s.getBinding(ctx); ok {
		return sessionByID(ctx, s.cfg.DB, b.sessionID)
	}
	// The connection's own session in a locked project is still the target --
	// never another agent's ambient -- and the write fence then refuses it at
	// the lock: its findings wait for the owner's approval.
	if b, ok := s.lockedBinding(ctx); ok {
		return sessionByID(ctx, s.cfg.DB, b.sessionID)
	}
	sess, ok, ambiguous, err := s.ambientSessionTarget(ctx)
	if err != nil {
		return core.Session{}, false, err
	}
	if ambiguous {
		return core.Session{}, false, errAmbiguousSession
	}
	return sess, ok, nil
}

// ambientSessionTarget resolves the single active ambient session an unbound
// session_update/end may target, or reports ambiguity. It is stricter than
// ambientFallback: that one collapses a project's ambients to the most recent for
// provenance, which is fine for stamping an event but not for *completing* a
// session. Here more than one candidate -- across projects, or two agents' cc/* or
// cx/* ambients in one project -- yields ambiguous=true and no session, so the caller
// must name the session. Exactly one candidate (the solo-agent case) resolves.
func (s *Server) ambientSessionTarget(ctx context.Context) (sess core.Session, ok bool, ambiguous bool, err error) {
	projects, scope, _, err := s.ambientProjectsNearestFirst(ctx)
	if err != nil {
		return core.Session{}, false, false, err
	}
	switch len(projects) {
	case 0:
		return core.Session{}, false, false, nil
	case 1:
		// Single project: still ambiguous if two agents left ambients in it.
	default:
		return core.Session{}, false, true, nil
	}
	sessions, err := store.ActiveAmbientSessionsForProject(ctx, s.cfg.DB, scope, projects[0], ambientFallbackWindow)
	if err != nil {
		return core.Session{}, false, false, err
	}
	// Another principal's sessions, and another process tree's of a
	// family-shaped account, are neither a target nor a reason to call the
	// caller's own ambiguous (inferable).
	sessions = slices.DeleteFunc(sessions, func(a core.Session) bool { return !s.inferable(ctx, a) })
	if len(sessions) != 1 {
		return core.Session{}, false, len(sessions) > 1, nil
	}
	return sessions[0], true, false, nil
}

// sessionByRef resolves a session= argument: a session name, or -- when shaped
// like one -- a session ULID. Agents routinely pass the session_id a
// session_start returned as session=, and reading that only as a name turned a
// correct reference into "no active session: call session_start first", sending
// an agent that had just called it to call it again.
//
// Under peer_auth a session in a project this connection's OS account may not
// reach is reported as not found, exactly like a name that matches nothing: a
// handle is how a call adopts a session's project, so honoring one would be a
// way around every fence. A session in a project the owner has locked is the
// owner's own and is found; it binds nothing (getBinding drops it), and every
// use of it is refused at the lock (lockedBinding, the write fence).
//
// A restricted account's names read inside its own namespace
// (store.SessionByName, access.QualifySessionName), so by name it finds only
// sessions it started, and the owner's "sess/x" is simply not found for it,
// wherever that session is. A session in a reachable project that another
// principal started and that the caller still reached -- a restricted
// account's, named by the owner by its qualified name, or the owner's, named
// by a restricted account by its ULID (access.SessionAccountOK) -- is refused
// outright with access.SessionAccountRefusal: a session belongs to the
// principal that started it, and every caller that names a session (the
// session= handle, resolveSession, resolveActor) acts in it.
func sessionByRef(ctx context.Context, db *sql.DB, ref string) (core.Session, bool, error) {
	sess, ok, err := store.SessionByName(ctx, db, ref)
	if err == nil && !ok && store.LooksLikeSessionULID(ref) {
		sess, ok, err = store.SessionByID(ctx, db, ref)
	}
	if err != nil || !ok {
		return core.Session{}, false, err
	}
	return reachableSession(ctx, sess, ref)
}

// sessionByID is store.SessionByID under the same peer_auth rules as
// sessionByRef: a session this connection's OS account may not reach is not
// found, and another principal's session is refused.
func sessionByID(ctx context.Context, db *sql.DB, id string) (core.Session, bool, error) {
	sess, ok, err := store.SessionByID(ctx, db, id)
	if err != nil || !ok {
		return core.Session{}, false, err
	}
	return reachableSession(ctx, sess, id)
}

// reachableSession applies sessionByRef's two peer_auth rules to a loaded
// session the caller named as ref: an unreachable project's session is not
// found, another principal's is refused.
func reachableSession(ctx context.Context, sess core.Session, ref string) (core.Session, bool, error) {
	if !access.Visible(ctx, sess.ProjectSlug) && !access.Locked(ctx, sess.ProjectSlug) {
		return core.Session{}, false, nil
	}
	if !access.SessionAccountOK(ctx, sess.Account) {
		return core.Session{}, false, access.SessionAccountRefusal(ref)
	}
	return sess, true, nil
}

// errSessionRefNotFound is the refusal for a session= that names nothing. It
// says what the argument takes, because the usual cause is passing the wrong
// kind of value rather than a wrong one.
func errSessionRefNotFound(ref string) error {
	return fmt.Errorf("session %q not found: session= takes a session name -- the cc/... or cx/... on your "+
		"briefing's 'Seam session' line, or a sess/* name -- or a session ULID", ref)
}

// withWarning attaches a non-fatal warning to a tool result. It is only ever
// added when something the caller can FIX went wrong (an unplaceable remote
// cwd); a result with no warning key is unchanged, so no existing caller sees a
// new field.
func withWarning(out map[string]any, warning string) map[string]any {
	if warning != "" {
		out["warning"] = warning
	}
	return out
}

// shortID returns the last 8 characters of a ULID, lowercased, for a readable
// generated session name.
func shortID(id string) string {
	if len(id) <= 8 {
		return strings.ToLower(id)
	}
	return strings.ToLower(id[len(id)-8:])
}
