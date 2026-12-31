package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// trialContextLimit is how many recent trials lab_open returns as context.
const trialContextLimit = 10

func labOpenTool() mcp.Tool {
	return mcp.NewTool("lab_open", hintSet(),
		mcp.WithDescription("Open a research lab: its goal, how many trials it holds and how they came out, the most recent of them -- including trials other agents recorded, so parallel agents can share one investigation -- and prior, what is already recorded about the goal elsewhere (decisions, other labs' trials, notes, tasks, findings). Use a lab for systematic investigations whose expected-vs-actual results must outlive the session. Binds the lab to this connection, so later trial_record calls inherit it while it is the only lab opened there. A lab is just a label -- a new one needs no setup; it exists once its first trial is recorded, and similar_labs names any it may be a misspelling of."),
		mcp.WithString("lab", mcp.Required(), mcp.Description("lab name (a stable label for a line of investigation)")),
		mcp.WithString("goal", mcp.Description("what this lab is investigating: searched for prior work, kept with the next trial recorded in the lab, and returned to whoever opens it later. Omit it to resume a lab under the goal it has")),
	)
}

func (s *Server) handleLabOpen(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	lab, goal := argString(req, "lab"), strings.TrimSpace(argString(req, "goal"))
	if lab == "" {
		return errResult("lab_open", errors.New("lab is required"))
	}
	// The lock first: a call it refuses leaves no lab behind on the connection.
	if err := s.trialsLocked(ctx); err != nil {
		return errResult("lab_open", err)
	}
	s.openLab(ctx, lab)
	// A lab's history crosses projects by design, so it carries the same leak
	// trial_query does and takes the same fence.
	filter := store.TrialFilter{Lab: lab, Limit: trialContextLimit}
	var err error
	if filter.Projects, err = s.trialReach(ctx, filter); err != nil {
		return errResult("lab_open", err)
	}
	trials, total, err := store.QueryTrialsCounted(ctx, s.cfg.DB, filter)
	if err != nil {
		return errResult("lab_open", err)
	}
	goals, err := store.LabGoals(ctx, s.cfg.DB, filter.Projects)
	if err != nil {
		return errResult("lab_open", err)
	}
	out := map[string]any{"lab": lab, "trial_count": total, "recent_trials": s.trialsJSON(ctx, trials, false)}

	recorded := goals[lab]
	if pending := s.knownLabs(ctx)[lab].goal; recorded == "" {
		recorded = pending // given here before, with no trial since
	}
	switch {
	case goal == "":
		goal = recorded
	case goal != recorded:
		s.keepLabGoal(ctx, lab, goal)
		if recorded != "" {
			out["previous_goal"] = recorded
		}
	}
	if goal != "" {
		out["goal"] = goal
	}

	if total == 0 {
		out["new"] = true
		labs, err := s.labsInReach(ctx)
		if err != nil {
			return errResult("lab_open", err)
		}
		if similar := similarLabs(labs, lab); len(similar) > 0 {
			out["similar_labs"] = labsJSON(similar, similarLabsMax)
			out["note"] = "no trial is recorded in " + lab + " yet: if one of similar_labs is the investigation you mean, open that one instead"
		}
	} else {
		outcomes, err := store.CountTrialOutcomes(ctx, s.cfg.DB, filter)
		if err != nil {
			return errResult("lab_open", err)
		}
		out["outcomes"] = outcomes
		if more := total - len(trials); more > 0 {
			out["note"] = fmt.Sprintf("%d older trials are not shown: trial_query lab=%s brief=true limit=%d lists them all in short",
				more, lab, min(total, store.MaxTrialQueryLimit))
		}
	}

	shown := make(map[string]bool, len(trials))
	for _, tr := range trials {
		shown[tr.ID] = true
	}
	out["prior"] = s.priorWork(ctx, strings.TrimSpace(goal+" "+lab), lab, shown)
	if s.statelessConnection(ctx) {
		out["stateless"] = "This connection keeps no MCP session, so neither the lab nor its goal is bound to it: pass lab=" + lab +
			" to every trial_record, and goal= to the first."
	}
	return jsonResult(out)
}

func trialRecordTool() mcp.Tool {
	return mcp.NewTool("trial_record", hintAdd(),
		mcp.WithDescription("Record one experiment in a research lab: what changed, expected vs actual, outcome, and optional structured metrics for later querying. A trial cannot be changed or removed once recorded. Before the experiment, check what is already known: trial_query about=<what you will change and expect>. Inherits the lab from lab_open unless you pass one."),
		mcp.WithString("title", mcp.Required(), mcp.Description("short trial title")),
		mcp.WithString("lab", mcp.Description("lab name; defaults to the lab opened on this connection, and is required once several were (an agent shares its connection with its subagents)")),
		mcp.WithString("project", mcp.Description(writeProjectArgDesc)),
		mcp.WithString("changes", mcp.Description("what was changed for this trial")),
		mcp.WithString("expected", mcp.Description("expected result")),
		mcp.WithString("actual", mcp.Description("observed result")),
		mcp.WithString("outcome", mcp.Description("suggested values pass|fail|partial|inconclusive; free text accepted")),
		mcp.WithObject("metrics", mcp.Description(`optional object of structured metrics, e.g. {"hz":497,"err_pct":0.2} (a JSON-object string is also accepted)`)),
		mcp.WithString("goal", mcp.Description("optional: what the lab is investigating, when it changed or lab_open was not told; a goal given to lab_open is recorded for you")),
	)
}

func (s *Server) handleTrialRecord(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	title := argString(req, "title")
	if title == "" {
		return errResult("trial_record", errors.New("title is required"))
	}
	lab := argString(req, "lab")
	if lab == "" {
		if argString(req, "project") == "" {
			if err := s.trialsLocked(ctx); err != nil { // the lock's answer comes before the lab's
				return errResult("trial_record", err)
			}
		}
		var err error
		if lab, err = s.inheritedLab(ctx); err != nil {
			return errResult("trial_record", err)
		}
	}
	if lab == "" && s.statelessConnection(ctx) {
		return errResult("trial_record", errors.New("no lab: pass lab -- this connection keeps no MCP session, so lab_open cannot bind one"))
	}
	if lab == "" {
		return errResult("trial_record", errors.New("no lab: call lab_open first or pass lab"))
	}
	id, err := core.NewID()
	if err != nil {
		return errResult("trial_record", err)
	}
	project, err := s.resolveWriteScope(ctx, argString(req, "project"), core.ItemKindTrial)
	if err != nil {
		return errResult("trial_record", err)
	}
	state := s.knownLabs(ctx)[lab]
	goal := strings.TrimSpace(argString(req, "goal"))
	if goal == "" {
		goal = state.goal
	}
	tr := core.Trial{
		ID: id, Lab: lab, Title: title,
		Changes:  argRaw(req, "changes"),
		Expected: argRaw(req, "expected"),
		Actual:   argRaw(req, "actual"),
		Outcome:  core.ParseTrialOutcome(argString(req, "outcome")),
		Metrics:  argObject(req, "metrics"), SessionID: s.boundSession(ctx), ProjectSlug: project,
		Goal: goal,
		// The recording principal, which store.CreateTrial would stamp anyway;
		// set here so the result can say so.
		Account:   access.AccountOf(ctx),
		CreatedAt: time.Now().UTC(),
	}
	if err := store.CreateTrial(ctx, s.cfg.DB, tr); err != nil {
		return errResult("trial_record", err)
	}
	s.labTrialRecorded(ctx, lab, state.goal)
	// A trial is the agent's own text: it carries the conversation's
	// provenance stamps for its project, in the index alone (stamp.go).
	if err := s.stampWorkItem(ctx, core.ItemKindTrial, id, project); err != nil {
		return errResult("trial_record", stampFailed("trial "+id+" was recorded", err))
	}
	s.record(ctx, core.EventTrialRecorded, tr.SessionID, project, id,
		map[string]any{"lab": lab, "title": title, "outcome": string(tr.Outcome)})
	out := s.trialsJSON(ctx, []core.Trial{tr}, false)[0]
	if !state.checked && !s.statelessConnection(ctx) {
		out["note"] = "this trial is recorded, but no prior-work check came before it on this connection: before the next experiment call trial_query lab=" +
			lab + " about=<what you will change and expect>, and read what was tried and decided already"
	}
	return jsonResult(out)
}

func trialQueryTool() mcp.Tool {
	return mcp.NewTool("trial_query", hintRead(),
		mcp.WithDescription("Query recorded trials, newest first, filtered by lab, outcome, and/or an exact-match metrics filter over the metrics recorded by trial_record; total counts every match. With about, it is also the check to make before an experiment: prior returns what is already recorded about it -- decisions, this lab's and other labs' trials, memories, notes, tasks and session findings -- whatever the other filters are."),
		mcp.WithString("lab", mcp.Description("lab name; defaults to the lab opened on this connection, and is required once several were. With no lab open, every lab's trials are answered, and labs lists the labs")),
		mcp.WithString("about", mcp.Description("what you are about to try, in a sentence: what you will change and what you expect. Adds prior, the matching work across Seamless: its hits are the nearest recorded, not proof that they apply")),
		mcp.WithString("outcome", mcp.Description("filter by outcome (e.g. fail)")),
		mcp.WithObject("metrics_filter", mcp.Description(`optional object; trials whose metrics equal every given key match, e.g. {"hz":497} (a JSON-object string is also accepted)`)),
		mcp.WithBoolean("brief", mcp.Description("true: each trial's title, outcome, metrics and time alone, for reading a long history")),
		mcp.WithInteger("limit", mcp.Min(1), mcp.Max(store.MaxTrialQueryLimit),
			mcp.Description("max results (default 20, max 200)")),
	)
}

func (s *Server) handleTrialQuery(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if err := s.trialsLocked(ctx); err != nil {
		return errResult("trial_query", err)
	}
	lab := argString(req, "lab")
	if lab == "" {
		var err error
		if lab, err = s.inheritedLab(ctx); err != nil {
			return errResult("trial_query", err)
		}
	}
	// Trials were the one read that never saw a project at all: the query is by
	// lab, so an isolated project's trials answered any agent's question.
	trials, total, err := s.trialsForCaller(ctx, store.TrialFilter{
		Lab:           lab,
		Outcome:       string(core.ParseTrialOutcome(argString(req, "outcome"))),
		Limit:         argInt(req, "limit", store.DefaultTrialQueryLimit),
		MetricsEquals: argObject(req, "metrics_filter"),
	})
	if err != nil {
		return errResult("trial_query", err)
	}
	brief := argBool(req, "brief", false)
	out := map[string]any{"lab": lab, "trials": s.trialsJSON(ctx, trials, brief), "total": total}
	if more := total - len(trials); more > 0 {
		out["more"] = more
	}
	if lab == "" {
		labs, err := s.labsInReach(ctx)
		if err != nil {
			return errResult("trial_query", err)
		}
		out["labs"] = labsJSON(labs, knownLabsMax)
		out["note"] = "no lab was named and none is open on this connection, so these are the trials of every lab: pass lab=<name> for one"
	}
	if about := strings.TrimSpace(argString(req, "about")); about != "" {
		shown := map[string]bool{}
		if !brief {
			for _, tr := range trials {
				shown[tr.ID] = true
			}
		}
		out["prior"] = s.priorWork(ctx, about, lab, shown)
	}
	return jsonResult(out)
}

// trialsJSON renders trials for a tool response, omitting empty fields; brief
// leaves out the prose, for reading many. Each says when it was recorded, in
// which project and by which session.
func (s *Server) trialsJSON(ctx context.Context, trials []core.Trial, brief bool) []map[string]any {
	ids := make([]string, 0, len(trials))
	for _, tr := range trials {
		if tr.SessionID != "" {
			ids = append(ids, tr.SessionID)
		}
	}
	refs, err := store.SessionRefs(ctx, s.cfg.DB, ids)
	if err != nil {
		s.logger.Warn("mcp: session names unavailable; trials name no session", "error", err)
		refs = nil
	}
	out := make([]map[string]any, 0, len(trials))
	for _, tr := range trials {
		out = append(out, trialJSON(tr, refs[tr.SessionID], brief))
	}
	return out
}

func trialJSON(tr core.Trial, session store.SessionRef, brief bool) map[string]any {
	j := map[string]any{"id": tr.ID, "lab": tr.Lab, "title": tr.Title, "created_at": core.FormatTime(tr.CreatedAt)}
	set := func(key, value string) {
		if value != "" {
			j[key] = value
		}
	}
	set("project", tr.ProjectSlug)
	set("outcome", string(tr.Outcome))
	if len(tr.Metrics) > 0 {
		j["metrics"] = tr.Metrics
	}
	// Provenance (peer_auth.restricted): the restricted account that recorded
	// it. The owner's trials carry no such key.
	set("account", tr.Account)
	// A session is named only inside its own project, where whoever reads the
	// trial reaches it (retrieve.MemoryProvenance's rule).
	if session.Project == tr.ProjectSlug {
		set("session", session.Name)
	}
	if brief {
		return j
	}
	set("goal", tr.Goal)
	set("changes", tr.Changes)
	set("expected", tr.Expected)
	set("actual", tr.Actual)
	return j
}
