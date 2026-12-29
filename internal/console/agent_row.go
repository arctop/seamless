package console

// One agent, one row (plan:console-next S3).
//
// An agent session is drawn from one model, agentRow, on every screen that
// shows one, by the blocks of templates/agent_shared.html: "agent-row" in a
// list (Sessions, a project's Sessions tab), and "agent-card" where the screen
// is the fleet itself (Now's On duty). Both say what the agent is doing, its
// project, its claims with the time left, and how long it has run; its name
// is a chip that copies, and its face (agent_face.go) is the same on both and
// on the Board. The card adds what a glance at the fleet needs: how the agent
// stands, its last interactions and its activity over the last hour. A screen
// makes the model with agentRows (from sessions it read) or nowAgentVM.Row
// (from Now's model). Whether the agent is live is store.SessionStateAt's to
// say, and what it is titled by sessionHeadlines'.

import (
	"cmp"
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/diary"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/markdown"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// agentRowPages are the pages that may draw an agent's row: each is parsed
// beside templates/agent_shared.html (render.go).
var agentRowPages = map[string]bool{
	"now": true, "sessions": true, "session": true, "board": true, "projectdetail": true, "inbox": true,
}

// agentLineMax is how many characters of an agent's own words a row's second
// line takes.
const agentLineMax = 140

// agentRow is one agent session as a list draws it.
type agentRow struct {
	ID, Name string
	// Title is what the session did or is doing (sessionHeadlines), From
	// which of the title's sources it is; From "" is the name.
	Title, From string
	State       store.SessionState
	Project     string // "" is the global scope
	Harness     string
	Model       string
	Account     string // restricted account that started it ("" = owner)
	// Host is the computer it ran on when that is not this one, else "".
	Host     string
	Favorite bool
	// Face is its avatar: the portrait and the tile it wears on every screen
	// (agent_face.go).
	Face bdFace
	// Line is the row's second line, in the agent's words or what it last
	// recorded: its finding, or the last thing it wrote (At is when).
	Line string
	At   time.Time
	// Claims are the tasks it holds, each with its lease; Lapsed those whose
	// lease ran out.
	Claims []nowClaimVM
	Lapsed []nowLooseVM
	// Said is its newest status on the message board, nil without one.
	Said *agentSaid
	// Today is what it shipped today, on Now; nil elsewhere.
	Today *nowContribVM
	// Ran is its wall clock, first to last sign of it; Seen the last one.
	Ran    string
	Seen   time.Time
	Tokens int
	// The session flag, "" for none (sessionRow has the words).
	Verdict, Reason, Tone string
	Kept                  bool
	// Back is the page an answer given on the row returns to; "" draws the
	// row to read alone, with no star and no answer to a gate.
	Back string
	// What only the card draws, on Now: how the agent stands (Beat, one of
	// nowBeat*), its last interactions, newest first (Did), and its events
	// over the last hour (Pace).
	Beat string
	Did  []nowDidVM
	Pace nowPaceVM
}

// agentSaid is an agent's newest status on the message board, as its row says
// it: the act in words, and what became of it when it asked for the owner.
type agentSaid struct {
	Act bdAct
	At  time.Time
	// Same says it speaks of the task the row is titled by, so the line need
	// not name it again.
	Same bool
}

// Live says the agent works now.
func (r agentRow) Live() bool { return r.State == store.SessionStateLive }

// Open says the session has not ended: live, or idle.
func (r agentRow) Open() bool { return r.Live() || r.State == store.SessionStateIdle }

// Idling says the agent is live and holds no task: working on none that
// Seamless knows of.
func (r agentRow) Idling() bool { return r.Live() && len(r.Claims)+len(r.Lapsed) == 0 }

// Doing says the title is the one task the agent holds, so the claim under it
// need not say it again.
func (r agentRow) Doing() bool { return r.From == headlineTask && len(r.Claims) == 1 }

// One says the title is all the agent holds, so its claim needs no line of its
// own.
func (r agentRow) One() bool { return r.Doing() && len(r.Lapsed) == 0 }

// Says is Said as the row draws it, knowing the row's title.
func (r agentRow) Says() *agentSaid {
	if r.Said == nil {
		return nil
	}
	said := *r.Said
	said.Same = r.From == headlineTask && len(r.Claims) > 0 && said.Act.TargetHref == "/console/tasks/"+r.Claims[0].ID
	return &said
}

// BeatWord is how the agent stands, as its card says it (nowBeats).
func (r agentRow) BeatWord() string {
	for _, b := range nowBeats {
		if b.Key == r.Beat {
			return b.One
		}
	}
	return ""
}

// BeatTone is the kit chip's tone for how the agent stands: amber only for
// what waits on the owner, red for what it says is broken, indigo while it
// works, plain while it is quiet.
func (r agentRow) BeatTone() string {
	switch r.Beat {
	case nowBeatWaits:
		return "wait"
	case nowBeatBlocked:
		return "danger"
	case nowBeatWorking:
		return "brand"
	}
	return "plain"
}

// Mark is the kit row's state mark (data-mark): the live dot, a hollow one
// for an idle session, the done and dropped marks for the closed ones.
func (r agentRow) Mark() string {
	switch r.State {
	case store.SessionStateLive:
		return "live"
	case store.SessionStateCompleted:
		return "done"
	case store.SessionStateExpired:
		return "dropped"
	}
	return "idle"
}

// Handle is the name as the chip shows it: a generated name by its harness
// and first eight digits, which tell it apart, without the account the row
// names beside it; the chip copies the whole one.
func (r agentRow) Handle() string {
	return agentHandle(strings.TrimPrefix(cmp.Or(r.Name, shortID(r.ID)), r.Account+":"))
}

// Copies is what the chip copies: the name, else the id.
func (r agentRow) Copies() string { return cmp.Or(r.Name, r.ID) }

// ProjectHref is the project's page; the global scope has none.
func (r agentRow) ProjectHref() string {
	if r.Project == "" {
		return ""
	}
	return "/console/projects/" + url.PathEscape(r.Project)
}

// agentHandle is a session's name cut to what tells it apart. A template that
// names a session outside a row uses it too, with the whole name one step away
// on the session's page.
func agentHandle(name string) string {
	account, rest, ok := strings.Cut(name, ":")
	if !ok {
		account, rest = "", name
	} else {
		account += ":"
	}
	if m := bdHandleRe.FindStringSubmatch(rest); m != nil {
		return account + m[1] + "/" + m[2]
	}
	return bdOneLine(name, 32)
}

// agentRows draws sessions as rows, in their order: titled (sessionHeadlines),
// each open one with its claims, the live ones with what they last said on the
// board. It takes a fixed number of reads however many sessions there are,
// all through the request's handle. back is the page's own address, for an
// answer given on a row.
func (s *Service) agentRows(ctx context.Context, sessions []core.Session, now time.Time, back string) []agentRow {
	heads := s.sessionHeadlines(ctx, sessions, now)
	var lapsed []core.Task
	for _, h := range heads {
		lapsed = append(lapsed, h.Lapsed...)
	}
	words, err := s.wordTasks(ctx, lapsed, now)
	if err != nil {
		s.logger.Warn("console: agent rows: lapsed claims", "error", err)
	}
	out := make([]agentRow, 0, len(sessions))
	for _, sess := range sessions {
		h := heads[sess.ID]
		r := agentRow{
			ID: sess.ID, Name: sess.Name, Title: h.Text, From: h.From,
			State:   store.SessionStateAt(sess, now, s.idleTTL()),
			Project: sess.ProjectSlug, Harness: harnessOf(sess), Model: sess.Model, Account: sess.Account,
			Favorite: sess.Favorite, Face: bdFaceOf(sess),
			Ran: sessionDuration(sess, now), Seen: sess.UpdatedAt, Tokens: sess.Tokens.Total, Back: back,
		}
		if !sameHost(sess.Host, s.hostName) {
			r.Host = sess.Host
		}
		if r.Title == "" {
			r.Title = agentHandle(cmp.Or(r.Name, shortID(r.ID)))
		}
		if h.From != headlineFinding {
			r.Line = snippet(markdown.PlainText(shownWords(sess.Findings)), agentLineMax)
		}
		for _, t := range h.Held {
			r.Claims = append(r.Claims, claimView(t, now))
		}
		for _, t := range h.Lapsed {
			r.Lapsed = append(r.Lapsed, lapsedView(t, words[t.ID]))
		}
		out = append(out, r)
	}
	s.agentsSaid(ctx, out, now)
	return out
}

// claimView is a live claim as an agent's row draws it.
func claimView(t core.Task, now time.Time) nowClaimVM {
	c := nowClaimVM{ID: t.ID, Title: t.Title, Project: t.ProjectSlug, PlanSlug: t.PlanSlug, Gate: gateView(t)}
	if t.LeaseExpiresAt != nil {
		c.LeaseExp = t.LeaseExpiresAt.UTC().Format(time.RFC3339)
		c.LeaseLeft = leaseLeft(*t.LeaseExpiresAt, now)
	}
	return c
}

// lapsedView is a claim whose lease ran out, as an agent's row draws it.
func lapsedView(t core.Task, word taskWord) nowLooseVM {
	l := nowLooseVM{ID: t.ID, Title: t.Title, Project: t.ProjectSlug, PlanSlug: t.PlanSlug, State: "lapsed",
		Since: t.UpdatedAt, Word: word, Gate: gateView(t)}
	if t.LeaseExpiresAt != nil && word.Key == wordLapsed {
		at := t.LeaseExpiresAt.UTC()
		l.LapsedAt = &at
	}
	return l
}

// Row is a live agent of Now's model as every list draws one: the same row
// agentRows makes, from the reads Now has done already. Its second line is
// its finding, else the last thing it recorded.
func (a nowAgentVM) Row(back string) agentRow {
	r := agentRow{
		ID: a.ID, Name: a.Name, Title: a.Title, From: a.from, State: store.SessionStateLive, Project: a.Project,
		Harness: a.Harness, Model: a.Model, Account: a.Account, Favorite: a.Favorite, Face: a.face,
		Claims: a.Claims, Lapsed: a.Lapsed, Ran: a.Dur, Seen: a.Beat, Tokens: a.Tokens, Back: back, Said: a.said,
		Beat: a.State, Did: a.Did, Pace: a.Pace,
	}
	if r.Project == "global" {
		r.Project = ""
	}
	if r.Title == r.Name {
		r.Title = r.Handle()
	}
	// The last thing it recorded, its start and its claims aside: the row says
	// both already.
	for _, e := range a.Trail {
		if e.Kind != string(core.EventSessionStarted) && e.Kind != string(core.EventTaskTransition) {
			r.Line, r.At = e.Summary, e.When
			break
		}
	}
	if c := a.Contrib; c != nil && (c.Closed > 0 || c.Memories > 0 || c.Notes > 0) {
		r.Today = c
	}
	return r
}

// Text is what an agent shipped today, without the zeros.
func (c nowContribVM) Text() string {
	var parts []string
	if c.Closed > 0 {
		parts = append(parts, plural(c.Closed, "task", "tasks")+" closed")
	}
	if c.Memories > 0 {
		parts = append(parts, plural(c.Memories, "memory", "memories"))
	}
	if c.Notes > 0 {
		parts = append(parts, plural(c.Notes, "note", "notes"))
	}
	return strings.Join(parts, ", ")
}

// agentsSaid gives each live row its agent's newest status on the message
// board, while that feature is on, with one that needs the owner said apart. A
// read that fails costs the lines, never the page.
func (s *Service) agentsSaid(ctx context.Context, rows []agentRow, now time.Time) {
	var ids []string
	for _, r := range rows {
		if r.Live() {
			ids = append(ids, r.ID)
		}
	}
	said := s.boardSaid(ctx, ids, now)
	for i := range rows {
		rows[i].Said = said[rows[i].ID]
	}
}

// boardSaid is the newest status of each of the sessions named, by session:
// one that has posted none in the last bdFresh is absent, and so is everyone
// while the message board is off.
func (s *Service) boardSaid(ctx context.Context, ids []string, now time.Time) map[string]*agentSaid {
	if len(ids) == 0 || !features.Enabled(s.effectiveFeatures(ctx), features.MessageBoard) {
		return nil
	}
	db := s.db(ctx)
	latest, err := store.BoardLatestStatuses(ctx, db, bdStatusScan)
	if err != nil {
		s.logger.Warn("console: agents: board statuses", "error", err)
		return nil
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	var rows []bdRow
	for _, m := range latest {
		if wanted[m.Sender.Session] && now.Sub(m.CreatedAt) < bdFresh {
			rows = append(rows, bdRow{Seq: m.Seq, SentAt: m.CreatedAt, FromID: m.Sender.Session, Type: string(m.Type),
				Refs: m.Refs, NeedsOwner: m.NeedsOwner, Fields: boardFields(m.Body)})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	tasks, err := bdTasksOf(ctx, db, rows)
	if err != nil {
		s.logger.Warn("console: agents: board tasks", "error", err)
		tasks = map[string]core.Task{}
	}
	out := make(map[string]*agentSaid, len(rows))
	for _, r := range rows {
		if act := bdActOf(r, tasks, ""); act != nil {
			act.Ask = bdAskOf(r, tasks, r.Seq)
			out[r.FromID] = &agentSaid{Act: *act, At: r.SentAt}
		}
	}
	return out
}

// --- What a session is titled by --------------------------------------------

// The sources of a session's title (sessionHeadline.From), in the order they
// are asked.
const (
	headlineTask    = "task"    // the task it holds with a live claim: what it is doing now
	headlinePrompt  = "prompt"  // its first prompt: what it was asked
	headlineFinding = "finding" // its agent's own finding: what it says it did
	headlineClosed  = "closed"  // the task it closed last
)

// sessionHeadline is what a session is titled by.
type sessionHeadline struct {
	// Text is the title; "" when the session has none of the sources, and
	// keeps its name.
	Text string
	// From is where Text came from, one of the constants above.
	From string
	// Held is the tasks the session holds with a live claim, oldest-created
	// first (ClaimsHeldBy's order), Lapsed those whose lease ran out.
	Held, Lapsed []core.Task
}

// sessionHeadlines titles sessions by what each did or is doing, never by a
// generated name while there is anything better. This is the one place that
// says the order of the sources, and every screen titles a session by it (its
// row, its page, the tab, the panel):
//
//  1. the task it holds with a live claim, and how many more it holds;
//  2. its first prompt (store.SessionFirstPrompts), what it was asked;
//  3. its agent's own finding, what it says it did (a harvested one is not
//     its own: diary.ExplicitFindings);
//  4. the task it closed last, and how many more it closed;
//  5. its name.
//
// A prompt and a finding show as their first line with words, markdown
// stripped, cut on a word (diary.FirstLine). The reads are three statements
// at most for the whole list, through the request's handle, so a locked
// project's tasks and prompts are absent from each. A read that fails costs
// the titles, never the page.
func (s *Service) sessionHeadlines(ctx context.Context, sessions []core.Session, now time.Time) map[string]sessionHeadline {
	out := make(map[string]sessionHeadline, len(sessions))
	db := s.db(ctx)
	var open []string
	for _, sess := range sessions {
		if sess.Status == core.SessionActive {
			open = append(open, sess.ID)
		}
	}
	if len(open) > 0 {
		held, err := store.ClaimsHeldBy(ctx, db, open)
		if err != nil {
			s.logger.Warn("console: session headlines: claims", "error", err)
		}
		for id, tasks := range held {
			var h sessionHeadline
			for _, t := range tasks {
				if t.ClaimLive(now) {
					h.Held = append(h.Held, t)
				} else {
					h.Lapsed = append(h.Lapsed, t)
				}
			}
			if n := len(h.Held); n > 0 {
				h.Text, h.From = andMore(h.Held[0].Title, n), headlineTask
			}
			out[id] = h
		}
	}
	untitled := func() []string {
		var ids []string
		for _, sess := range sessions {
			if out[sess.ID].Text == "" {
				ids = append(ids, sess.ID)
			}
		}
		return ids
	}
	title := func(id, text, from string) {
		if text != "" {
			h := out[id]
			h.Text, h.From = text, from
			out[id] = h
		}
	}
	if ids := untitled(); len(ids) > 0 {
		// A session's first prompt of all its life, not of a day.
		prompts, err := store.SessionFirstPrompts(ctx, db, ids)
		if err != nil {
			s.logger.Warn("console: session headlines: first prompts", "error", err)
		}
		for _, id := range ids {
			title(id, headlineText(prompts[id]), headlinePrompt)
		}
	}
	for _, sess := range sessions {
		if out[sess.ID].Text == "" && diary.ExplicitFindings(sess.Findings) {
			title(sess.ID, headlineText(sess.Findings), headlineFinding)
		}
	}
	if ids := untitled(); len(ids) > 0 {
		closed, err := store.SessionsClosedTasks(ctx, db, ids)
		if err != nil {
			s.logger.Warn("console: session headlines: closed tasks", "error", err)
		}
		for id, tasks := range closed {
			title(id, andMore(tasks[0].Title, len(tasks)), headlineClosed)
		}
	}
	return out
}

// headlineText is a prompt or a finding as a title: its first line.
func headlineText(text string) string { return diary.FirstLine(shownWords(text)) }

// shownWordsMax is how much of a text a line of it is made from.
const shownWordsMax = 1024

// shownWords is the start of what an agent or its owner wrote, as a line of it
// is shown: every secret redacted before the line is cut (one a cut went
// through would no longer look like one) and every hidden character spelled
// out, as the session's page shows the whole prompt (sessionAsked). A list
// asks it of each of its rows, so it reads no more than a line can take, up to
// the last whole word.
func shownWords(text string) string {
	if text = strings.TrimSpace(text); len(text) > shownWordsMax {
		text = strings.ToValidUTF8(text[:shownWordsMax], "")
		if at := strings.LastIndexAny(text, " \t\n"); at > 0 {
			text = text[:at]
		}
	}
	return screening.RevealHidden(screening.RedactSecrets(text))
}

// andMore is a task's title as a session's, with how many more of the n there
// are.
func andMore(title string, n int) string {
	text := core.TruncateWords(shownTitle(title), diary.AboutMaxRunes)
	if n > 1 {
		text += ", and " + plural(n-1, "more task", "more tasks")
	}
	return text
}
