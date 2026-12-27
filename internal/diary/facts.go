package diary

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// place is where a session or a task belongs on a day: its project, or for a
// session in no project its working directory's last path element.
type place struct {
	project string // the slug, "" for none
	label   string // the slug, the directory, or "global"
	key     string // project:<slug>, cwd:<directory>, or "project:" for global
}

// globalLabel names the global scope, as every console screen does.
const globalLabel = "global"

// placeOf is the place of a project and working directory.
func placeOf(project, cwd string) place {
	if project != "" {
		return place{project: project, label: project, key: "project:" + project}
	}
	if base := lastElement(cwd); base != "" {
		return place{label: base, key: "cwd:" + base}
	}
	return place{label: globalLabel, key: "project:"}
}

// lastElement is a path's last element, POSIX or Windows, "" for none.
func lastElement(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return p
}

// sessionUse is one session's part of one day.
type sessionUse struct {
	id      string
	minutes int
	tokens  core.TokenUsage
	run     core.RunTotal    // its run time on the day (core.RunBucket)
	rows    []store.UsageRow // the day's ledger rows of it
	runRows []store.RunRow   // the day's run rows of it
	// busy is its busy time on the day, in seconds: its run time, or where it
	// recorded none, its agent time (busyFromAgent).
	busy          int
	busyFromAgent bool
	// unreported: no token record at all. approximate: from before the
	// ledger, its stored total counted on endedOn alone (counted: today).
	unreported, approximate, counted bool
	endedOn                          string
	// started and ended: it began, or ended, on the day. outcome: it did
	// something the record keeps (a credited event, a commit recorded, or an
	// end with findings it wrote). minor: the fold's test (minor).
	started, ended, outcome, minor bool
}

// keptKey is one distinct item written on a day.
type keptKey struct {
	kind core.EventKind
	id   string
}

// tally is one day counted: the session-days and the rest of Facts' inputs,
// from the span's rules alone. Day and Month both count with it.
type tally struct {
	sessions []string // session-days, by id ascending
	use      map[string]*sessionUse
	short    int // the minor session-days
	minutes  int
	tokens   core.TokenUsage
	run      core.RunTotal // the session-days' run time, each session's apart
	// busy is the session-days' busy time in seconds, each session's apart;
	// busyFromAgent counts those whose busy time is their agent time.
	busy          int
	busyFromAgent int
	closed        []string // tasks closed as done, by id ascending
	created       []string
	kept          []keptKey
	drafted       []store.PlanRef
	shipped       []store.PlanRef
	projects      map[string]bool // slugs of the session-days and the tasks that moved
	working       map[string]bool // slugs of the session-days that are not minor and the tasks that moved
	// byPlace is the day's usage by place key; places the places.
	byPlace map[string]*ProjectUsage
	approx  bool
}

// minutesOf is a ledger row's agent time: its minutes counted for each agent
// apart, so subagents at work in one minute make a minute each
// (core.UsageBucket.ActiveMinutes).
func minutesOf(r store.UsageRow) int { return r.ActiveMinutes() }

// sessionOwner is the session a commit record belongs to, "" for a task's.
func sessionOwner(c store.DiaryCommit) string {
	if c.Owner == store.CommitOwnerSession {
		return c.OwnerID
	}
	return ""
}

// count tallies day d of span s.
func (s *span) count(d dayRows) *tally {
	t := &tally{use: map[string]*sessionUse{}, projects: map[string]bool{}, working: map[string]bool{},
		byPlace: map[string]*ProjectUsage{}}
	use := func(id string) *sessionUse {
		u, ok := t.use[id]
		if !ok {
			u = &sessionUse{id: id}
			t.use[id] = u
		}
		return u
	}
	for _, r := range d.usage {
		u := use(r.SessionID)
		m := minutesOf(r)
		u.minutes += m
		u.tokens = addTokens(u.tokens, r.Tokens())
		u.rows = append(u.rows, r)
		t.minutes += m
	}
	// A run bucket is the ledger's too: a session that worked on the day is
	// a session-day of it, whether or not a message of it landed that day (a
	// background command that ran past midnight).
	for _, r := range d.run {
		u := use(r.SessionID)
		u.runRows = append(u.runRows, r)
		u.run.Seconds += r.Seconds
		u.run.Background += r.Background
		t.run.Seconds += r.Seconds
		t.run.Background += r.Background
	}
	for _, e := range d.events {
		if credits(e) {
			use(e.SessionID).outcome = true
		}
	}
	for _, id := range d.started {
		use(id).started = true
	}
	for _, id := range d.updated {
		use(id)
	}
	for _, c := range d.commits {
		for _, id := range []string{c.RecordedBy, sessionOwner(c)} {
			if u, ok := t.use[id]; ok {
				u.outcome = true
			}
		}
	}
	day := dayKey(d.lo, s.loc)
	in := func(at time.Time) bool { return !at.Before(d.lo) && at.Before(d.hi) }
	for id, u := range t.use {
		ss, known := s.sessions[id]
		if !known {
			continue
		}
		u.ended = ss.Status != core.SessionActive && in(ss.Updated)
		if u.ended && explicitFindings(ss.Findings) {
			u.outcome = true
		}
		if ss.Totals.Total == 0 {
			u.unreported = true
		} else if !ss.Ledger {
			u.approximate, u.endedOn = true, dayKey(ss.Updated, s.loc)
			if u.endedOn == day {
				u.counted = true
				u.tokens = addTokens(u.tokens, ss.Totals)
				t.approx = true
			}
		}
		if ss.Project != "" {
			t.projects[ss.Project] = true
		}
	}
	t.sessions = slices.Sorted(maps.Keys(t.use))
	for _, id := range t.sessions {
		u := t.use[id]
		t.tokens = addTokens(t.tokens, u.tokens)
		ss := s.sessions[id]
		u.busy, u.busyFromAgent = busyOf(u.run, u.minutes)
		t.busy += u.busy
		if u.busyFromAgent {
			t.busyFromAgent++
		}
		u.minor = minor(u.outcome, ss.Verdict != "", u.minutes, u.busy, u.tokens.Output)
		if u.minor {
			t.short++
		} else if ss.Project != "" {
			t.working[ss.Project] = true
		}
		pl := placeOf(ss.Project, ss.CWD)
		pu, ok := t.byPlace[pl.key]
		if !ok {
			pu = &ProjectUsage{Project: pl.project, Label: pl.label}
			t.byPlace[pl.key] = pu
		}
		pu.Minutes += u.minutes
		pu.Busy += u.busy
		pu.Tokens = addTokens(pu.Tokens, u.tokens)
		pu.Sessions++
	}
	t.countWork(s, d)
	return t
}

// busyOf is a session-day's busy time in seconds: the part of its run time
// when its turns ran (core.RunTotal.Turns), or where it recorded none -- a
// Codex session, a Claude Code session harvested before run time was -- its
// agent time, fromAgent set. The part when only its background commands ran
// never counts: a background wait (a poll for a deploy, `seam task wait`)
// would read as hours of work. A run record that is all background is a busy
// time of none, never agent time standing in.
func busyOf(run core.RunTotal, minutes int) (seconds int, fromAgent bool) {
	switch {
	case run.Seconds > 0:
		return run.Turns(), false
	case minutes > 0:
		return minutes * 60, true
	}
	return 0, false
}

// busyHours is a session-day's busy time by local hour of the day starting at
// lo, n hours long, in seconds: its run rows' turns (busyOf), or where its
// busy time is its agent time, its ledger rows' minutes.
func (u *sessionUse) busyHours(lo time.Time, n int) []int {
	out := make([]int, n)
	if u.busyFromAgent {
		for _, r := range u.rows {
			out[hourOf(r.Bucket, lo, n)] += minutesOf(r) * 60
		}
		return out
	}
	for _, r := range u.runRows {
		out[hourOf(r.Bucket, lo, n)] += r.Turns()
	}
	return out
}

// mainModel is the model a session-day's busy time goes to where its ledger
// says nothing of a quarter-hour that ran (one long command, say): the one its
// own conversation spent the most agent time with on the day, else its
// subagents', else fallback, the model the session recorded. Ties go to the
// lesser name, so it never flips between reads.
func (u *sessionUse) mainModel(fallback string) string {
	main, all := map[string]int{}, map[string]int{}
	for _, r := range u.rows {
		if r.Model == "" {
			continue
		}
		all[r.Model] += minutesOf(r)
		if r.Thread != core.UsageThreadSubagent {
			main[r.Model] += minutesOf(r)
		}
	}
	for _, by := range []map[string]int{main, all} {
		if best := heaviest(by); best != "" {
			return best
		}
	}
	return fallback
}

// heaviest is the model with the most weight, the lesser name on a tie; ""
// for none.
func heaviest(by map[string]int) string {
	best, most := "", -1
	for _, m := range slices.Sorted(maps.Keys(by)) {
		if by[m] > most {
			best, most = m, by[m]
		}
	}
	return best
}

// busyShare is the part of a session-day's busy time one model worked: by
// local hour, in seconds, and in all.
type busyShare struct {
	model string
	hours []int
	total int
}

// busyByModel splits a session-day's busy time among the models that worked
// it, by model name ascending. Each quarter-hour goes to the models whose
// messages landed in it, by their share of its agent time, a session's
// subagents counted with its own conversation: one that hands its work to
// subagents on another model is busy on that model too, and is drawn so. A
// quarter-hour that ran without a message is mainModel's. The shares add up to
// busyHours exactly, hour by hour, so nothing here makes a day longer.
func (u *sessionUse) busyByModel(fallback string, lo time.Time, n int) []busyShare {
	main := u.mainModel(fallback)
	by := map[string]*busyShare{}
	add := func(model string, hour, sec int) {
		if sec == 0 {
			return
		}
		sh, ok := by[model]
		if !ok {
			sh = &busyShare{model: model, hours: make([]int, n)}
			by[model] = sh
		}
		sh.hours[hour] += sec
		sh.total += sec
	}
	worked := map[int64]map[string]int{} // a quarter-hour's agent time by model
	for _, r := range u.rows {
		model := cmp.Or(r.Model, main)
		if u.busyFromAgent {
			add(model, hourOf(r.Bucket, lo, n), minutesOf(r)*60)
			continue
		}
		at := r.Bucket.Unix()
		if worked[at] == nil {
			worked[at] = map[string]int{}
		}
		worked[at][model] += minutesOf(r)
	}
	if !u.busyFromAgent {
		for _, r := range u.runRows {
			hour, left := hourOf(r.Bucket, lo, n), r.Turns()
			weights, sum := worked[r.Bucket.Unix()], 0
			for _, w := range weights {
				sum += w
			}
			lead := main
			if sum > 0 {
				lead = heaviest(weights)
				for _, model := range slices.Sorted(maps.Keys(weights)) {
					if model == lead {
						continue
					}
					sec := r.Turns() * weights[model] / sum
					add(model, hour, sec)
					left -= sec
				}
			}
			add(lead, hour, left) // and the seconds the division left over
		}
	}
	out := make([]busyShare, 0, len(by))
	for _, model := range slices.Sorted(maps.Keys(by)) {
		out = append(out, *by[model])
	}
	return out
}

// countWork tallies the day's tasks, items and plans.
func (t *tally) countWork(s *span, d dayRows) {
	last := map[string]string{} // task -> the status its last transition moved it to
	closing := map[string]bool{}
	created := map[string]bool{}
	kept := map[keptKey]bool{}
	drafted := map[store.PlanRef]bool{}
	plans := map[store.PlanRef]bool{}
	for _, e := range d.events {
		switch e.Kind {
		case core.EventTaskTransition:
			if e.ItemID == "" {
				continue
			}
			if e.To != "" {
				last[e.ItemID] = e.To
			}
			if e.To == string(core.TaskDone) && e.From != string(core.TaskDone) {
				closing[e.ItemID] = true
			}
			if e.Created {
				created[e.ItemID] = true
			}
			project := e.Project
			if task, ok := s.tasks[e.ItemID]; ok {
				project = task.Project
			}
			if project != "" {
				t.projects[project] = true
				t.working[project] = true
			}
			if p, ok := s.planOf(e); ok && e.To == string(core.TaskDone) {
				plans[p] = true
			}
		case core.EventMemoryWritten, core.EventTrialRecorded:
			if e.ItemID != "" {
				kept[keptKey{e.Kind, e.ItemID}] = true
			}
		case core.EventNoteWritten:
			if e.ItemID != "" && !e.Deleted {
				kept[keptKey{e.Kind, e.ItemID}] = true
			}
		case core.EventPlanCaptured, core.EventPlanPresented, core.EventPlanApproved:
			if e.PlanSlug != "" {
				drafted[store.PlanRef{Project: e.Project, Slug: e.PlanSlug}] = true
			}
		}
	}
	for id := range closing {
		if last[id] == string(core.TaskDone) {
			t.closed = append(t.closed, id)
		}
	}
	slices.Sort(t.closed)
	t.created = slices.Sorted(maps.Keys(created))
	t.kept = slices.SortedFunc(maps.Keys(kept), func(a, b keptKey) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.id, b.id))
	})
	t.drafted = slices.SortedFunc(maps.Keys(drafted), comparePlans)
	if s.history != nil {
		for _, p := range slices.SortedFunc(maps.Keys(plans), comparePlans) {
			if s.shippedOn(p, d.events, d.lo) {
				t.shipped = append(t.shipped, p)
			}
		}
	}
}

// places is the day's usage by place, most busy time first, then most agent
// time, most tokens, most sessions, and label.
func (t *tally) places() []ProjectUsage {
	out := make([]ProjectUsage, 0, len(t.byPlace))
	for _, pu := range t.byPlace {
		out = append(out, *pu)
	}
	slices.SortFunc(out, func(a, b ProjectUsage) int {
		return cmp.Or(cmp.Compare(b.Busy, a.Busy), cmp.Compare(b.Minutes, a.Minutes), cmp.Compare(b.Tokens.Total, a.Tokens.Total),
			cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.Label, b.Label), cmp.Compare(a.Project, b.Project))
	})
	return out
}

// facts is the tally as Facts.
func (t *tally) facts() Facts {
	f := Facts{
		Minutes: t.minutes, Tokens: t.tokens.Total, Output: t.tokens.Output,
		Busy: t.busy, BusyFromAgent: t.busyFromAgent,
		RunSeconds: t.run.Seconds, RunBackground: t.run.Background,
		Sessions: len(t.sessions), Short: t.short, Projects: len(t.projects), WorkProjects: len(t.working),
		TasksClosed: len(t.closed), TasksCreated: len(t.created),
		PlansShipped: len(t.shipped), PlansDrafted: len(t.drafted),
		Kept: len(t.kept), Approximate: t.approx,
	}
	for _, u := range t.use {
		if u.unreported {
			f.Unreported++
		}
	}
	// The leading project by agent time, which the places' order (by busy
	// time) need not put first.
	if t.minutes > 0 {
		top := 0
		for _, pu := range t.byPlace {
			top = max(top, pu.Minutes)
		}
		f.TopShare = top * 100 / t.minutes
	}
	return f
}

// addTokens is a plus b, field by field, its total the sum of its parts.
func addTokens(a, b core.TokenUsage) core.TokenUsage {
	out := core.TokenUsage{
		Input: a.Input + b.Input, Cached: a.Cached + b.Cached,
		CacheCreation: a.CacheCreation + b.CacheCreation, Output: a.Output + b.Output,
	}
	out.Normalize()
	return out
}
