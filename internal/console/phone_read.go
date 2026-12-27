package console

// What the owner API reads of the Work board and the Diary (plan:phone-app,
// step A8; the phones feature). Each read is a model the console already
// draws, asked through the context WithPhone returned, so it goes through the
// phone's handle (Service.db): a locked project the phone has not opened is
// absent from the read itself, and a count or an order here is the desk's
// for the same reach, from the same call.
//
// The reads fill the owner API's own answers (internal/ownerapi's wire
// types): the names a phone app is built against are stated there once, and
// a change to a console model shows as a compile error or a moved golden,
// never as a silently different answer. Nothing here writes.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerapi"
	"github.com/arctop/seamless/internal/ownerneeds"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/validate"
)

// The owner API reads the console through these methods.
var _ ownerapi.Backend = (*Service)(nil)

// PhoneSources is the owner's queues that exist now, as the console's count
// reads them: what the daemon's wake signals look at (notify.Config.Sources).
func (s *Service) PhoneSources(ctx context.Context) ownerneeds.Sources {
	return s.ownerQueues(s.effectiveFeatures(ctx))
}

// phoneQuery marks a parameter a read refuses as the request's fault.
func phoneQuery(err error) error { return fmt.Errorf("%w: %s", ownerapi.ErrQuery, err.Error()) }

func phoneWord(w taskWord) ownerapi.Word { return ownerapi.Word{Key: w.Key, Text: w.Text} }

func phoneWordOf(w taskWord) *ownerapi.Word {
	if w.Key == "" {
		return nil
	}
	out := phoneWord(w)
	return &out
}

func phoneSession(ts *taskSession) *ownerapi.Session {
	if ts == nil || (ts.ID == "" && ts.Name == "") {
		return nil
	}
	return &ownerapi.Session{ID: ts.ID, Name: ts.Name}
}

func phoneGate(g *taskGateView) *ownerapi.Gate {
	if g == nil {
		return nil
	}
	return &ownerapi.Gate{Who: g.Who, What: g.What, Decision: g.Decision, ReadyWhen: g.ReadyWhen, Open: g.Open,
		ClearedAt: ownerapi.StampOf(g.ClearedAt), Note: g.Note}
}

// phoneKind is a task's kind on the wire: a step, or a gate.
func phoneKind(gate bool) string {
	if gate {
		return string(core.TaskKindGate)
	}
	return "step"
}

// phoneProject is a project as a reference names it: its slug, and
// validate.GlobalProject for the global scope, whose slug is empty.
func phoneProject(slug string) string { return cmp.Or(slug, validate.GlobalProject) }

// phoneElsewhere is the project of a task that stands beside one of project
// own: "" when it is that project, else its name (phoneProject).
func phoneElsewhere(own, slug string) string {
	if own == slug {
		return ""
	}
	return phoneProject(slug)
}

// phoneItemIDs is the id of the item each task and each captured plan has in
// the phone's needs list, by the task's or the note's own id: from the reader
// that builds that list (PhoneItems), over the queues such an item can be of
// and no other. It reads through the phone's handle, so what is in a locked
// project the phone has not opened is in it no more than in the list. The
// reader gives a task one item at most (its gate, its approval or its loose
// claim). A queue that cannot be read costs its items their ids, and no more.
func (s *Service) phoneItemIDs(ctx context.Context) map[string]string {
	src := needs.Sources{}
	src.Proposed = s.ownerQueues(s.effectiveFeatures(ctx)).Proposed
	out := map[string]string{}
	for _, it := range s.needsReader(ctx, time.Now().UTC()).List(ctx, src).Items {
		out[it.Thing] = it.ID
	}
	return out
}

// PhonePlans is the Work board's plans for the phone: the board the console
// draws (plansBoard), its cards in its order. project is "" for every
// project, validate.GlobalProject for the global scope, else a slug; lens is
// "plans" or "shipped", and window the shipped lens's window.
func (s *Service) PhonePlans(ctx context.Context, project, lens, window string) (ownerapi.Plans, error) {
	now := time.Now().UTC()
	v := url.Values{}
	if project != "" {
		v.Set("project", project)
	}
	shipped := lens == workLensShipped
	if shipped {
		v.Set(workLensParam, workLensShipped)
		v.Set("w", window)
	}
	q, err := parsePlanQuery(v, now)
	if err != nil {
		return ownerapi.Plans{}, phoneQuery(err)
	}
	data, err := s.plansBoard(ctx, q, now, false)
	if err != nil {
		return ownerapi.Plans{}, fmt.Errorf("console.PhonePlans: %w", err)
	}
	// A row's last activity is the composition's (planRow.Updated), which the
	// card does not carry.
	updated := make(map[string]time.Time, len(data.Rows))
	for _, r := range data.Rows {
		updated[planKey(r.Project, r.Slug)] = r.Updated
	}
	out := ownerapi.Plans{Plans: []ownerapi.PlanRow{}, Counts: map[string]int{
		planStateNeeds: data.NeedsYou, planStateInProgress: data.InProgress, planStateStalled: data.Stalled,
		planStateReady: data.Ready, planStateShipped: data.Done, "shipped_all": data.ShippedAll,
	}}
	items := s.phoneItemIDs(ctx)
	add := func(cards []planTimelineVM) {
		for _, tl := range cards {
			out.Plans = append(out.Plans, phonePlanRow(tl, updated[planKey(tl.Project, tl.Slug)], items))
		}
	}
	if shipped {
		add(data.Shipped)
	} else {
		for _, g := range data.Groups {
			add(g.Cards)
		}
	}
	for _, p := range data.Projects {
		out.Projects = append(out.Projects, ownerapi.ProjectCount{Project: p.Project, Count: p.Plans})
	}
	return out, nil
}

// phonePlanRow is a plan's card as a row of the phone's board. items is
// phoneItemIDs: a plan's own item is about its note.
func phonePlanRow(tl planTimelineVM, updated time.Time, items map[string]string) ownerapi.PlanRow {
	if updated.IsZero() {
		updated = tl.LastActivity
	}
	row := ownerapi.PlanRow{
		Project: tl.Project, Plan: tl.Slug, Title: tl.Title, Source: planSourceComposed, Status: tl.Status, State: tl.State,
		StalledDays: tl.StalledDays, Answer: ownerapi.Answer{Lead: tl.Answer.Lead, Rest: tl.Answer.Rest},
		Steps: ownerapi.Steps{Total: tl.Total, Done: tl.Done, Dropped: tl.Dropped, InProgress: tl.InFlight,
			Open: tl.Total - tl.Done - tl.InFlight, GatesOpen: tl.GatesOpen},
		CanApprove: tl.CanApprove, Note: tl.NoteID, Updated: ownerapi.Stamp(updated), Item: items[tl.NoteID],
	}
	if tl.Capture {
		row.Source = planSourceCapture
	}
	return row
}

// PhonePlan is one plan for the phone: what its page on the console shows
// (planDetailIn), with its steps in the card's columns and the graph pass's
// facts. ownerapi.ErrNotFound when the project holds no such plan on the
// phone's handle.
func (s *Service) PhonePlan(ctx context.Context, project, plan string) (ownerapi.Plan, error) {
	slug, err := validate.Project(project)
	if err != nil {
		return ownerapi.Plan{}, phoneQuery(err)
	}
	now := time.Now().UTC()
	d, found, err := s.planDetailIn(ctx, slug, plan, "", now)
	if err != nil {
		return ownerapi.Plan{}, fmt.Errorf("console.PhonePlan: %w", err)
	}
	if !found {
		return ownerapi.Plan{}, ownerapi.ErrNotFound
	}
	items := s.phoneItemIDs(ctx)
	out := ownerapi.Plan{Plan: phonePlanRow(d.Card, d.Row.Updated, items), Pace: d.Pace, Lead: d.Lead}
	if d.BodyLoaded {
		out.Body = d.BodyText
	}
	for _, col := range d.Card.Cols {
		c := ownerapi.Column{Key: col.Key, Steps: []ownerapi.Step{}}
		for _, st := range col.Steps() {
			c.Steps = append(c.Steps, phoneStep(st, items))
		}
		out.Columns = append(out.Columns, c)
	}
	if d.Graph != nil {
		out.Graph = phoneGraph(d.Graph)
	}
	for _, n := range d.Attached {
		out.Attached = append(out.Attached, ownerapi.NoteRef{ID: n.ID, Title: n.Title, Agent: n.IsAgent, Updated: ownerapi.Stamp(n.Updated)})
	}
	return out, nil
}

// phoneStep is a step row of a plan's card, items phoneItemIDs.
func phoneStep(st planStepVM, items map[string]string) ownerapi.Step {
	out := ownerapi.Step{
		ID: st.ID, Title: st.Title, Kind: phoneKind(st.IsGate), Status: st.Status, Word: phoneWord(st.Word),
		Claimable: st.Claimable, BlockedByMore: st.ChainMore, Unblocks: len(st.Unblocks),
		LockedBlockers: st.LockedBlockers, Created: ownerapi.Stamp(st.Created), Closed: ownerapi.Stamp(st.Closed),
		Item: items[st.ID],
	}
	if st.ClaimedBy != "" || st.ClaimedByID != "" {
		out.Holder = &ownerapi.Session{ID: st.ClaimedByID, Name: st.ClaimedBy}
		// The row names a holder only while the step is in progress, and
		// marks the claim that ran out (planStep). It is said either way:
		// a phone told nothing would take the claim for a dead one.
		live := !st.LeaseLapsed
		out.ClaimLive = &live
	}
	if exp, err := time.Parse(time.RFC3339, st.LeaseExp); err == nil {
		out.LeaseExpiresAt = ownerapi.Stamp(exp)
	}
	for _, w := range st.Waits {
		out.Waits = append(out.Waits, ownerapi.Wait{Who: w.Who, What: w.What, Decision: w.Decision})
	}
	for _, c := range st.Chain {
		out.BlockedBy = append(out.BlockedBy, ownerapi.TaskRef{ID: c.ID, Title: c.Title, Project: phoneProject(c.Project), Plan: c.Plan,
			Status: c.Status, Word: phoneWordOf(c.Word), Gate: c.Gate})
	}
	return out
}

// phoneGraph is a plan's dependency facts: the graph pass's result
// (plans.Graph), member by member.
func phoneGraph(g *planGraphJSON) *ownerapi.Graph {
	out := &ownerapi.Graph{
		Edges: []ownerapi.GraphEdge{}, Layers: g.Layers, Start: g.Start, NoDependencyBetween: g.NoDependencyBetween,
		StartPaths: []ownerapi.GraphPath{}, Steps: []ownerapi.GraphFact{}, Gates: []ownerapi.GraphGate{},
		LongestChain: g.LongestChain, Cycle: g.Cycle, Outside: []ownerapi.TaskRef{},
	}
	if out.Layers == nil {
		out.Layers = [][]string{}
	}
	for _, list := range []*[]string{&out.Start, &out.NoDependencyBetween, &out.LongestChain, &out.Cycle} {
		if *list == nil {
			*list = []string{}
		}
	}
	edge := func(e plans.GraphEdge) ownerapi.GraphEdge {
		return ownerapi.GraphEdge{Task: e.Task, DependsOn: e.DependsOn}
	}
	for _, e := range g.Edges {
		out.Edges = append(out.Edges, edge(e))
	}
	for _, p := range g.StartPaths {
		out.StartPaths = append(out.StartPaths, ownerapi.GraphPath{First: p.First, Then: p.Then})
	}
	for _, f := range g.Steps {
		out.Steps = append(out.Steps, ownerapi.GraphFact{ID: f.ID, Outside: f.Outside, Layer: f.Layer, Column: f.Column, Ready: f.Ready,
			Unblocks: f.Unblocks, HeldBy: f.HeldBy})
	}
	for _, gate := range g.Gates {
		holds := gate.Holds
		if holds == nil {
			holds = []string{}
		}
		out.Gates = append(out.Gates, ownerapi.GraphGate{ID: gate.ID, Own: gate.Own, Holds: holds})
	}
	for _, t := range g.Outside {
		out.Outside = append(out.Outside, ownerapi.TaskRef{ID: t.ID, Title: t.Title, Project: phoneProject(t.Project), Plan: t.Plan, Status: t.Status,
			Word: phoneWordOf(t.Word)})
	}
	return out
}

// PhoneTasks is the Work board's tasks for the phone: the list the console
// draws (tasksPage), its groups in order, every ready task among them.
func (s *Service) PhoneTasks(ctx context.Context, project string) (ownerapi.Tasks, error) {
	v := url.Values{"ready": {"all"}}
	if project != "" {
		v.Set("project", project)
	}
	q, err := parseTaskQuery(v)
	if err != nil {
		return ownerapi.Tasks{}, phoneQuery(err)
	}
	data, err := s.tasksPage(ctx, q)
	if err != nil {
		return ownerapi.Tasks{}, fmt.Errorf("console.PhoneTasks: %w", err)
	}
	c := data.Counts
	out := ownerapi.Tasks{Tasks: []ownerapi.TaskRow{}, Counts: map[string]int{
		"open": c.Open, "in_progress": c.InProgress, "lapsed": c.Lapsed, "unclaimed": c.Unclaimed, "ready": c.Ready,
		"blocked": c.Blocked, "waiting": c.Waiting, "proposed": c.Proposed, "closed_recent": data.ClosedRecent,
	}}
	if data.List != nil {
		items := s.phoneItemIDs(ctx)
		seen := map[string]bool{}
		for _, g := range data.List.Groups {
			for _, r := range g.Rows {
				if seen[r.ID] {
					continue // a task stands once in the phone's list
				}
				seen[r.ID] = true
				out.Tasks = append(out.Tasks, phoneTaskRow(g.Key, r.taskRow, items))
			}
		}
	}
	for _, p := range data.Projects {
		out.Projects = append(out.Projects, ownerapi.ProjectCount{Project: p.Project, Count: p.Open})
	}
	return out, nil
}

// phoneTaskRow is a row of the tasks list, in the list's group, items
// phoneItemIDs.
func phoneTaskRow(group string, r taskRow, items map[string]string) ownerapi.TaskRow {
	out := ownerapi.TaskRow{
		ID: r.ID, Title: r.Title, Project: r.Project, Plan: r.Plan, Group: group, Kind: phoneKind(r.Kind == string(core.TaskKindGate)),
		Status: r.Status, Word: phoneWord(r.Word()), Gate: phoneGate(r.Gate), Holder: phoneSession(r.Holder),
		ClaimLive: r.ClaimLive, LeaseExpiresAt: ownerapi.StampOf(r.LeaseExpiry), LockedBlockers: r.LockedBlockers,
		Created: ownerapi.Stamp(r.Created), Updated: ownerapi.Stamp(r.Updated), Closed: ownerapi.StampOf(r.Closed), Item: items[r.ID],
	}
	if out.Holder == nil && r.ClaimedBy != "" {
		out.Holder = &ownerapi.Session{ID: r.ClaimedBy}
	}
	for _, b := range r.Blockers {
		out.BlockedBy = append(out.BlockedBy, ownerapi.TaskRef{ID: b.ID, Title: b.Title, Project: phoneElsewhere(r.Project, b.project), Status: b.Status,
			Gate: b.Kind == string(core.TaskKindGate)})
	}
	return out
}

// PhoneTask is one task for the phone: what its page on the console shows
// (taskDetailByID). ownerapi.ErrNotFound when the phone's handle holds none
// by that id.
func (s *Service) PhoneTask(ctx context.Context, id string) (ownerapi.Task, error) {
	d, found, err := s.taskDetailByID(ctx, id)
	if err != nil {
		return ownerapi.Task{}, fmt.Errorf("console.PhoneTask: %w", err)
	}
	if !found {
		return ownerapi.Task{}, ownerapi.ErrNotFound
	}
	out := ownerapi.Task{
		ID: d.ID, Title: d.Title, Project: d.Project, Plan: d.PlanSlug, Kind: phoneKind(d.Kind == string(core.TaskKindGate)),
		Status: d.Status, Word: phoneWord(d.Word), Body: d.BodyText, Gate: phoneGate(d.Gate), Creator: phoneSession(d.Creator),
		Holder: phoneSession(d.Holder), ClaimLive: d.ClaimLive, LeaseExpiresAt: ownerapi.StampOf(d.LeaseExpiry),
		LockedBlockers: d.LockedBlockers, Account: d.Account, Filed: d.Filed, HistoryMore: d.HistoryMore,
		Created: ownerapi.Stamp(d.Created), Updated: ownerapi.Stamp(d.Updated), Closed: ownerapi.StampOf(d.Closed),
		Item: s.phoneItemIDs(ctx)[d.ID],
	}
	if out.Holder == nil && d.ClaimedBy != "" {
		out.Holder = &ownerapi.Session{ID: d.ClaimedBy}
	}
	ref := func(r taskRef) ownerapi.TaskRef {
		return ownerapi.TaskRef{ID: r.ID, Title: r.Title, Project: phoneElsewhere(d.Project, r.project), Status: r.Status, Word: phoneWordOf(r.Word),
			Gate: r.Kind == string(core.TaskKindGate)}
	}
	for _, r := range d.Deps {
		out.DependsOn = append(out.DependsOn, ref(r))
	}
	for _, r := range d.Blocks {
		out.Blocks = append(out.Blocks, ref(r))
	}
	for _, e := range d.History {
		out.History = append(out.History, ownerapi.HistoryEntry{Verb: e.Verb, At: ownerapi.Stamp(e.At), Who: phoneSession(e.Who),
			Owner: e.Owner, Times: e.Times})
	}
	return out, nil
}

// PhoneDiary is one local day of the Diary for the phone: the day model the
// Diary screen draws (diary.Day), through the phone's handle. day is
// YYYY-MM-DD, "" for today. ownerapi.ErrOff while the Diary is off, and
// ownerapi.ErrNotFound for a day that has not begun.
func (s *Service) PhoneDiary(ctx context.Context, day string) (diary.Entry, error) {
	feats := s.effectiveFeatures(ctx)
	if !features.Enabled(feats, features.Diary) {
		return diary.Entry{}, ownerapi.ErrOff
	}
	at := dyMidnight(time.Now())
	if day != "" {
		d, err := diary.ParseDay(day)
		if err != nil {
			return diary.Entry{}, phoneQuery(errors.New(`"day" must be a day as YYYY-MM-DD`))
		}
		at = d
	}
	entry, err := diary.Day(ctx, s.db(ctx), at)
	switch {
	case errors.Is(err, diary.ErrFutureDay):
		return diary.Entry{}, ownerapi.ErrNotFound
	case err != nil:
		return diary.Entry{}, fmt.Errorf("console.PhoneDiary: %w", err)
	}
	if !features.Enabled(feats, features.Research) {
		withoutTrials(&entry)
	}
	return entry, nil
}

// PhoneDiaryFirst is the first day the Diary has anything of, through the
// phone's handle, so a locked project the phone has not opened never moves
// it: "" when nothing is recorded there. The console's own way back ends at
// the same day.
func (s *Service) PhoneDiaryFirst(ctx context.Context) (string, error) {
	day, err := diary.FirstDay(ctx, s.db(ctx))
	if err != nil {
		return "", fmt.Errorf("console.PhoneDiaryFirst: %w", err)
	}
	return day, nil
}
