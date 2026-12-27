package ownerapi

// The Diary's day on the wire: internal/diary's day model, which the console
// draws, as this version's members. The mapping reads nothing: the day was
// read through the phone's reach, so a locked project's work is absent from
// it, and an item that no longer resolves through that handle is told as the
// day recorded it.

import (
	"cmp"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/diary"
)

const dayLayout = "2006-01-02"

func diaryRef(r diary.Ref) DiaryRef {
	return DiaryRef{Kind: string(r.Kind), ID: r.ID, Title: r.Title, Project: r.Project, Resolved: r.Resolved, Status: r.Status}
}

func diaryRefs(rs []diary.Ref) []DiaryRef {
	out := make([]DiaryRef, 0, len(rs))
	for _, r := range rs {
		out = append(out, diaryRef(r))
	}
	return out
}

func diaryRefOf(r diary.Ref) *DiaryRef {
	out := diaryRef(r)
	return &out
}

func diaryThread(t diary.Thread) DiaryThread {
	out := DiaryThread{Key: t.Key, Kind: string(t.Kind), Label: t.Label, Project: t.Project, Shipped: t.Shipped,
		Moved: []DiaryMove{}, Sessions: []DiarySession{},
		Use:    DiaryUse{BusySeconds: t.Busy, AgentMinutes: t.Minutes, Tokens: t.Tokens.Total, Sessions: len(t.Sessions)},
		Shared: t.Shared, Unreported: t.Unreported, Kept: diaryRefs(t.Kept), Commits: diaryRefs(t.Commits), Reasons: []string{}, Pinned: t.Pinned}
	if t.Plan != nil {
		out.Plan = t.Plan.ID
	}
	if p := t.Progress; p != nil {
		out.Start = &DiaryCount{Closed: p.Start.Closed, Total: p.Start.Total}
		out.End = &DiaryCount{Closed: p.End.Closed, Total: p.End.Total}
	}
	for _, m := range t.Moved {
		out.Moved = append(out.Moved, diaryMove(m))
	}
	out.Sessions = diarySessions(t.Sessions)
	for _, r := range t.Reasons {
		out.Reasons = append(out.Reasons, r.Kind)
	}
	return out
}

func diaryMove(m diary.Move) DiaryMove {
	return DiaryMove{Task: diaryRef(m.Task), From: m.From, To: m.To, At: Stamp(m.At), Created: m.Created, Claimed: m.Claimed, Closed: m.Closed}
}

// diaryClosed is every task the day closed as done, in the order they last
// changed: the closed ones among the threads' moves. A task moved in one
// thread alone, so none is in it twice, and every thread of the day is in the
// spotlight or beside it.
func diaryClosed(threads ...[]diary.Thread) []DiaryMove {
	var closed []diary.Move
	for _, t := range slices.Concat(threads...) {
		for _, m := range t.Moved {
			if m.Closed {
				closed = append(closed, m)
			}
		}
	}
	slices.SortStableFunc(closed, func(a, b diary.Move) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Task.ID, b.Task.ID))
	})
	out := make([]DiaryMove, 0, len(closed))
	for _, m := range closed {
		out = append(out, diaryMove(m))
	}
	return out
}

// diaryClock is the clock the day is told by: how far start's zone, the
// server's, is ahead of UTC when the day starts, and where that changes
// within the day the change, nil on every other day.
func diaryClock(start, end time.Time) (offset int, change *ClockChange) {
	_, offset = start.Zone()
	for at := start; ; {
		_, next := at.ZoneBounds()
		if next.IsZero() || !next.Before(end) {
			return offset, nil
		}
		// A zone can take another name and keep its distance from UTC.
		if _, o := next.Zone(); o != offset {
			return offset, &ClockChange{At: Stamp(next), UTCOffset: o}
		}
		at = next
	}
}

func diarySessions(ss []diary.SessionDay) []DiarySession {
	out := make([]DiarySession, 0, len(ss))
	for _, s := range ss {
		out = append(out, diarySession(s))
	}
	return out
}

func diarySession(s diary.SessionDay) DiarySession {
	return DiarySession{Session: diaryRef(s.Session), Harness: s.Harness, Model: s.Model, Account: s.Account, About: s.About,
		Flag: s.Flag, Use: DiaryUse{BusySeconds: s.Busy, AgentMinutes: s.Minutes, Tokens: s.Tokens.Total},
		Unreported: s.Unreported, BusyFromAgent: s.BusyFromAgent, Shared: s.Shared, Started: s.Started, Ended: s.Ended}
}

func diaryThreads(ts []diary.Thread) []DiaryThread {
	out := make([]DiaryThread, 0, len(ts))
	for _, t := range ts {
		out = append(out, diaryThread(t))
	}
	return out
}

// diaryOf is one day as the API answers it.
func diaryOf(e diary.Entry) Diary {
	out := Diary{
		Day: Day(e.Day), Start: Stamp(e.Start), End: Stamp(e.End), Hours: e.Hours, Today: e.Today,
		Headline: e.Headline, Character: e.Character.Word, Rule: e.Character.Rule,
		Use: DiaryUse{BusySeconds: e.Facts.Busy, AgentMinutes: e.Facts.Minutes, Tokens: e.Facts.Tokens, Sessions: e.Facts.Sessions},
		Facts: map[string]int{
			"sessions": e.Facts.Sessions, "short_sessions": e.Facts.Short, "projects": e.Facts.Projects,
			"tasks_closed": e.Facts.TasksClosed, "tasks_created": e.Facts.TasksCreated, "plans_shipped": e.Facts.PlansShipped,
			"plans_drafted": e.Facts.PlansDrafted, "kept": e.Facts.Kept, "unreported": e.Facts.Unreported,
			"output_tokens": e.Facts.Output,
		},
		Spotlight: diaryThreads(e.Spotlight), Also: diaryThreads(e.Also),
		Short:         DiaryUse{BusySeconds: e.Short.Busy, AgentMinutes: e.Short.Minutes, Sessions: e.Short.Count},
		ShortSessions: diarySessions(e.Short.Sessions), TasksClosed: diaryClosed(e.Spotlight, e.Also),
		Kept: []DiaryKept{}, Moments: []DiaryMoment{}, Agents: []DiaryAgent{}, Projects: []DiaryProject{}, ByHour: []DiaryHour{},
	}
	out.UTCOffset, out.ClockChange = diaryClock(e.Start, e.End)
	// The days beside it, by the calendar: a day has 23, 24 or 25 hours.
	if day, err := time.ParseInLocation(dayLayout, e.Day, e.Start.Location()); err == nil {
		out.Earlier = Day(day.AddDate(0, 0, -1).Format(dayLayout))
		if !e.Today {
			out.Later = Day(day.AddDate(0, 0, 1).Format(dayLayout))
		}
	}
	for _, s := range e.Short.Sessions {
		out.Short.Tokens += s.Tokens.Total
	}
	for _, group := range [][]diary.KeptItem{e.Kept.Memories, e.Kept.Notes, e.Kept.Trials} {
		for _, k := range group {
			out.Kept = append(out.Kept, DiaryKept{Item: diaryRef(k.Item), New: k.New, At: Stamp(k.At)})
		}
	}
	for _, r := range e.Moments.Shipped {
		out.Moments = append(out.Moments, DiaryMoment{Kind: "shipped", Text: r.Title, Ref: diaryRefOf(r)})
	}
	for _, r := range e.Moments.Commits {
		m := DiaryMoment{Kind: "commit", Text: r.Title, Ref: diaryRefOf(r)}
		if r.Owner != nil && r.Owner.Kind == diary.RefSession {
			m.Session = diaryRefOf(*r.Owner)
		}
		out.Moments = append(out.Moments, m)
	}
	for _, f := range e.Moments.Flags {
		text := f.Verdict
		if f.Reason != "" {
			text += ": " + f.Reason
		}
		out.Moments = append(out.Moments, DiaryMoment{Kind: "flag", At: Stamp(f.At), Text: text, Session: diaryRefOf(f.Session)})
	}
	for _, m := range e.Moments.Mishaps {
		out.Moments = append(out.Moments, DiaryMoment{Kind: "mishap", At: Stamp(m.At), Text: m.Event.Title, Ref: diaryRefOf(m.Event),
			Session: diaryRefOf(m.Session)})
	}
	for _, a := range e.Usage.Agents {
		out.Agents = append(out.Agents, DiaryAgent{Harness: a.Harness, Model: a.Model, Account: a.Account,
			Use: DiaryUse{BusySeconds: a.Busy, AgentMinutes: a.Minutes, Tokens: a.Tokens.Total, Sessions: a.Sessions}})
	}
	for _, p := range e.Usage.Projects {
		out.Projects = append(out.Projects, DiaryProject{Project: p.Project, Label: p.Label,
			Use: DiaryUse{BusySeconds: p.Busy, AgentMinutes: p.Minutes, Tokens: p.Tokens.Total, Sessions: p.Sessions}})
	}
	for _, hr := range e.Usage.Hours {
		out.ByHour = append(out.ByHour, DiaryHour{Start: Stamp(hr.Start), BusySeconds: hr.Busy, AgentMinutes: hr.Minutes, Tokens: hr.Tokens})
	}
	return out
}
