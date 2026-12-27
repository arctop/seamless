package console

// What the "needs you" model says on this console beside its items
// (plan:console-ux-pass UX 12, plan:console-next H1 and I5).
//
// What waits on the owner is one model, internal/needs: an item per waiting
// thing, with its evidence, its decisions and the proof each takes. Home
// draws the items and decides them (inbox.go), with the screen and the route
// this console answers each on (needs_items.go). This file holds the rest:
//
//   - The kinds, as Home's lines and the tests name them. Which of them count
//     is one table, ownerneeds.Kinds: Home's head, its badge, the tab's title
//     and the owner's briefings all count those and nothing else.
//   - The lines Home draws under its counted lanes, which are no items of the
//     model: the gates that wait on someone else (work is stopped behind
//     them, but not on the owner), and the owner's upkeep, each with its own
//     size: mishaps not yet reviewed, an update that failed or paused itself,
//     backups failing, missing or older than a week, gardener proposals, what
//     automatic apply applied, memories going stale. Neither is ever counted.
//   - ownerNext, where an owner's action returns.
//
// A line whose optional feature is off does not exist: its read never runs.
// Every read goes through the request's handle (s.db(ctx)), so a locked
// project's gates and mishaps are absent from the read itself. A failed read
// costs its line, never the page.

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The kinds: stable keys for the sidebar's table, for the ids of Home's lines
// and for their JSON.
const (
	needAccess      = "access"
	needHeld        = "held"
	needLocks       = "lock-declarations"
	needGates       = "gates"
	needGatesOthers = "gates-others"
	needPlans       = "plan-approval"
	needLapsed      = "claims-lapsed"
	needUnclaimed   = "claims-unclaimed"
	needMishaps     = "mishaps"
	needUpdates     = "updates"
	needBackups     = "backups"
	needProposals   = "proposals"
	needAutoApplied = "auto-applied"
	needStale       = "stale"
)

// backupOldAfter is when the newest backup counts as old.
const backupOldAfter = 7 * 24 * time.Hour

// needTendBadges is the housekeeping kinds that keep a number on their own
// sidebar row (badgeTend): a size, never a count of something waiting.
var needTendBadges = map[string]string{
	needMishaps:   "mishaps",
	needProposals: "proposals",
}

// attnCard is one of the lines Home draws for something that is no item of
// the model: a group of things, with the screen that answers it. An empty
// bucket is no line at all: "0 mishaps" would say nothing.
type attnCard struct {
	// Kind is the line's stable key (the need* constants).
	Kind string
	Sev  string // "danger" | "warn" | "info"
	Icon string
	// Title says how many things the line stands for.
	Title string
	Sub   string
	// Href is the screen that answers the line, whatever the level.
	Href string
}

// needField is one hidden field of a decision's form.
type needField struct{ Name, Value string }

// needAnswer is the text field a gate's form takes: the owner's answer to
// its question, posted as the form field Name. Mark
// identifies the question (store.GateMark), in the field's id: a changed
// question gets a field of its own.
type needAnswer struct {
	Name        string
	Mark        string
	Label       string
	Placeholder string
	Max         int
	// Picks are words the question itself offers as its answer (gatePicks).
	Picks []string
}

// gateYesNo are the words a question that takes yes or no begins with.
var gateYesNo = map[string]bool{
	"am": true, "are": true, "can": true, "could": true, "did": true, "do": true, "does": true, "had": true, "has": true,
	"have": true, "is": true, "may": true, "must": true, "ok": true, "okay": true, "shall": true, "should": true,
	"was": true, "were": true, "will": true, "would": true,
	"allow": true, "approve": true, "delete": true, "drop": true, "keep": true, "merge": true, "publish": true,
	"release": true, "remove": true, "ship": true,
}

// gateAsks are the words a question that wants something named begins with.
var gateAsks = map[string]bool{
	"how": true, "what": true, "when": true, "where": true, "which": true, "who": true, "whom": true, "whose": true, "why": true,
}

// gatePickWords is the longest side of a "this or that" question offered as a
// word to pick.
const gatePickWords = 4

// gatePicks is what a gate's question offers as its answer, read from its form
// alone: Yes and No for one that begins as such a question does, the two sides
// of a short "Saturday or Sunday?". Any other question, and one that asks
// twice, offers none, and the owner writes the answer. A pick only fills the
// field: the owner sends it, or changes it first.
func gatePicks(question string) []string {
	head, _, asked := strings.Cut(question, "?")
	if !asked || strings.Count(question, "?") != 1 {
		return nil
	}
	if i := strings.LastIndexAny(head, ".!;:\n"); i >= 0 {
		head = head[i+1:]
	}
	words := strings.Fields(head)
	if len(words) == 0 {
		return nil
	}
	first := strings.ToLower(strings.Trim(words[0], `"'(,`))
	either := slices.Index(words, "or")
	switch {
	case gateAsks[first]:
		return nil
	case either < 0 && gateYesNo[first]:
		return []string{"Yes", "No"}
	case either <= 0 || gateYesNo[first] || strings.Contains(head, ","):
		return nil
	}
	left, right := words[:either], words[either+1:]
	if len(left) > gatePickWords || len(right) == 0 || len(right) > gatePickWords || slices.Contains(right, "or") {
		return nil
	}
	return []string{whySentence(strings.Join(left, " ")), whySentence(strings.Join(right, " "))}
}

// gateAnswerMax is the longest gate note the task forms take.
const gateAnswerMax = 2000

// needsInput is what the caller already read that the upkeep lines reuse.
type needsInput struct {
	now                    time.Time
	pending                int
	staleUnseen, staleDays int
}

// needOthers is the open gates that wait on anyone but the owner, named, as
// one line: it opens the one gate, or the Tasks list's Waiting on others with
// plan steps shown, where the owner can still mark any of them as handled. A
// step that waits only because a gate blocks it is counted through that gate.
func needOthers(others []core.Task) []attnCard {
	if len(others) == 0 {
		return nil
	}
	card := attnCard{
		Kind: needGatesOthers, Sev: "info", Icon: "flag",
		Title: plural(len(others), "gate waits on ", "gates wait on ") + gateHolders(others),
		Sub:   "the work behind them waits until they are handled",
		Href:  "/console/tasks?steps=1#" + taskGroupID(taskGroupWaiting),
	}
	if len(others) == 1 {
		card.Sub = shownTitle(others[0].Title)
		card.Href = "/console/tasks/" + url.PathEscape(others[0].ID)
	}
	return []attnCard{card}
}

// gateHoldersNamed is how many holders the others card names before it
// counts the rest: the title is one line of a strip card, and a deployment
// with many gates on many people once named 14 there.
const gateHoldersNamed = 3

// gateHolders names who the gates wait on, for the others card's title: the
// holders with the most gates first, a name spelled two ways counted once
// (the first spelling wins), and past gateHoldersNamed the first two named
// and the rest counted ("dana, lee and 5 others").
func gateHolders(gates []core.Task) string {
	type holder struct {
		name string
		n    int
	}
	var hs []holder
	at := map[string]int{}
	for _, t := range gates {
		name := cmp.Or(strings.TrimSpace(t.Gate.Who), "people")
		key := strings.ToLower(name)
		if i, ok := at[key]; ok {
			hs[i].n++
			continue
		}
		at[key] = len(hs)
		hs = append(hs, holder{name: name, n: 1})
	}
	slices.SortStableFunc(hs, func(a, b holder) int { return cmp.Compare(b.n, a.n) })
	names := make([]string, 0, gateHoldersNamed)
	for _, h := range hs {
		names = append(names, h.name)
		if len(names) == gateHoldersNamed {
			break
		}
	}
	if len(hs) > gateHoldersNamed {
		rest := len(hs) - (gateHoldersNamed - 1)
		return strings.Join(names[:gateHoldersNamed-1], ", ") + " and " + strconv.Itoa(rest) + " others"
	}
	return approval.JoinAnd(names)
}

// needMishapReview is the agent-reported mishaps since the owner last marked
// them reviewed on the Mishaps screen (every report before the first review),
// at their true count. Reviewing them is reading them, so the item links
// there and its Mark reviewed clears it.
func (s *Service) needMishapReview(ctx context.Context) []attnCard {
	if s.cfg.Events == nil {
		return nil
	}
	n, at, reviewed, err := s.unreviewedMishaps(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: mishaps for the upkeep lines", "error", err)
		return nil
	}
	if n == 0 {
		return nil
	}
	sub := ""
	if latest, lerr := s.recentMishaps(ctx, 1); lerr == nil && len(latest) > 0 {
		m := latest[0]
		where := "global scope"
		if m.Project != "" {
			where = m.Project
		}
		sub = "latest "
		if m.Type != "" {
			sub += m.Type + " "
		}
		sub += agoPhrase(m.When) + " in " + where + " · "
	}
	if reviewed {
		sub += "since you marked them reviewed " + agoPhrase(at)
	} else {
		sub += "review recurrence, then mark them reviewed"
	}
	return []attnCard{{
		Kind: needMishaps, Sev: "danger", Icon: "triangle-alert",
		Title: plural(n, "mishap to review", "mishaps to review"),
		Sub:   sub, Href: mishapsPath,
	}}
}

// needUpdate is an update that failed, rolled back or paused itself: the
// trouble banner's words (updateAlertFor), built from parsed versions and
// fixed words only.
func (s *Service) needUpdate(now time.Time) []attnCard {
	if s.cfg.Updates == nil {
		return nil
	}
	a := updateAlertFor(s.cfg.Updates.Status(), now)
	if a == nil {
		return nil
	}
	sev := "warn"
	if a.Danger {
		sev = "danger"
	}
	return []attnCard{{
		Kind: needUpdates, Sev: sev, Icon: "refresh-cw",
		Title: strings.TrimSuffix(a.Head, "."), Sub: a.Line, Href: updatesSectionHref,
	}}
}

// needBackup is backups in trouble: the backup service stopped, automatic
// backups failing or overdue (the every-page alert's words), no backup at
// all, or a newest backup older than a week.
func (s *Service) needBackup(now time.Time) []attnCard {
	if s.cfg.Backups == nil {
		return nil
	}
	st := s.cfg.Backups.Status()
	card := attnCard{Kind: needBackups, Sev: "warn", Icon: "archive", Href: backupsSectionHref}
	switch {
	case st.Stopped:
		card.Sev, card.Title = "danger", "Backups stopped"
		card.Sub = "the backup service stopped after an internal error; Settings says what to do"
	case st.Alert(now):
		a := backupAlertFor(st, now)
		card.Title, card.Sub = strings.TrimSuffix(a.Head, "."), a.Line
		if st.Failures >= 2 {
			card.Sev = "danger"
		}
	case st.LastBackup == nil && st.Running == nil:
		card.Title = "No backup yet"
		card.Sub = "automatic backups are off: back up now, or turn them on in Settings"
		if st.Settings.Auto {
			card.Sub = "the first automatic backup has not finished yet"
		}
	case st.LastBackup != nil && now.Sub(st.LastBackup.At) > backupOldAfter:
		card.Title = "The newest backup is " + strconv.Itoa(int(now.Sub(st.LastBackup.At)/(24*time.Hour))) + " days old"
		card.Sub = "made " + agoPhrase(st.LastBackup.At) + "; automatic backups are off"
		if st.Settings.Auto {
			card.Sub = "made " + agoPhrase(st.LastBackup.At) + "; automatic backups run " + everyWords(st.Settings.Every)
		}
	default:
		return nil
	}
	return []attnCard{card}
}

// needKnowledge is the knowledge queue: gardener proposals, what automatic
// apply applied, and memories going stale.
func (s *Service) needKnowledge(ctx context.Context, in needsInput) []attnCard {
	var out []attnCard
	// The memories a pending proposal already acts on: the stale line says
	// how many of its memories are among them, so the two lines are never
	// read as two piles of work.
	proposed := map[string]bool{}
	if in.pending > 0 {
		sub := "waiting for review"
		// The oldest pending proposal is what makes the queue feel stale, and
		// PendingProposals is newest-first, so it is the last row. A failure here
		// costs the age line, not the card.
		if props, err := store.PendingProposals(ctx, s.db(ctx), ""); err != nil {
			s.logger.Warn("console: pending proposals for the upkeep lines", "error", err)
		} else if len(props) > 0 {
			sub = "oldest " + ago(props[len(props)-1].CreatedAt) + " · merges and retirements"
			for _, p := range props {
				for _, id := range proposalMemoryIDs(p) {
					proposed[id] = true
				}
			}
		}
		out = append(out, attnCard{
			Kind: needProposals, Sev: "warn", Icon: "sprout",
			Title: plural(in.pending, "gardener proposal waiting", "gardener proposals waiting"),
			Sub:   sub, Href: "/console/gardener",
		})
	}
	for _, c := range s.autoAppliedCards(ctx) {
		c.Kind = needAutoApplied
		out = append(out, c)
	}
	if in.staleUnseen > 0 {
		// The stale memories themselves, by the same predicate and horizon:
		// the Memories library's going-stale filter (skyCuts.stale). Review
		// has a row for a quiet memory only while the gardener suggests
		// archiving it.
		out = append(out, attnCard{
			Kind: needStale, Sev: "info", Icon: "timer",
			Title: plural(in.staleUnseen, "memory going stale", "memories going stale"),
			Sub:   "not updated, not read and reached no agent in " + strconv.Itoa(in.staleDays) + "d · " + s.staleNext(ctx, in, proposed),
			Href:  memoryListHref(libQuery{Type: libTypeMemories, Sort: libDefaultSort}, memoryView{Stale: true}),
		})
	}
	return out
}

// staleNext is what the stale line says to do. Its count is the going-stale
// list's rows and stays so; when a pending gardener proposal already acts on some
// of those memories (proposed, by memory id), the line says how many, so
// they are not taken for work beyond the proposals line. A failed read
// costs that count, never the line.
func (s *Service) staleNext(ctx context.Context, in needsInput, proposed map[string]bool) string {
	const retire = "consider retiring"
	if len(proposed) == 0 {
		return retire
	}
	stale, err := store.StaleMemories(ctx, s.db(ctx), staleCutoff(in.now, in.staleDays))
	if err != nil {
		s.logger.Warn("console: stale memories for the upkeep lines", "error", err)
		return retire
	}
	n := 0
	for _, m := range stale {
		if proposed[m.ID] {
			n++
		}
	}
	switch {
	case n == 0:
		return retire
	case n == len(stale):
		return "a gardener proposal already waits for each"
	}
	return plural(n, "already has a gardener proposal", "already have a gardener proposal")
}

// ownerNext resolves where an owner's action returns when its form named a
// next: that console page, carrying the action's one-shot flash (param is
// "notice" or "error"), a flash it already carried dropped and its fragment
// kept last. A next that is absent, or that nextAddress refuses, returns
// fallback exactly as it is, so a route that adopts it answers every other
// caller as before. The task actions resolve theirs the same way (taskNext).
func ownerNext(raw, fallback, param, msg string) string {
	next, ok := nextAddress(raw)
	if !ok {
		return fallback
	}
	dest, frag, hasFrag := strings.Cut(next, "#")
	path, query, _ := strings.Cut(dest, "?")
	var kept []string
	for _, part := range strings.Split(query, "&") {
		if part == "" || strings.HasPrefix(part, "notice=") || strings.HasPrefix(part, "error=") {
			continue
		}
		kept = append(kept, part)
	}
	kept = append(kept, param+"="+url.QueryEscape(msg))
	out := path + "?" + strings.Join(kept, "&")
	if hasFrag {
		out += "#" + frag
	}
	return out
}
