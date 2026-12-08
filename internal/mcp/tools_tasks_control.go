package mcp

// The control view (plan family-fences-board-warrants, FF5; FF1 section 5 as
// the G1 answers revised it). A family-shaped restricted account's control
// list names compartments of its family and standalone fenced projects whose
// tasks it reads as metadata only (access.Controls, store.CanReadMeta): a
// dispatcher that sees where work stands without reading what anyone wrote.
// No tool is added (owner answer F5): for a controlled project the existing
// task tools answer in one fixed shape --
//
//   - tasks_list project=, tasks_list id= and tasks_ready project= [plan=]:
//     one fixed row a task (controlRows) and nothing else, whatever it sets;
//   - tasks_add project=: a proposal, a real task in its plan held for the
//     owner's approval (store.CanPropose), answered with its row;
//   - tasks_update on the caller's own proposal, until the owner approves it:
//     an adjustment or a drop, answered with its row.
//
// Every other tool, and every other call into a controlled project, is
// refused as for any project outside the reach: a controlled project is never
// Visible and never Writable. Reading the view adds nothing to the caller's
// label -- its fields are ids, enums, times, hashes and the gate's words,
// which the owner made a deliberate window out (F6) -- and the agent that
// sets a gate in a controlled project is told so (gateNotice).
//
// A warrant executor whose entry lists control projects (warrants.executors
// control, FF5b) reads them through the same view, in a row of its own
// (executorRows): the task's project and plan slugs, its kind, whether its
// gate is open (never the gate's words) and each readable dependency's
// status, beside the id, status, approval and time. It is offered tasks_list
// and tasks_ready alone, and writes nothing; any task read its control list
// does not answer is refused alike, so a project outside the list reads as one
// that does not exist (executorReadRefusal).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// gateKeyControl is the row's gate: whether it is open, and its who, what,
// decision and ready-when words ("" when unset).
const gateKeyControl = "gate"

// controlWithheld is every row's withheld list: what an agent wrote or chose,
// and who worked the task. Fixed, whether or not a task sets them.
var controlWithheld = []string{"title", "body", "plan", "claimed_by", "created_by", "commits"}

// controlWithheldReason is every row's withheld reason.
const controlWithheldReason = "this connection reads this project's tasks through its control view: ids, statuses, gates, " +
	"dependencies, approval and times, never what an agent wrote. The listed fields are omitted whether or not they are set."

// hasControlView reports whether the request's View controls any project, so
// a call that names a task by id looks its project up for the control view
// only when one could answer.
func hasControlView(ctx context.Context) bool {
	v, _ := access.FromContext(ctx)
	return len(v.Controlled()) > 0
}

// controlView reports whether this call reads project's tasks through a
// control view: the request's View controls it (access.Controls) and the
// metadata read class lets the caller's scope read it (store.CanReadMeta).
// It is the one place the task tools ask, so an executor's configured
// principal (WR2) joins the view here.
func (s *Server) controlView(ctx context.Context, project string) (bool, error) {
	if project == "" || !access.Controls(ctx, project) {
		return false, nil
	}
	caller := ""
	if access.ExecutorOf(ctx) == "" {
		// An executor acts in no scope: there is none to ask for.
		caller = s.callerScope(ctx)
	}
	return store.CanReadMeta(ctx, s.cfg.DB, caller, project)
}

// executorTaskReads are the task tools a warrant executor with a control
// list is offered beside the warrant tools (warrantFilter): reads, and only
// of what its control list names.
var executorTaskReads = []string{"tasks_list", "tasks_ready"}

// executorReadRefusal refuses a warrant executor's task read that its
// control list does not answer: a project the list does not name, one that
// does not exist and the implicit scope alike, in the View's one text, which
// names no project, recorded as any peer_auth refusal is.
func (s *Server) executorReadRefusal(ctx context.Context, project string) error {
	err := &fenceRefusal{reason: screening.RefusedPeerUnreach, err: access.Refusal(ctx, project)}
	s.noteRefusal(ctx, err, project)
	return err
}

// executorWithheld is every executor row's withheld list (executorRows):
// what an agent wrote or chose, and who worked the task. Fixed, whether or
// not a task sets them.
var executorWithheld = []string{"title", "body", "gate.who", "gate.what", "gate.decision", "gate.ready_when", "claimed_by",
	"created_by", "commits"}

// executorWithheldReason is every executor row's withheld reason.
const executorWithheldReason = "this connection is a warrant executor reading this project's tasks through its control " +
	"list: ids, slugs, statuses, kinds, whether a gate is open, dependencies, approval and times, never what an agent " +
	"wrote. The listed fields are omitted whether or not they are set."

// executorRows renders tasks as a warrant executor's control rows (FF5b).
// Every row has exactly these keys, fixed whatever a task sets
// (TestExecutorControl_ExactRow pins them): id, project, plan ("" for none),
// status, kind (step or gate), gate {open}, depends_on [{id, status}],
// approval {state, hash}, updated_at and the withheld marker. depends_on
// keeps the dependencies whose project the executor reads too
// (store.CanReadMeta); one elsewhere, or one that names no task anymore,
// drops out as if it did not exist -- tasks_ready's groups still judge every
// dependency, so a task such a dependency blocks is never in its ready list.
func (s *Server) executorRows(ctx context.Context, tasks []core.Task) ([]map[string]any, error) {
	var ids []string
	for _, t := range tasks {
		ids = append(ids, t.DependsOn...)
	}
	deps, err := store.TasksByIDs(ctx, s.cfg.DB, ids)
	if err != nil {
		return nil, err
	}
	meta := s.taskMetaReader(ctx)
	out := make([]map[string]any, len(tasks))
	for i, t := range tasks {
		list := make([]map[string]any, 0, len(t.DependsOn))
		for _, id := range t.DependsOn {
			d, known := deps[id]
			if !known {
				continue
			}
			ok, err := meta(d.ProjectSlug)
			if err != nil {
				return nil, err
			}
			if ok {
				list = append(list, map[string]any{"id": id, "status": string(d.Status)})
			}
		}
		kind := t.Kind
		if kind == "" {
			kind = core.TaskKindStep
		}
		read := store.ApprovalReadOf(t)
		out[i] = map[string]any{
			"id":           t.ID,
			"project":      t.ProjectSlug,
			"plan":         t.PlanSlug,
			"status":       string(t.Status),
			"kind":         string(kind),
			gateKeyControl: map[string]any{"open": t.Gate.Open()},
			"depends_on":   list,
			"approval":     map[string]any{"state": read.State.Word(), "hash": read.Hash},
			"updated_at":   core.FormatTime(t.UpdatedAt),
			withheldKey:    map[string]any{"fields": executorWithheld, "reason": executorWithheldReason},
		}
	}
	return out, nil
}

// controlledTask loads the task id names when the call reads its project
// through a control view; ok is false for every other task, missing ones
// included, which the caller answers as it always has.
func (s *Server) controlledTask(ctx context.Context, id string) (core.Task, bool, error) {
	if !hasControlView(ctx) {
		return core.Task{}, false, nil
	}
	t, err := store.TaskByID(ctx, s.cfg.DB, id)
	if errors.Is(err, store.ErrTaskNotFound) {
		return core.Task{}, false, nil
	}
	if err != nil {
		return core.Task{}, false, err
	}
	ok, err := s.controlView(ctx, t.ProjectSlug)
	if err != nil || !ok {
		return core.Task{}, false, err
	}
	return t, true, nil
}

// controlRows renders tasks as control view rows. Every row has the same
// keys, in no other combination (TestControlView_FixedRowPerTool pins them):
// fixed per tool, never the keys a task happens to set, so the row is never a
// probe for which fields are.
// depends_on keeps the ids whose project the caller may read the metadata of
// (store.CanReadMeta), and an id that names no task anymore; any other drops
// out, as an edge out of the caller's sight does everywhere.
func (s *Server) controlRows(ctx context.Context, project string, tasks []core.Task) ([]map[string]any, error) {
	if access.ExecutorOf(ctx) != "" {
		return s.executorRows(ctx, tasks)
	}
	secret, err := store.PlanRefSecret(ctx, s.cfg.DB)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, t := range tasks {
		ids = append(ids, t.DependsOn...)
	}
	projects, err := store.TaskProjects(ctx, s.cfg.DB, ids)
	if err != nil {
		return nil, err
	}
	meta := s.taskMetaReader(ctx)
	out := make([]map[string]any, len(tasks))
	for i, t := range tasks {
		deps := make([]string, 0, len(t.DependsOn))
		for _, dep := range t.DependsOn {
			if p, known := projects[dep]; known {
				ok, err := meta(p)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
			}
			deps = append(deps, dep)
		}
		read := store.ApprovalReadOf(t)
		out[i] = map[string]any{
			"id":     t.ID,
			"status": string(t.Status),
			gateKeyControl: map[string]any{"open": t.Gate.Open(), "who": t.Gate.Who, "what": t.Gate.What,
				"decision": t.Gate.Decision, "ready_when": t.Gate.ReadyWhen},
			"depends_on": deps,
			"updated_at": core.FormatTime(t.UpdatedAt),
			"approval":   map[string]any{"state": read.State.Word(), "hash": read.Hash},
			"plan_ref":   store.OpaquePlanRef(secret, project, t.PlanSlug),
			withheldKey:  map[string]any{"fields": controlWithheld, "reason": controlWithheldReason},
		}
	}
	return out, nil
}

// controlRow is controlRows for one task.
func (s *Server) controlRow(ctx context.Context, t core.Task) (map[string]any, error) {
	rows, err := s.controlRows(ctx, t.ProjectSlug, []core.Task{t})
	if err != nil {
		return nil, err
	}
	return rows[0], nil
}

// controlPlan resolves a control view's plan= to the slug it names in
// project: a plan_ref its rows carry, or a slug the caller's own account
// filed a task under there (its own proposals' plan). Any other slug
// resolves to none, answered as an empty plan, exactly as a plan that does
// not exist: a plan's slug is that project's words, and the view must not be
// a way to guess them one by one. ok is false for no plan= at all. A warrant
// executor's rows carry plan slugs (FF5b), so its plan= is the slug itself.
func (s *Server) controlPlan(ctx context.Context, project, plan string) (slug string, ok bool, err error) {
	if plan == "" {
		return "", false, nil
	}
	if access.ExecutorOf(ctx) != "" {
		return plan, true, nil
	}
	slugs, err := store.DistinctPlanSlugsForProject(ctx, s.cfg.DB, project)
	if err != nil {
		return "", true, err
	}
	secret, err := store.PlanRefSecret(ctx, s.cfg.DB)
	if err != nil {
		return "", true, err
	}
	for _, sl := range slugs {
		if store.OpaquePlanRef(secret, project, sl) == plan {
			return sl, true, nil
		}
	}
	if !slices.Contains(slugs, plan) {
		return "", true, nil
	}
	filed, err := store.PlanFiledBy(ctx, s.cfg.DB, project, plan, access.AccountOf(ctx))
	if err != nil || !filed {
		return "", true, err
	}
	return plan, true, nil
}

// controlList answers tasks_list project= for a controlled project: its
// tasks outside a plan, or one plan's (controlPlan), as rows.
func (s *Server) controlList(ctx context.Context, project string, status core.TaskStatus, plan string) (*mcp.CallToolResult, error) {
	slug, planned, err := s.controlPlan(ctx, project, plan)
	if err != nil {
		return errResult("tasks_list", err)
	}
	var tasks []core.Task
	switch {
	case planned && slug == "":
	case planned:
		tasks, err = store.ListTasksForPlan(ctx, s.cfg.DB, project, status, slug)
	default:
		tasks, err = store.ListTasks(ctx, s.cfg.DB, project, status)
	}
	if err != nil {
		return errResult("tasks_list", err)
	}
	rows, err := s.controlRows(ctx, project, tasks)
	if err != nil {
		return errResult("tasks_list", err)
	}
	return jsonResult(map[string]any{"project": project, "tasks": rows})
}

// controlByID answers tasks_list id= for a task in a controlled project. Its
// earlier bodies are its content: asked for, the call is refused.
func (s *Server) controlByID(ctx context.Context, t core.Task, revisions bool) (*mcp.CallToolResult, error) {
	if revisions {
		return errResult("tasks_list", fmt.Errorf("task %s is in project %s, which this connection reads through its "+
			"control view: a task's earlier bodies are what an agent wrote, which that view never reads", t.ID, t.ProjectSlug))
	}
	row, err := s.controlRow(ctx, t)
	if err != nil {
		return errResult("tasks_list", err)
	}
	return jsonResult(map[string]any{"project": t.ProjectSlug, "tasks": []map[string]any{row}})
}

// metaQueue answers tasks_ready for an explicit project the caller reads as
// metadata only: through a control view (controlQueue), or -- for a plan's
// steps -- as a member of the project's fenced family (familyPlanSteps). ok
// is false for every other call, which tasks_ready answers as it always has.
func (s *Server) metaQueue(ctx context.Context, req mcp.CallToolRequest) (map[string]any, bool, error) {
	project, plan := argString(req, "project"), argString(req, "plan")
	if project == "" {
		return nil, false, nil
	}
	controlled, err := s.controlView(ctx, project)
	if err != nil {
		return nil, false, err
	}
	if controlled {
		out, err := s.controlQueue(ctx, req, project, plan)
		return out, true, err
	}
	if plan == "" {
		return nil, false, nil
	}
	return s.familyPlanSteps(ctx, project, plan)
}

// proposedKey is tasks_ready's group of the tasks held for the owner's
// approval (store.ProposedTasks).
const proposedKey = "proposed"

// controlQueue answers tasks_ready project= [plan=] for a controlled
// project: the queue's groups as rows, every group present and the
// proposals in their own; agent=true answers ready alone with the other
// groups' sizes, who=<who> the gates and gated tasks waiting on that person
// (the view reads a gate's who, F6).
func (s *Server) controlQueue(ctx context.Context, req mcp.CallToolRequest, project, plan string) (map[string]any, error) {
	filter, err := readyFilterArgs(req)
	if err != nil {
		return nil, err
	}
	slug, planned, err := s.controlPlan(ctx, project, plan)
	if err != nil {
		return nil, err
	}
	var q readyQueue
	if !planned || slug != "" {
		if q, err = s.loadReadyQueue(ctx, project, slug); err != nil {
			return nil, err
		}
	}
	rows := func(tasks []core.Task) ([]map[string]any, error) { return s.controlRows(ctx, project, tasks) }
	held := func(list []store.BlockedTask) ([]map[string]any, error) {
		tasks := make([]core.Task, len(list))
		for i, b := range list {
			tasks[i] = b.Task
		}
		return rows(tasks)
	}
	out := map[string]any{"project": project}
	if plan != "" {
		out["plan"] = plan
	}
	if filter.who != "" && access.ExecutorOf(ctx) != "" {
		return nil, fmt.Errorf("%s=%s: a warrant executor reads whether a task's gate is open, never who it waits on, so "+
			"it does not filter by them", readyWhoParam, filter.who)
	}
	if filter.who != "" {
		// A gate's who is the view's to read, in this project and in any it
		// may read outright; a blocker's gate elsewhere is never matched on.
		reader := s.taskReader(ctx)
		readable := func(p string) (bool, error) {
			if p == project {
				return true, nil
			}
			return reader(p)
		}
		gates, err := filterWho(readable, q.gates, filter.who)
		if err != nil {
			return nil, err
		}
		gated, err := filterWho(readable, q.gated, filter.who)
		if err != nil {
			return nil, err
		}
		if out[gatesKey], err = held(gates); err != nil {
			return nil, err
		}
		if out[gatedKey], err = held(gated); err != nil {
			return nil, err
		}
		out[readyWhoParam] = filter.who
		return out, nil
	}
	if out["ready"], err = rows(q.ready); err != nil {
		return nil, err
	}
	if filter.agent {
		out[omittedKey] = map[string]any{"blocked": len(q.blocked), gatedKey: len(q.gated), gatesKey: len(q.gates),
			proposedKey: len(q.proposed)}
		return out, nil
	}
	if out["blocked"], err = held(q.blocked); err != nil {
		return nil, err
	}
	if out[gatedKey], err = held(q.gated); err != nil {
		return nil, err
	}
	if out[gatesKey], err = held(q.gates); err != nil {
		return nil, err
	}
	if out[proposedKey], err = rows(q.proposed); err != nil {
		return nil, err
	}
	return out, nil
}

// proposeTask answers tasks_add project= for a controlled project: a
// proposed task, filed where store.CanPropose allows it, answered with its
// row.
func (s *Server) proposeTask(ctx context.Context, req mcp.CallToolRequest, project string) (*mcp.CallToolResult, error) {
	if err := s.proposeAllowed(ctx, project); err != nil {
		return errResult("tasks_add", err)
	}
	if err := s.reachableDeps(ctx, argStrings(req, "depends_on")); err != nil {
		return errResult("tasks_add", err)
	}
	id, err := core.NewID()
	if err != nil {
		return errResult("tasks_add", err)
	}
	now := time.Now().UTC()
	kind, gate := tasksAddGateArgs(req)
	task := core.Task{
		ID: id, ProjectSlug: project, Title: argString(req, "title"), Body: argRaw(req, "body"),
		Status: core.TaskOpen, CreatedBy: s.boundSessionName(ctx),
		PlanSlug: argString(req, "plan"), DependsOn: argStrings(req, "depends_on"),
		Kind: kind, Gate: gate, Approval: core.TaskApproval{State: core.TaskApprovalProposed},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.CreateTask(ctx, s.cfg.DB, task); err != nil {
		return errResult("tasks_add", err)
	}
	if err := s.stampWorkItem(ctx, core.ItemKindTask, id, project); err != nil {
		return errResult("tasks_add", stampFailed("task "+id+" was proposed", err))
	}
	created, err := store.TaskByID(ctx, s.cfg.DB, id)
	if err != nil {
		return errResult("tasks_add", err)
	}
	s.record(ctx, core.EventTaskTransition, s.boundSession(ctx), project, id,
		map[string]any{"to": string(core.TaskOpen), "created": true, "approval": string(core.TaskApprovalProposed)})
	row, err := s.controlRow(ctx, created)
	if err != nil {
		return errResult("tasks_add", err)
	}
	return jsonResult(row)
}

// proposeAllowed is store.CanPropose for this call, refused in words that
// name the rule and where the caller may still write, never anything the
// project holds.
func (s *Server) proposeAllowed(ctx context.Context, project string) error {
	ok, why, err := store.CanPropose(ctx, s.cfg.DB, s.callerScope(ctx), project)
	if err != nil || ok {
		return err
	}
	account := access.AccountOf(ctx)
	family, _ := access.ShapedFamily(ctx)
	switch why {
	case store.ProposeNoFlow:
		return fmt.Errorf("account %s: project %s stands outside family %s, so a proposal into it needs a standing flow "+
			"of kind task from the family to it, which the owner approves; none is open", account, project, family)
	case store.ProposeNotCleared:
		g, _ := access.GrantsFrom(ctx)
		return restrictedClearanceRefusal(ctx, account, project, g)
	}
	return fmt.Errorf("account %s: project %s takes no proposal from this connection: its control view proposes into "+
		"the compartments of family %s and into the projects a standing flow of kind task reaches", account, project, family)
}

// adjustProposal answers tasks_update for a task in a controlled project:
// the caller's own proposal, before the owner approves it, takes an edit of
// its words, gate or dependencies, or a drop; it stays proposed. Anything
// else is refused, and so is a call the clearance would refuse a proposal.
func (s *Server) adjustProposal(ctx context.Context, req mcp.CallToolRequest, t core.Task, patch store.TaskPatch) (*mcp.CallToolResult, error) {
	account := access.AccountOf(ctx)
	if account == "" || t.Account != account || !t.Approval.Proposed() || t.Approval.At != nil {
		return errResult("tasks_update", fmt.Errorf("task %s is in project %s, which this connection reads through its "+
			"control view: it edits or drops only its own proposals there, until the owner approves them", t.ID, t.ProjectSlug))
	}
	switch {
	case patch.ProjectSlug != nil, len(patch.AddCommits) > 0, argPresent(req, receiptRefParam):
		return errResult("tasks_update", fmt.Errorf("a proposal takes an edit of its title, body, gate or dependencies, "+
			"or status=%s; it is not moved, and it records no commits", core.TaskDropped))
	case patch.Status != nil && *patch.Status != core.TaskDropped && *patch.Status != t.Status:
		return errResult("tasks_update", fmt.Errorf("a proposal is dropped (status=%s) or waits for the owner's approval: "+
			"it moves to no other status from this connection", core.TaskDropped))
	}
	if err := s.proposeAllowed(ctx, t.ProjectSlug); err != nil {
		return errResult("tasks_update", err)
	}
	actor, _, err := s.resolveActor(ctx, req)
	if err != nil && !errors.Is(err, errAmbiguousActor) {
		return errResult("tasks_update", err)
	}
	if patch.ClearGate != nil {
		patch.ClearGate.By = s.clearedBy(ctx, actor)
	}
	res, err := store.UpdateTaskDetailed(ctx, s.cfg.DB, t.ID, patch, actor, time.Now().UTC())
	if err != nil {
		return errResult("tasks_update", err)
	}
	if err := s.stampTaskUpdate(ctx, t, res.Task, patch); err != nil {
		return errResult("tasks_update", stampFailed("task "+t.ID+" was updated", err))
	}
	if !res.Unchanged {
		transition := map[string]any{"to": string(res.Task.Status), "from": string(res.From)}
		if g := gateTransition(patch, res.Task); g != "" {
			transition[gateTransitionKey] = g
		}
		s.record(ctx, core.EventTaskTransition, actor, t.ProjectSlug, t.ID, transition)
	}
	row, err := s.controlRow(ctx, res.Task)
	if err != nil {
		return errResult("tasks_update", err)
	}
	return jsonResult(row)
}

// gateNoticeKey is the line a tasks_add or tasks_update answer carries when
// the call set a gate in a project some restricted account's control view
// reads (gateNotice).
const gateNoticeKey = "gate_notice"

// gateNotice adds gateNoticeKey to a write's answer out when the call set
// (or edited) the gate of a task in project and a control view may read that
// project: the gate's words are a deliberate window out of it (owner answer
// F6), so the agent that wrote them is told. It is absent everywhere else --
// family_fences off, no control list naming the project, no gate set.
func (s *Server) gateNotice(ctx context.Context, out map[string]any, project string) {
	if !access.ControlListed(ctx, project) || !features.Enabled(s.effectiveFeatures(ctx), features.FamilyFences) {
		return
	}
	state, err := store.IsolationOf(ctx, s.cfg.DB, project)
	if err != nil {
		s.logger.Warn("mcp: gate notice state", "project", project, "error", err)
	} else if !state.FencesOutbound() {
		return // an open project is no control view's: its tasks are read outright
	}
	out[gateNoticeKey] = "project " + project + " is in a restricted account's control view: it reads this gate's who, " +
		"what, decision and ready_when (never the task's title or body), so write in them only what may leave the project"
}
