package warrants

// Warrant-bound task filing (plan dispatcher-hub, S2): the one way a write
// leaves an executor. An executor whose config entry has a file_tasks block
// claims a warrant of one of its filing actions, checks its content by its own
// rules, and asks Seamless with tasks_file warrant=<id> to create the task
// that warrant asks for. Seamless takes the task's project, title, body and
// plan from the warrant's own params, byte for byte, never from the
// executor's arguments: the executor may file or refuse a request, never
// change one. So a compromised executor files only what a requester asked
// for, and a requester files only through the executor's check.
//
// Every refusal names its reason code (store.FilingRefusalCodes) and is
// recorded as access.refused, surface tasks_file, with the id of the stored
// warrant the call named, if any, and no text: never the executor's argument.
// A filing records task.filed: ids, the label, sizes and the content hash,
// never the title or the body. Filing sends no receipt: the executor receipts
// the warrant itself, as for any action.
//
// A filed task names its requester by session id, never by the session's
// name, which the requester chooses; its filing mark vouches only for the
// warrant's own words (core.TaskFiling, store.UpdateTask). A claim is no
// standing credential: a warrant past its expiry files nothing.

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
	"github.com/arctop/seamless/warrant"
)

// SurfaceFile is the surface a refused filing is recorded under, and the
// tool's name.
const SurfaceFile = "tasks_file"

// The params a filing action's warrant carries: project and title always,
// a body and a plan optionally. Nothing else is a task's.
//
// A warrant's strings carry no control character (the warrant package's
// version 1 rule, which keeps a param from faking lines where a page or a
// terminal renders the bytes the owner signs), so body is one line. A body of
// several lines comes as body_lines instead: an array of strings, each a line
// without its newline, which the task's body joins with "\n". A warrant
// carries one of the two, never both.
const (
	FileParamProject   = "project"
	FileParamTitle     = "title"
	FileParamBody      = "body"
	FileParamBodyLines = "body_lines"
	FileParamPlan      = "plan"
)

// fileParams lists them.
var fileParams = []string{FileParamProject, FileParamTitle, FileParamBody, FileParamBodyLines, FileParamPlan}

// MaxFiledTitle is the longest title a filing takes, in bytes.
const MaxFiledTitle = 200

// planSlugRe is a filed task's plan: lowercase ASCII letters and digits in
// runs joined by single dashes, as core.Slugify makes of an ASCII title, at
// most core.SlugMaxRunes long.
var planSlugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// ValidPlanSlug reports whether s is a plan slug a filing takes.
func ValidPlanSlug(s string) bool { return len(s) <= core.SlugMaxRunes && planSlugRe.MatchString(s) }

// ExecutorCreator is a filed task's created_by: the executor principal, by
// its name (access.ExecutorDestination's form).
func ExecutorCreator(name string) string { return access.ExecutorDestination(name) }

// Filed is what one filing made.
type Filed struct {
	Task    core.Task
	Warrant store.Warrant
	// Hash is the task's content hash (store.TaskContentHash), the hash an
	// approval of it would record.
	Hash string
}

// FileTask files the task warrant id asks for, for the executor ctx speaks
// for (tasks_file). The steps, each refusing with its reason code: the caller
// is an executor whose entry has file_tasks (not_filing_action); the warrant
// is addressed to it and claimed by it (not_claimed) with no receipt yet
// (receipted); no task was filed for it (already_filed, which names the task:
// it answers before the expiry, so an executor that filed, lost the answer and
// asks again after the warrant expired learns the task it filed); the warrant
// is not expired (expired); its catalog/action is one of file_tasks.actions
// (not_filing_action); its params are a task (params) within the limits
// (size); the destination is one file_tasks.into lists and the owner has not
// locked (destination); and, inside the filing's transaction, the destination
// is a registered open project in no fenced family (destination), the warrant
// still claimed, unfiled and unexpired, and with file_tasks.under set a valid
// signed scope warrant of that action covers the destination
// (no_valid_chain).
func (s *Service) FileTask(ctx context.Context, id string) (Filed, error) {
	exec, ok := s.executor(ctx)
	if !ok {
		s.recordRefused(ctx, RefusedExecutor, SurfaceExecutor, SurfaceFile, "")
		return Filed{}, fmt.Errorf("%w: only a configured executor files tasks", ErrNotExecutor)
	}
	// The argument is the executor's words until it names a stored warrant:
	// a refusal records the stored warrant's id, never the argument.
	w, found, err := store.WarrantByID(ctx, s.cfg.DB, id)
	if err != nil {
		return Filed{}, err
	}
	stored := ""
	if found {
		stored = w.ID
	}
	ft := exec.FileTasks
	if ft == nil || !access.ExecutorFiles(ctx) {
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingNotFilingAction,
			"executor %s files no tasks: its warrants.executors entry has no file_tasks block", exec.Name))
	}
	now := s.now()
	switch {
	case !found || w.Executor != exec.Name:
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingNotClaimed,
			"no warrant %s addressed to %s", id, exec.Name))
	case w.State == store.WarrantExecuted || w.State == store.WarrantRefused:
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingReceipted,
			"warrant %s is %s: its receipt was sent, and a filing comes before the receipt", id, w.State))
	case w.State != store.WarrantClaimed || w.ClaimedBy != exec.Name:
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingNotClaimed,
			"warrant %s is %s, not claimed by %s: claim it (warrant_claim) before filing its task", id, w.State, exec.Name))
	}
	// A task filed already answers before the expiry: a retry after a lost
	// answer learns the task it filed, however late it comes.
	if prior, filed, err := store.TaskFiledFor(ctx, s.cfg.DB, w.ID); err != nil {
		return Filed{}, err
	} else if filed {
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingAlreadyFiled,
			"warrant %s already filed task %s: a warrant files one task, once", w.ID, prior))
	}
	switch {
	case !now.Before(w.ExpiresAt):
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingExpired,
			"warrant %s expired at %s: a claim files its task before the warrant expires; send a refused receipt, and "+
				"the requester asks again", id, core.FormatTime(w.ExpiresAt)))
	case !ft.Files(w.Catalog, w.Action):
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingNotFilingAction,
			"warrant %s is %s/%s, which is not one of %s's file_tasks.actions ([%s])", id, w.Catalog, w.Action, exec.Name,
			strings.Join(ft.Actions, ", ")))
	}
	// The requesting session's label now, not as it stood at the request: a
	// tab that heard a converse conversation since has nothing filed for it.
	if w.RequesterSession != "" {
		g, err := store.SessionClearance(ctx, s.cfg.DB, w.RequesterSession, now)
		if err != nil {
			return Filed{}, err
		}
		if len(g.ConverseHeard()) > 0 {
			return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingConverse,
				"warrant %s's requesting session talked with a project through its converse list since it asked: "+
					"nothing is filed for it -- send a refused receipt", id))
		}
	}
	pw, err := warrant.ParseWarrant(w.Canonical)
	if err != nil {
		return Filed{}, fmt.Errorf("warrants: stored warrant %s: %w", w.ID, err)
	}
	p, err := filingParams(pw.Params, ft.BodyLimit())
	if err != nil {
		return Filed{}, s.refuseFiling(ctx, stored, err)
	}
	if !ft.Lands(p.project) || !access.ExecutorFilesInto(ctx, p.project) {
		return Filed{}, s.refuseFiling(ctx, stored, store.RefuseFiling(store.FilingDestination,
			"project %s is not a destination %s may file into now: file_tasks.into lists the projects it may, and a "+
				"locked one is none", p.project, exec.Name))
	}

	taskID, err := core.NewID()
	if err != nil {
		return Filed{}, err
	}
	held, err := s.filingHeld(ctx, w)
	if err != nil {
		return Filed{}, err
	}
	t := core.Task{
		ID: taskID, ProjectSlug: p.project, Title: p.title, Body: p.body, PlanSlug: p.plan, Status: core.TaskOpen,
		Kind: core.TaskKindStep, CreatedBy: ExecutorCreator(exec.Name), CreatedAt: now, UpdatedAt: now,
		Filed: core.TaskFiling{Warrant: w.ID, For: requesterRef(w), Via: ft.Label},
	}
	if w.RequesterAccount != config.WarrantOwnerRequester {
		// The words are the requester's: a restricted account's label rides
		// on the task as on any task it wrote.
		t.Account = w.RequesterAccount
	}
	proposed := ft.Proposes(p.project)
	if proposed {
		t.Approval.State = core.TaskApprovalProposed
	}
	var stamps []core.Stamp
	for _, entry := range held {
		if entry != p.project {
			stamps = append(stamps, core.Stamp{Project: entry, Via: core.StampViaWarrant, Ref: w.ID})
		}
	}
	task, err := store.FileTask(ctx, s.cfg.DB, store.FileTaskRequest{Task: t, Executor: exec.Name, Stamps: stamps,
		Check: s.underCheck(ft, p.project, now), Now: now})
	if err != nil {
		if store.FilingCode(err) != "" {
			return Filed{}, s.refuseFiling(ctx, stored, err)
		}
		return Filed{}, err
	}
	hash, err := store.TaskContentHash(task)
	if err != nil {
		return Filed{}, err
	}
	s.recordEvent(ctx, core.Event{Kind: core.EventTaskFiled, ProjectSlug: task.ProjectSlug, ItemID: task.ID,
		Payload: map[string]any{
			"warrant": w.ID, "executor": exec.Name, "label": ft.Label, "catalog": w.Catalog, "warrant_action": w.Action,
			"requester_account": w.RequesterAccount, "requester_session": w.RequesterSession, "hash": hash,
			"title_bytes": len(task.Title), "body_bytes": len(task.Body), "proposed": proposed,
		}})
	s.recordEvent(ctx, core.Event{Kind: core.EventTaskTransition, ProjectSlug: task.ProjectSlug, ItemID: task.ID,
		Payload: map[string]any{"to": string(core.TaskOpen), "created": true, "via": SurfaceFile}})
	return Filed{Task: task, Warrant: w, Hash: hash}, nil
}

// filed is a filing's params as the task takes them.
type filed struct {
	project, title, body, plan string
}

// filingParams reads a filing action's params: project and title strings,
// an optional body string or body_lines array of strings (joined with "\n"),
// an optional plan string, and nothing else. Each fault refuses with its
// code: a missing, non-string or unknown field, a title on more than one line
// or one validate.Title refuses, or a plan that is no plan slug is params; an
// empty or long title, or a body over limit bytes, is size; a project that is
// no project slug, or the global scope, is destination.
func filingParams(params map[string]any, limit int) (filed, error) {
	var out filed
	for _, k := range slices.Sorted(maps.Keys(params)) {
		if !slices.Contains(fileParams, k) {
			return filed{}, store.RefuseFiling(store.FilingParams, "the warrant's params carry %q, which no task takes: "+
				"a filing takes %s", k, strings.Join(fileParams, ", "))
		}
	}
	str := func(key string, required bool) (string, error) {
		v, ok := params[key]
		if !ok {
			if required {
				return "", store.RefuseFiling(store.FilingParams, "the warrant's params carry no %s", key)
			}
			return "", nil
		}
		sv, ok := v.(string)
		if !ok {
			return "", store.RefuseFiling(store.FilingParams, "the warrant's %s is not a string", key)
		}
		return sv, nil
	}
	var err error
	if out.project, err = str(FileParamProject, true); err != nil {
		return filed{}, err
	}
	if out.title, err = str(FileParamTitle, true); err != nil {
		return filed{}, err
	}
	if out.body, err = str(FileParamBody, false); err != nil {
		return filed{}, err
	}
	if raw, ok := params[FileParamBodyLines]; ok {
		if _, both := params[FileParamBody]; both {
			return filed{}, store.RefuseFiling(store.FilingParams, "the warrant's params carry both body and body_lines: "+
				"a filing takes one")
		}
		list, ok := raw.([]any)
		if !ok {
			return filed{}, store.RefuseFiling(store.FilingParams, "the warrant's body_lines is not an array of strings")
		}
		lines := make([]string, 0, len(list))
		for _, e := range list {
			line, ok := e.(string)
			if !ok {
				return filed{}, store.RefuseFiling(store.FilingParams, "the warrant's body_lines holds a value that is not a string")
			}
			lines = append(lines, line)
		}
		out.body = strings.Join(lines, "\n")
	}
	if out.plan, err = str(FileParamPlan, false); err != nil {
		return filed{}, err
	}
	switch slug, perr := validate.Project(out.project); {
	case perr != nil || slug != out.project:
		return filed{}, store.RefuseFiling(store.FilingDestination, "the warrant's project %q is not a project slug", out.project)
	case slug == "":
		return filed{}, store.RefuseFiling(store.FilingDestination, "the warrant names the global scope: a filed task lands "+
			"in a project")
	}
	switch {
	case out.title == "" || len(out.title) > MaxFiledTitle:
		return filed{}, store.RefuseFiling(store.FilingSize, "the title is %d bytes: a filed task's title is 1 to %d bytes",
			len(out.title), MaxFiledTitle)
	case strings.ContainsAny(out.title, "\r\n"):
		return filed{}, store.RefuseFiling(store.FilingParams, "the title runs over more than one line: a filed task's "+
			"title is one line")
	case validate.Title(out.title) != nil:
		return filed{}, store.RefuseFiling(store.FilingParams, "the title holds a character no task title takes (a null "+
			"byte or a backslash)")
	case len(out.body) > limit:
		return filed{}, store.RefuseFiling(store.FilingSize, "the body is %d bytes, over file_tasks.max_body_bytes (%d)",
			len(out.body), limit)
	case out.plan != "" && !ValidPlanSlug(out.plan):
		return filed{}, store.RefuseFiling(store.FilingParams, "the plan %q is no plan slug (lowercase letters and digits "+
			"joined by single dashes, at most %d characters)", out.plan, core.SlugMaxRunes)
	}
	return out, nil
}

// requesterRef is the requesting session as a filed task names it
// (core.TaskFiling.For): its id, as the warrant's record holds it, and never
// its name. A session's name is the requester's to choose (session_start
// name=), so it could carry a fenced family's words into the open
// destination beside the params, where no executor's check reads them; the
// id is Seamless's own. A warrant no session filed names its requester's
// account, a configured name.
func requesterRef(w store.Warrant) string {
	if w.RequesterSession == "" {
		return w.RequesterAccount
	}
	return w.RequesterSession
}

// filingHeld is the label a filed task is stamped with: what the requesting
// conversation held when it filed the warrant (store.Warrant.Held), or, for a
// warrant filed before that was recorded, its project when that is fenced,
// normalized through the fence topology as the clearance rule reads it.
func (s *Service) filingHeld(ctx context.Context, w store.Warrant) ([]string, error) {
	if w.HeldRecorded {
		return w.Held, nil
	}
	if w.Project == "" {
		return nil, nil
	}
	fenced, err := projectFenced(ctx, s.cfg.DB, w.Project)
	if err != nil || !fenced {
		return nil, err
	}
	topo, err := store.FenceTopology(ctx, s.cfg.DB)
	if err != nil {
		return nil, fmt.Errorf("warrants: %w", err)
	}
	return access.HeldGrants([]string{w.Project}, topo).Label(), nil
}

// underCheck is the filing's file_tasks.under check, run inside its
// transaction: nil without under; otherwise a valid signed scope warrant of
// that action -- WR5's validity read of each of its chains -- whose scope's
// projects list project or "*" must exist, or the filing is refused
// (no_valid_chain).
func (s *Service) underCheck(ft *config.WarrantFileTasks, project string, now time.Time) func(context.Context, *sql.Tx) error {
	if ft.Under == "" {
		return nil
	}
	return func(ctx context.Context, tx *sql.Tx) error {
		catalog, action, _ := config.SplitWarrantAction(ft.Under)
		chains, err := store.ScopeChainsTx(ctx, tx, catalog, action)
		if err != nil {
			return err
		}
		for _, chain := range chains {
			links, err := store.WarrantChainTx(ctx, tx, chain)
			if err != nil {
				return err
			}
			v := validityOf(chain, links, now)
			if v.Status != ValidityValid || v.Warrant == nil {
				continue
			}
			sw, err := warrant.ParseWarrant(v.Warrant.Canonical)
			if err != nil {
				return fmt.Errorf("warrants: stored warrant %s: %w", v.Warrant.ID, err)
			}
			if sw.Scope != nil && scopeCovers(sw.Scope.Projects, project) {
				return nil
			}
		}
		return store.RefuseFiling(store.FilingNoValidChain, "no valid signed scope warrant of %s covers project %s "+
			"(file_tasks.under): its chain is unsigned, expired or revoked, or its scope's projects leave %s out. Right "+
			"after setup this usually means the standing warrant is not signed yet", ft.Under, project, project)
	}
}

// scopeCovers reports whether a scope warrant's projects cover project: they
// list it, or "*".
func scopeCovers(projects []string, project string) bool {
	return slices.Contains(projects, project) || slices.Contains(projects, "*")
}

// refuseFiling records a refused filing as access.refused -- its reason code,
// surface and tool tasks_file, the executor and, when the call named one, the
// stored warrant's id, never text -- and returns err. stored is the id of the
// warrant the executor's argument named, "" when it named none: the argument
// itself is the executor's words, so it reaches neither the event nor the
// rate limiter's key.
func (s *Service) refuseFiling(ctx context.Context, stored string, err error) error {
	code := store.FilingCode(err)
	if code == "" || s.cfg.Events == nil {
		return err
	}
	exec := access.ExecutorOf(ctx)
	ok, suppressed := s.refused.allow(code+"\x00"+SurfaceFile+"\x00"+exec+"\x00"+stored, s.now())
	if !ok {
		return err
	}
	payload := map[string]any{"reason": code, "surface": SurfaceFile, "tool": SurfaceFile, "executor": exec}
	if stored != "" {
		payload["warrant"] = stored
	}
	if suppressed > 0 {
		payload["suppressed"] = suppressed
	}
	if _, rerr := s.cfg.Events.Record(ctx, core.Event{Kind: core.EventAccessRefused, Payload: payload}); rerr != nil {
		s.logger.Warn("warrants: record access.refused", "error", rerr)
	}
	return err
}
