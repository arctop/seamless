package console

// A session's page (plan:console-next S3) answers five questions, in this
// order: what it was asked, what it was given, what it did, what it cost, and
// whether it went wrong. Its head is the agent's row in large: the same title
// (sessionHeadlines), the same name chip and the same state word, over one
// line that says how the session ended. The conversation's card and the timeline of
// its events follow, the timeline folded.

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

const (
	// sessionAskedMax is how many characters of its first prompt a session's
	// page shows; the timeline has every prompt whole.
	sessionAskedMax = 4000
	// sessionGivenMax is how many of the items that reached a session its page
	// names.
	sessionGivenMax = 12
)

// sessGivenVM is a memory or a note that reached the agent: put in its
// context by a briefing, a matched prompt or a recall. Read says it opened it
// too.
type sessGivenVM struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
	Href  string `json:"-"`
	Read  bool   `json:"read"`
}

// sessEndBit is one clause of the line that says how a session ended; Bad
// marks one that says something went wrong.
type sessEndBit struct {
	Text string `json:"text"`
	Bad  bool   `json:"bad,omitempty"`
}

// sessionAnswers is what a session's page says beyond its events: the row its
// head is drawn from and the answers the events do not hold.
type sessionAnswers struct {
	Row   agentRow           `json:"-"`
	Title string             `json:"title"`
	From  string             `json:"titleFrom,omitempty"`
	State store.SessionState `json:"state"`
	// Asked is its first prompt as it was typed, to sessionAskedMax
	// characters; AskedCut says there is more.
	Asked    string `json:"asked,omitempty"`
	AskedCut bool   `json:"askedCut,omitempty"`
	// Given names what reached it, GivenMore how many more did, and Briefing
	// is the event that carries the first of it.
	Given     []sessGivenVM `json:"given,omitempty"`
	GivenMore int           `json:"givenMore,omitempty"`
	Briefing  string        `json:"briefing,omitempty"`
	// Worked is the time its agent was at work, Background the words for the
	// part of it that was background commands alone; "" for none recorded.
	Worked     string `json:"worked,omitempty"`
	Background string `json:"background,omitempty"`
	// Failed counts the calls that failed, of the events the page read.
	Failed int `json:"failedCalls"`
	// Lapsed are the claims it left behind: tasks still in its name whose
	// lease ran out.
	Lapsed []claimedTaskVM `json:"lapsedClaims,omitempty"`
	// End is how it ended, in clauses.
	End []sessEndBit `json:"end"`
}

// sessionAsked is a session's first prompt whole, to sessionAskedMax
// characters: the agent's owner's words or another agent's, so secrets are
// redacted and hidden characters spelled out, as the held writes show text
// (heldText), and the template escapes it. "" for a session with no prompt
// recorded. A read that fails costs the answer, never the page.
func (s *Service) sessionAsked(ctx context.Context, id string) (asked string, cut bool) {
	prompts, err := store.SessionFirstPrompts(ctx, s.db(ctx), []string{id})
	if err != nil {
		s.logger.Warn("console: session first prompt", "session", id, "error", err)
		return "", false
	}
	// Redacted before the cut: a secret the cut went through would no longer
	// look like one.
	text := []rune(screening.RedactSecrets(strings.TrimSpace(prompts[id])))
	if len(text) > sessionAskedMax {
		text, cut = text[:sessionAskedMax], true
	}
	return screening.RevealHidden(string(text)), cut
}

// sessionGiven names the items that reached a session, in the order they did
// with the ones it opened first, from the ids its events carry. Only what
// resolves through the request's handle is named, so an item of a locked
// project is absent; one deleted since is too.
func (s *Service) sessionGiven(ctx context.Context, order []string, read map[string]struct{}) (given []sessGivenVM, more int) {
	if len(order) == 0 {
		return nil, 0
	}
	db := s.db(ctx)
	mems, err := store.MemoriesByIDs(ctx, db, order)
	if err != nil {
		s.logger.Warn("console: session context: memories", "error", err)
	}
	notes, err := store.NotesByIDs(ctx, db, order)
	if err != nil {
		s.logger.Warn("console: session context: notes", "error", err)
	}
	for _, id := range order {
		_, opened := read[id]
		if m, ok := mems[id]; ok {
			given = append(given, sessGivenVM{ID: id, Title: m.Name, Kind: string(m.Kind), Href: "/console/memories/" + id, Read: opened})
		} else if n, ok := notes[id]; ok {
			given = append(given, sessGivenVM{ID: id, Title: n.Title, Kind: "note", Href: "/console/notes/" + id, Read: opened})
		}
	}
	slices.SortStableFunc(given, func(a, b sessGivenVM) int {
		switch {
		case a.Read == b.Read:
			return 0
		case a.Read:
			return -1
		}
		return 1
	})
	if len(given) > sessionGivenMax {
		given, more = given[:sessionGivenMax], len(given)-sessionGivenMax
	}
	return given, more
}

// sessionWorked is a session's recorded time at work, and the words for the
// part of it that was background commands alone, from its run rows; "" for
// none.
func (s *Service) sessionWorked(ctx context.Context, id string) (worked, background string) {
	run, err := store.SessionRun(ctx, s.db(ctx), id)
	if err != nil {
		s.logger.Warn("console: session run time", "session", id, "error", err)
		return "", ""
	}
	var all, behind int
	for _, r := range run {
		all, behind = all+int(r.Seconds), behind+int(r.Background)
	}
	if all > 0 {
		worked = compactDur(time.Duration(all) * time.Second)
	}
	if behind > 0 {
		background = compactDur(time.Duration(behind)*time.Second) + " of it background commands alone"
	}
	return worked, background
}

// sessionEnd says how a session ended, or how it stands, from what is
// recorded: whether it left findings, the mishaps it reported, the calls that
// failed and the claims it left behind.
func sessionEnd(d sessionDetail) []sessEndBit {
	var out []sessEndBit
	say := func(bad bool, text string) { out = append(out, sessEndBit{Text: text, Bad: bad}) }
	switch d.State {
	case store.SessionStateLive:
		say(false, "live now")
	case store.SessionStateIdle:
		say(false, "still open, and not live: it was last heard from "+agoPhrase(d.Session.UpdatedAt))
	case store.SessionStateExpired:
		say(true, "expired: it stopped without saying it ended")
	default:
		switch {
		case diary.ExplicitFindings(d.Findings):
			say(false, "ended with findings")
		case d.Findings != "":
			say(false, "ended with a summary Seamless harvested, no findings of its own")
		default:
			say(false, "ended without findings")
		}
	}
	if n := len(d.Mishaps); n > 0 {
		var types []string
		for _, m := range d.Mishaps {
			if m.Type != "" && !slices.Contains(types, m.Type) {
				types = append(types, m.Type)
			}
		}
		text := plural(n, "mishap", "mishaps")
		if len(types) > 0 {
			text += " (" + strings.Join(types, ", ") + ")"
		}
		say(true, text)
	} else {
		say(false, "no mishap reported")
	}
	if d.Failed > 0 {
		say(true, plural(d.Failed, "failed call", "failed calls"))
	}
	if n := len(d.ClaimedTasks); n > 0 {
		say(false, "holds "+plural(n, "claim", "claims"))
	}
	switch n := len(d.Lapsed); {
	case n > 0 && d.Row.Open():
		say(true, "let "+plural(n, "claim", "claims")+" lapse")
	case n > 0:
		say(true, plural(n, "claim", "claims")+" left behind, lapsed")
	case len(d.ClaimedTasks) == 0 && !d.Row.Open():
		say(false, "no claim left behind")
	}
	return out
}

// Wrong reports whether anything the page knows says the session went wrong.
func (d sessionDetail) Wrong() bool {
	return slices.ContainsFunc(d.End, func(b sessEndBit) bool { return b.Bad })
}

// Harvested says the findings are a summary Seamless made, not its agent's
// own words.
func (d sessionDetail) Harvested() bool {
	return d.Findings != "" && !diary.ExplicitFindings(d.Findings)
}

// answers fills in what the page and the panel say of a session beyond its
// events. The panel is a summary: it names what reached the session nowhere
// and shows no prompt (full false).
func (s *Service) answers(ctx context.Context, d *sessionDetail, sess core.Session, now time.Time, full bool) {
	rows := s.agentRows(ctx, []core.Session{sess}, now, "/console/sessions/"+sess.ID)
	d.Row = rows[0]
	d.Title, d.From, d.State = d.Row.Title, d.Row.From, d.Row.State
	d.Mishaps = s.sessionMishaps(ctx, sess.ID)
	for _, in := range d.Interactions {
		if in.IsError {
			d.Failed++
		}
	}
	if full {
		d.Asked, d.AskedCut = s.sessionAsked(ctx, sess.ID)
		d.Prompt = diary.FirstLine(d.Asked)
		d.Worked, d.Background = s.sessionWorked(ctx, sess.ID)
	}
	d.End = sessionEnd(*d)
}
