package console

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/screening"
	"github.com/arctop/seamless/internal/store"
)

// The health ledger (plan:console-next S6) is the head of Review: why the
// knowledge is not doing its job, as causes. Each is a count and one
// decision, said once. It replaces the Retrieval screen and reach as a
// headline: a cause can be decided, a percentage judged against a fixed
// target could not.
//
// One source a cause. Finished, quiet and duplicates are what the gardener's
// passes propose, counted from the pending proposals by the reason Review
// groups them under (reviewReasonOf), so a count is its group's length. The
// queue draws such a cause: its group's head is the count and the decision,
// in the group's own form, and the ledger does not say it a second time. It
// lists one only while the queue does not show its group whole (a filter),
// as a link to the group. Passed over, asked for and missing, named in
// mishaps and waiting are read by internal/store/ledger_causes.go, one
// windowed statement each, and are the ledger's own.
//
// The whole head is four statements (ledgerFor) beside the queue's own read,
// whatever the number of memories. What is dearer is read when it is asked
// for: a cause's rows (?cause=), and Retrieval's charts (?charts=1).

const (
	// ledgerRowsShown bounds the rows one cause opens.
	ledgerRowsShown = 100
	// ledgerQueryRunes bounds the words of a search as they are shown: they
	// are data an agent wrote.
	ledgerQueryRunes = 160
)

// The causes, by key: the ?cause= values and the rows' ids.
const (
	causeFinished = "finished"
	causeQuiet    = "quiet"
	causePassed   = "passed-over"
	causeDup      = "duplicates"
	causeAsked    = "asked"
	causeMishaps  = "mishaps"
	causeWaiting  = "waiting"
)

// ledgerCause is one cause of the ledger.
type ledgerCause struct {
	Key, Label string
	Count      int
	// Words is what the count counts, after it.
	Words string
	// Promised: constraints or stages are among them, which briefings
	// promise, so the cause leads and is marked.
	Promised bool
	// Href opens the rows the count counts, and Decision is the link's words.
	// Both are empty for a cause with nothing to do (waiting).
	Href, Decision string
}

// ledgerView is the head of Review.
type ledgerView struct {
	// Lead is the first line, in words.
	Lead string
	// Causes are the causes the ledger draws: its own, and a proposed one
	// whose group the queue does not show whole.
	Causes []ledgerCause
	// Unchecked says which causes no pass looks for, and why ("no
	// embeddings"): not checked is not zero. Empty when every cause is
	// checked. A cause at zero is not listed at all.
	Unchecked string
	// Reach is the one small figure beside the lead: of the memories a
	// session started in the last Days days could have received, how many ever
	// reached an agent. HasReach is false when no session started; the lead
	// then says how many ever reached one, and otherwise leaves that to this.
	HasReach                  bool
	ReachRate, Reached, Could int
	Days                      int
	// Open is the rows of the cause the address asks for, nil otherwise.
	Open *ledgerRows
	// Charts is Retrieval's charts, read only when the fold is open. The
	// template offers the fold at Advanced, as the screen it replaced was (a
	// registered surface, screens.go).
	Charts *retrievalData
}

// ledgerRows is the rows one cause counts.
type ledgerRows struct {
	Cause, Title, Gloss string
	Memories            []ledgerMemRow
	Asked               []ledgerAskedRow
	// More is how many the cause counts past the rows shown.
	More int
}

type ledgerMemRow struct {
	ID, Name, Kind, Project string
	Note                    string
	Promised                bool
}

type ledgerAskedRow struct {
	Project string
	// Query is the search's words, bounded and with secrets blanked.
	Query           string
	Times, Sessions int
	Last            time.Time
	// Prompt is "Copy for your agent": it asks for the memory to be written.
	Prompt string
}

// ledgerQuery bounds a search's words and blanks what looks like a secret.
func ledgerQuery(q string) string {
	q = screening.RedactSecrets(strings.Join(strings.Fields(q), " "))
	if utf8.RuneCountInString(q) > ledgerQueryRunes {
		q = string([]rune(q)[:ledgerQueryRunes]) + "…"
	}
	return q
}

// askedPrompt is the prompt that asks an agent to write the missing memory.
func askedPrompt(project, query string, times int) string {
	where := "with no project"
	if project != "" {
		where = "in project " + project
	}
	return fmt.Sprintf("Agents %s searched Seamless for %q %s and found nothing. "+
		"Find out what they needed. If it is durable knowledge, write it with memory_write %s, "+
		"with a description that uses the words they searched for, so the next search finds it. "+
		"If a memory already answers it under other words, add those words to its description. "+
		"If it is not worth a memory, say why.",
		where, query, plural(times, "time", "times"), where)
}

// dedupNotChecked is why no pass looks for duplicates, "" when one does.
func (s *Service) dedupNotChecked() string {
	if s.cfg.Gardener == nil {
		return "no gardener"
	}
	st := s.cfg.Gardener.Status()
	if !st.Proposing {
		return "suggestions are off"
	}
	skips := st.Skips
	if st.Last != nil {
		skips = st.Last.Result.Skipped
	}
	for _, sk := range skips {
		if sk.Pass == gardener.PassDedup {
			return sk.Reason
		}
	}
	return ""
}

// ledgerCounts is the pending proposals by the reason Review groups them
// under, and how many of them archive a memory.
func ledgerCounts(all []proposalCard) (byReason map[string]int, canGo int) {
	byReason = map[string]int{}
	for _, c := range all {
		byReason[reviewReasonOf(c)]++
		if c.Kind == store.ProposalArchive {
			canGo++
		}
	}
	return byReason, canGo
}

// ledgerFor builds the head of Review for this request: four statements
// (the tally, the searches, the prompts, the mishap names) after the three
// that say which sessions get whose memories (memoryFlows), and one more for
// the rows of passed over when the address opens them. all is the queue,
// unfiltered; groups is the rail as drawn, which says the causes its groups hold.
// A failed read costs its cause, with a warning, never the page.
func (s *Service) ledgerFor(r *http.Request, all []proposalCard, groups []reviewGroup) *ledgerView {
	ctx := r.Context()
	now := time.Now()
	days := s.staleDays()
	since := staleCutoff(now, days)
	v := &ledgerView{Days: days}

	var tally store.LedgerTally
	flows, err := s.memoryFlows(ctx)
	if err == nil {
		tally, err = store.MemoryLedger(ctx, s.db(ctx), since, flows)
	}
	if err != nil {
		s.logger.Warn("console: ledger tally", "error", err)
	}
	asked, askedTotal, askedCalls, err := s.askedAndMissing(ctx, now)
	if err != nil {
		s.logger.Warn("console: ledger searches that found nothing", "error", err)
	}
	prompts, err := remember(ctx, s, "prompt misses", func(ctx context.Context, db *sql.DB) (int, error) {
		return store.PromptMissesSince(ctx, db, now.Add(-store.AskedWindow))
	})
	if err != nil {
		s.logger.Warn("console: ledger prompts that matched nothing", "error", err)
	}
	named, namedTotal, err := store.MemoriesNamedInMishaps(ctx, s.db(ctx), now.Add(-store.MishapNamedWindow), ledgerRowsShown)
	if err != nil {
		s.logger.Warn("console: ledger memories named in mishaps", "error", err)
	}
	byReason, canGo := ledgerCounts(all)

	// How many reached an agent is said once. Where a session started in the
	// window it is the reach figure, which has its denominator (the memories
	// such a session could have received); the lead then leaves it out.
	// Without one there is no reach, and the lead says how many ever did.
	if tally.Could > 0 {
		v.HasReach, v.Could, v.Reached, v.ReachRate = true, tally.Could, tally.CouldReached, percent(tally.CouldReached, tally.Could)
		v.Lead = fmt.Sprintf("%s. %s can go.", pluralDigits(tally.Active, "memory", "memories"), groupDigits(canGo))
	} else {
		v.Lead = fmt.Sprintf("%s. %s %s reached an agent. %s can go.",
			pluralDigits(tally.Active, "memory", "memories"),
			groupDigits(tally.Reached), pluralVerb(tally.Reached, "has", "have"), groupDigits(canGo))
	}
	if tally.Active == 0 {
		v.Lead = "No memories yet."
	}

	// inQueue: the rail shows this reason's group whole, so its head is the
	// cause's count and decision.
	inQueue := func(reason string) bool {
		return slices.ContainsFunc(groups, func(g reviewGroup) bool {
			return g.Key == reason && len(g.Rows) == byReason[reason]
		})
	}
	// proposed adds a cause the passes propose, unless the queue draws it. A
	// group the queue does not show whole (a filter hides it) is a link to it.
	proposed := func(key, label, reason, one, many, review string) {
		n := byReason[reason]
		if n == 0 || inQueue(reason) {
			return
		}
		c := ledgerCause{Key: key, Label: label, Count: n, Words: many, Href: "/console/gardener#rg-" + reason, Decision: review}
		if n == 1 {
			c.Words = one
		}
		v.Causes = append(v.Causes, c)
	}
	// Nothing proposed is "not checked", never zero, while no pass looks:
	// duplicates without embeddings, and all three with suggestions off. What
	// an earlier pass proposed still waits in the queue, and is still decided.
	if why := s.dedupNotChecked(); why != "" {
		unchecked := []string{"duplicates"}
		if s.cfg.Gardener == nil || !s.cfg.Gardener.Status().Proposing {
			unchecked = []string{"finished", "quiet", "duplicates"}
		}
		v.Unchecked = "Not checked: " + approval.JoinAnd(unchecked) + " (" + why + ")."
	}

	passed := ledgerCause{Key: causePassed, Label: "Passed over", Count: tally.PassedOver,
		Promised: tally.PassedPromised > 0, Href: ledgerCauseHref(causePassed), Decision: "See why"}
	switch {
	case tally.PassedPromised > 0 && tally.PassedPromised == tally.PassedOver:
		passed.Words = pluralVerb(tally.PassedOver, "constraint or stage", "constraints and stages") +
			" never reached an agent, though sessions that should have had " + pluralVerb(tally.PassedOver, "it", "them") + " started since. Briefings promise those"
	case tally.PassedPromised > 0:
		passed.Words = fmt.Sprintf("never reached an agent, though sessions that could have had them started since. %s, which briefings promise",
			pluralBe(tally.PassedPromised, "constraint or stage", "constraints or stages"))
	default:
		passed.Words = "never reached an agent, though sessions that could have had " + pluralVerb(tally.PassedOver, "it", "them") + " started since " + pluralVerb(tally.PassedOver, "it was", "they were") + " written"
	}

	askedCause := ledgerCause{Key: causeAsked, Label: "Asked for and missing", Count: askedTotal,
		Href: ledgerCauseHref(causeAsked), Decision: "List them",
		Words: pluralVerb(askedTotal, "search", "searches") + " by agents found nothing in the last " +
			plural(int(store.AskedWindow.Hours()/24), "day", "days") + " (" + pluralDigits(askedCalls, "call", "calls") + ")"}
	if askedTotal == 1 {
		askedCause.Decision = "Show it"
	}
	switch {
	case askedTotal == 0 && prompts > 0:
		// Prompts alone: a number with nothing to open here, because a prompt
		// is no search for a memory. Interactions has them, words and all.
		askedCause.Count, askedCause.Href, askedCause.Decision = prompts, "", ""
		askedCause.Words = pluralVerb(prompts, "prompt", "prompts") + " matched no memory in the last " +
			plural(int(store.AskedWindow.Hours()/24), "day", "days") + ". They are not listed here: Interactions shows each one. No search by an agent found nothing"
	case prompts > 0:
		askedCause.Words += "; " + pluralDigits(prompts, "prompt", "prompts") + " matched no memory"
	}

	mishaps := ledgerCause{Key: causeMishaps, Label: "Named in mishaps", Count: namedTotal,
		Href: ledgerCauseHref(causeMishaps), Decision: "Review",
		Words: pluralVerb(namedTotal, "memory", "memories") + " named by mishap reports in the last " +
			plural(int(store.MishapNamedWindow.Hours()/24), "day", "days") + ": it was there, and the mishap happened anyway"}

	// A cause at zero is not drawn: what is absent is at zero, since what is
	// not checked says so. A promised memory passed over leads: it is the one
	// fault among them.
	add := func(c ledgerCause) {
		if c.Count > 0 {
			v.Causes = append(v.Causes, c)
		}
	}
	if passed.Promised {
		add(passed)
	}
	proposed(causeFinished, "Finished", "finished-stage",
		"stage the Gardener suggests archiving: done, or with no status",
		"stages the Gardener suggests archiving: done, or with no status", "Review")
	proposed(causeQuiet, "Quiet", "quiet",
		"memory the Gardener suggests archiving: not updated, not read, and it reached no agent",
		"memories the Gardener suggests archiving: not updated, not read, and they reached no agent", "Review")
	if !passed.Promised {
		add(passed)
	}
	proposed(causeDup, "Duplicates", "duplicate",
		"pair the Gardener suggests merging: they say the same thing",
		"pairs the Gardener suggests merging: they say the same thing", "Compare")
	add(askedCause)
	add(mishaps)
	add(ledgerCause{Key: causeWaiting, Label: "Waiting", Count: tally.Waiting,
		Words: pluralVerb(tally.Waiting, "memory", "memories") + " never reached an agent, and no session that could have had " +
			pluralVerb(tally.Waiting, "it", "them") + " has started since " + pluralVerb(tally.Waiting, "it was", "they were") + " written. Nothing to do"})

	switch r.URL.Query().Get("cause") {
	case causePassed:
		v.Open = s.passedOverRows(ctx, since, flows, tally.PassedOver, days)
	case causeAsked:
		v.Open = askedRows(asked, askedTotal)
	case causeMishaps:
		v.Open = mishapRows(named, namedTotal)
	}
	return v
}

// ledgerOpens are the causes whose rows ?cause= opens under the ledger.
var ledgerOpens = []string{causePassed, causeAsked, causeMishaps}

// parseLedgerOpens validates what the address opens of the ledger, as
// parseGardenerFilters does its filters: an unknown value is refused with the
// valid ones, never a page that opens nothing.
func parseLedgerOpens(q url.Values) error {
	if c := q.Get("cause"); c != "" && !slices.Contains(ledgerOpens, c) {
		return fmt.Errorf("invalid cause %q: valid values are %s (or omit)", c, strings.Join(ledgerOpens, ", "))
	}
	if c := q.Get("charts"); c != "" && c != "1" {
		return fmt.Errorf("invalid charts %q: valid values are 1 (or omit)", c)
	}
	return nil
}

// ledgerQS adds to the rail's suffix (gardenerQS) what the address opens of
// the ledger: a cause's rows, the charts' fold and its window. The address
// the client pins for the open proposal and every row's link carry the
// suffix, so reading a proposal, and the page's live refresh, keep them open.
func ledgerQS(qs string, r *http.Request) string {
	v, err := url.ParseQuery(strings.TrimPrefix(qs, "?"))
	if err != nil {
		return qs
	}
	q := r.URL.Query()
	if c := q.Get("cause"); slices.Contains(ledgerOpens, c) {
		v.Set("cause", c)
	}
	if q.Get("charts") == "1" {
		v.Set("charts", "1")
		if w := q.Get("w"); w != "" {
			v.Set("w", store.ResolveRetrievalWindow(w, time.Now()).Key)
		}
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// ledgerCauseHref opens a cause's rows under the ledger.
func ledgerCauseHref(cause string) string {
	return "/console/gardener?" + url.Values{"cause": {cause}}.Encode() + "#lg-rows"
}

// pluralDigits is plural with the number's thousands grouped ("3,429 calls").
func pluralDigits(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return groupDigits(n) + " " + many
}

// pluralBe is "1 is a constraint or stage", "3 are constraints or stages".
func pluralBe(n int, one, many string) string {
	if n == 1 {
		return "1 is a " + one
	}
	return strconv.Itoa(n) + " are " + many
}

// passedOverRows reads the rows of passed over: the one statement of the
// ledger that runs only when its row opens.
func (s *Service) passedOverRows(ctx context.Context, since time.Time, flows store.MemoryFlows, total, days int) *ledgerRows {
	rows := &ledgerRows{Cause: causePassed, Title: "Passed over",
		Gloss: "Each never reached an agent, though a session that could have had it started since it was written, in the last " +
			plural(days, "day", "days") + ". That is a session in its project, or in one that inherits its memories. A constraint or a stage should have been in that session's briefing: check its project and its kind. " +
			"Another kind reaches an agent when a prompt or a search matches it: check that its description says what it is about."}
	mems, err := store.PassedOverMemories(ctx, s.db(ctx), since, flows, ledgerRowsShown)
	if err != nil {
		s.logger.Warn("console: ledger passed-over rows", "error", err)
		return rows
	}
	for _, m := range mems {
		rows.Memories = append(rows.Memories, ledgerMemRow{ID: m.ID, Name: m.Name, Kind: m.Kind, Project: m.Project, Promised: m.Promised,
			Note: plural(m.Sessions, "session", "sessions") + " could have had it"})
	}
	rows.More = max(total-len(rows.Memories), 0)
	return rows
}

func askedRows(asked []store.AskedMissing, total int) *ledgerRows {
	rows := &ledgerRows{Cause: causeAsked, Title: "Asked for and missing",
		Gloss: "What agents searched for and did not find. Copy a row for an agent that knows the answer, and it writes the memory."}
	for _, a := range asked {
		q := ledgerQuery(a.Query)
		rows.Asked = append(rows.Asked, ledgerAskedRow{Project: a.Project, Query: q, Times: a.Times, Sessions: a.Sessions,
			Last: a.Last, Prompt: askedPrompt(a.Project, q, a.Times)})
	}
	rows.More = max(total-len(rows.Asked), 0)
	return rows
}

func mishapRows(named []store.MishapNamedMemory, total int) *ledgerRows {
	rows := &ledgerRows{Cause: causeMishaps, Title: "Named in mishaps",
		Gloss: "A mishap report named each of these: the memory was there, and it did not prevent the mishap. Read it against the reports, then sharpen it or give it a tool-time rule."}
	for _, m := range named {
		rows.Memories = append(rows.Memories, ledgerMemRow{ID: m.ID, Name: m.Name, Kind: m.Kind, Project: m.Project,
			Note: plural(m.Reports, "report", "reports") + ", the last " + agoPhrase(m.Last)})
	}
	rows.More = max(total-len(rows.Memories), 0)
	return rows
}

// askedAndMissing is the searches that found nothing lately: the first of
// them, how many there are, and how often they were asked.
func (s *Service) askedAndMissing(ctx context.Context, now time.Time) ([]store.AskedMissing, int, int, error) {
	type answer struct {
		list         []store.AskedMissing
		total, calls int
	}
	a, err := remember(ctx, s, "asked and missing", func(ctx context.Context, db *sql.DB) (a answer, err error) {
		a.list, a.total, a.calls, err = store.AskedAndMissing(ctx, db, now.Add(-store.AskedWindow), ledgerRowsShown)
		return a, err
	})
	return a.list, a.total, a.calls, err
}
