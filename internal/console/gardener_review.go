package console

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/arctop/seamless/internal/gardener"
	"github.com/arctop/seamless/internal/store"
)

// Review (plan:console-next S5) is the Gardener's queue as the owner decides
// it: grouped by the reason a proposal was raised, then by project, with the
// decision on the group's head. The taxonomy (queueTaxonomy, sectionOfKind)
// stays the one table that says which decision a kind asks for; a reason is a
// second level under it, so every reason but the two that span sections
// belongs to exactly one section, and a group's bulk decision posts that
// section with the ids the group shows. ?format=json reads the taxonomy
// alone and does not move.

// reviewReason is one reason proposals wait for: the words its group's head
// counts them in, and the verb of the decision the head carries.
type reviewReason struct {
	Key string
	// Section is the taxonomy section every proposal of this reason sits in
	// ("" for the two that span sections: those are decided row by row).
	Section   string
	One, Many string
	// Verb is the group's decision in a word ("Archive"): a row's first line
	// is its subject, and the verb is the group's. All is the decision over
	// several, with their number ("Archive all %d").
	Verb string
	All  string
	Icon string
}

// The reasons that span sections.
const (
	reasonFiled  = "filed"  // filed by an agent with gardener_propose
	reasonBefore = "before" // of a kind, or asked in a way, nothing raises any more
)

// reviewReasons is the rail's order: the work record first (plans, then
// tasks), then errors and gaps, then memory cleanup, then what agents filed
// and what is left from before. A proposal whose reason is not listed falls
// to its section's own group (reviewReasonFor), so no row can leave the rail.
var reviewReasons = []reviewReason{
	{Key: "stalled-plan", Section: "plans", One: "stalled plan", Many: "stalled plans", Verb: "Settle", All: "Settle all %d", Icon: "map"},
	{Key: "empty-plan", Section: "plans", One: "empty plan", Many: "empty plans", Verb: "Retire", All: "Retire all %d", Icon: "map"},
	{Key: "shipped-plan", Section: "plans", One: "unapproved plan that shipped", Many: "unapproved plans that shipped", Verb: "Mark shipped", All: "Mark all %d shipped", Icon: "map"},
	{Key: "stranded-plan", Section: "plans", One: "plan capture beside its plan", Many: "plan captures beside their plan", Verb: "Fold", All: "Fold all %d", Icon: "map"},
	{Key: "unapproved-plan", Section: "plans", One: "plan nobody approved", Many: "plans nobody approved", Verb: "Retire", All: "Retire all %d", Icon: "map"},
	{Key: "done-task", Section: "tasks", One: "stale task that looks done", Many: "stale tasks that look done", Verb: "Mark done", All: "Mark all %d done", Icon: "list-checks"},
	{Key: "stale-task", Section: "tasks", One: "stale task", Many: "stale tasks", Verb: "Drop", All: "Drop all %d", Icon: "list-checks"},
	{Key: "tool-error", Section: "errors", One: "recurring error", Many: "recurring errors", Verb: "Open a task", All: "Open %d tasks", Icon: "triangle-alert"},
	{Key: "memory-wanted", Section: "errors", One: "search that found nothing", Many: "searches that found nothing", Verb: "Open a task", All: "Open %d tasks", Icon: "triangle-alert"},
	{Key: "unruled", Section: "errors", One: "memory mishap reports keep naming", Many: "memories mishap reports keep naming", Verb: "Add a rule", All: "Add a rule to all %d", Icon: "triangle-alert"},
	{Key: "finished-stage", Section: "cleanup", One: "finished stage", Many: "finished stages", Verb: "Archive", All: "Archive all %d", Icon: "brain"},
	{Key: "quiet", Section: "cleanup", One: "quiet", Many: "quiet", Verb: "Archive", All: "Archive all %d", Icon: "brain"},
	{Key: "never-asked", Section: "cleanup", One: "never asked for", Many: "never asked for", Verb: "Archive", All: "Archive all %d", Icon: "brain"},
	{Key: "stale-copy", Section: "cleanup", One: "stale copy", Many: "stale copies", Verb: "Archive", All: "Archive all %d", Icon: "brain"},
	{Key: "archive", Section: "cleanup", One: "other memory to archive", Many: "other memories to archive", Verb: "Archive", All: "Archive all %d", Icon: "brain"},
	{Key: "duplicate", Section: "cleanup", One: "duplicate", Many: "duplicates", Verb: "Merge", All: "Merge all %d", Icon: "brain"},
	{Key: "leaked", Section: "cleanup", One: "memory outside its fence", Many: "memories outside their fence", Verb: "Relocate", All: "Relocate all %d", Icon: "brain"},
	{Key: "stamped-copy", Section: "cleanup", One: "stamped copy to move", Many: "stamped copies to move", Verb: "Relocate", All: "Relocate all %d", Icon: "brain"},
	{Key: reasonFiled, One: "filed by an agent", Many: "filed by agents", Icon: "bot"},
	{Key: reasonBefore, One: "from before", Many: "from before", Icon: "history"},
}

// The archive reasons the passes write (reasonShapes has their sentences).
var (
	reasonStage = regexp.MustCompile(`^stage with `)
	reasonQuiet = regexp.MustCompile(`^no activity in (\d+)d$`)
	reasonDead  = regexp.MustCompile(`^dead weight: `)
)

// reviewReasonOf names the reason a card waits for (a reviewReasons key, or
// "" for a kind with no reason of its own, which its section's group takes).
//
// Who asked comes first. A proposal the owner asked for in words, and a
// digest, are of a time when a chat model read requests and wrote digests:
// nothing raises them any more, and what still waits stays appliable under
// "From before". One an agent filed (gardener_propose) says in its own words
// why, so it is a group of its own, decided row by row.
func reviewReasonOf(c proposalCard) string {
	switch {
	case c.Kind == store.ProposalDigest, c.Source == "request" && c.FiledBy == "":
		return reasonBefore
	case c.FiledBy != "":
		return reasonFiled
	}
	switch c.Kind {
	case store.ProposalSettlePlan:
		if c.SettlePlan != nil && c.SettlePlan.Empty() {
			return "empty-plan"
		}
		return "stalled-plan"
	case store.ProposalShipPlan:
		return "shipped-plan"
	case store.ProposalMergePlans:
		return "stranded-plan"
	case store.ProposalAbandonPlan:
		return "unapproved-plan"
	case store.ProposalStaleTask:
		if c.StaleTask != nil && c.StaleTask.Done() {
			return "done-task"
		}
		return "stale-task"
	case store.ProposalToolError:
		return "tool-error"
	case store.ProposalMemoryWanted:
		return "memory-wanted"
	case store.ProposalAddTrigger:
		return "unruled"
	case store.ProposalArchive:
		switch {
		case c.Basis == gardener.BasisSourceChanged:
			return "stale-copy"
		case reasonStage.MatchString(c.Reason):
			return "finished-stage"
		case reasonQuiet.MatchString(c.Reason):
			return "quiet"
		case reasonDead.MatchString(c.Reason):
			return "never-asked"
		}
		return "archive"
	case store.ProposalMerge:
		return "duplicate"
	case store.ProposalRelocate:
		if c.Basis == gardener.BasisCitedSources {
			return "stamped-copy"
		}
		return "leaked"
	case store.ProposalConsolidate, store.ProposalRekind, store.ProposalReproject, store.ProposalSplit:
		// No pass raises these: one that is neither asked for nor filed is
		// from before either way.
		return reasonBefore
	}
	return ""
}

// reviewReasonFor is the reason with this key. A key the table lacks, and the
// empty key, answer the section's own group: its label as the words, and
// plain "Apply" as its verb.
func reviewReasonFor(key, section string) reviewReason {
	for _, rr := range reviewReasons {
		if rr.Key == key {
			return rr
		}
	}
	sec, _ := taxonomySection(section)
	words := "in " + sec.Label
	return reviewReason{Key: "other-" + section, Section: section, One: words, Many: words, Verb: "Apply", All: "Apply all %d", Icon: sec.Icon}
}

// rowSubject is a Review row's first line: what the proposal is about, never
// the verb. note is the few words after it, and project where the subject
// lives, which the group lists it under.
func rowSubject(c proposalCard) (subject, note, project string) {
	switch c.Kind {
	case store.ProposalArchive:
		if c.Archive != nil {
			return c.Archive.Name, "", c.Archive.Project
		}
	case store.ProposalMerge:
		if c.Keep != nil && c.Drop != nil {
			return c.Keep.Name, "and " + c.Drop.Name, c.Keep.Project
		}
	case store.ProposalDigest:
		return c.Title, "", c.Project
	case store.ProposalConsolidate:
		return c.NewName, "from " + plural(len(c.Sources), "memory", "memories"), c.Project
	case store.ProposalReproject:
		if v := c.Reproject; v != nil {
			return v.Name, projectLabel(v.From) + " → " + projectLabel(v.To), v.To
		}
	case store.ProposalRelocate:
		if v := c.Relocate; v != nil {
			return v.Name, projectLabel(v.From) + " → " + v.To, v.To
		}
	case store.ProposalRekind:
		if v := c.Rekind; v != nil {
			return v.Name, v.From + " → " + v.To, v.Project
		}
	case store.ProposalSplit:
		if v := c.Split; v != nil {
			return v.Source, plural(len(v.Children), "child", "children"), v.Source
		}
	case store.ProposalAbandonPlan:
		if v := c.AbandonPlan; v != nil {
			return planTitleText(v.Slug, v.Title), "", v.Project
		}
	case store.ProposalShipPlan:
		if v := c.ShipPlan; v != nil {
			return planTitleText(v.Slug, v.Title), plural(v.MatchedCount, "matching commit", "matching commits"), v.Project
		}
	case store.ProposalMergePlans:
		if v := c.MergePlans; v != nil {
			return planTitleText(v.Slug, v.Title), "into " + v.IntoSlug, v.Project
		}
	case store.ProposalMemoryWanted:
		if v := c.MemoryWanted; v != nil {
			return v.SuggestedTitle, plural(v.MissCount, "miss", "misses"), v.Project
		}
	case store.ProposalToolError:
		if v := c.ToolError; v != nil {
			return v.Key, strconv.Itoa(v.ErrorCount) + "×", v.Project
		}
	case store.ProposalStaleTask:
		if v := c.StaleTask; v != nil {
			return shownTitle(v.Title), "untouched " + plural(v.IdleDays, "day", "days"), v.Project
		}
	case store.ProposalSettlePlan:
		if v := c.SettlePlan; v != nil {
			if v.Empty() {
				return planTitleText(v.Slug, v.Title), "", v.Project
			}
			return planTitleText(v.Slug, v.Title), fmt.Sprintf("%d of %d done", v.Done, v.Total), v.Project
		}
	case store.ProposalAddTrigger:
		if v := c.AddTrigger; v != nil {
			return v.Name, plural(v.ReportCount, "mishap report", "mishap reports"), v.Project
		}
	}
	return c.Label, "", ""
}

// reviewFoldOver is the size past which a group starts folded: its head and
// its decision show, and its rows open on demand.
const reviewFoldOver = 5

// reviewGroup is one group of the Review rail: the proposals that wait for
// one reason, or one split plan's batch.
type reviewGroup struct {
	// Key is the reason's key; a split plan's group is "plan-<slug>". The
	// rail's ids are made of it.
	Key string
	// Section is the taxonomy section its rows share, "" when they span
	// several (filed by agents, from before) or are a plan's batch.
	Section string
	// Words is what the head counts ("finished stages"); Label the whole
	// head ("30 finished stages").
	Words string
	Label string
	Icon  string
	// Verb is the decision the head carries, and Decision its button ("Archive
	// all 30"). Empty when the group is decided row by row.
	Verb     string
	Decision string
	// ApplyAll offers that decision: the group has a verb and every row may be
	// applied in bulk (applyAllBlock). Blocked says why it is not offered.
	ApplyAll bool
	Blocked  string
	// OwnVerbs: the rows are of several kinds, so each says its own verb.
	OwnVerbs bool
	Rows     []proposalCard
	// Plan is the split plan this group is the batch of, nil otherwise.
	Plan *planGroup
}

// Folded reports whether the group starts with its rows folded: a long one
// that does not hold the row the reader shows.
func (g reviewGroup) Folded() bool {
	if len(g.Rows) <= reviewFoldOver {
		return false
	}
	return !slices.ContainsFunc(g.Rows, func(c proposalCard) bool { return c.Selected })
}

// reviewGroups arranges the queue as the rail draws it: the sections' rows by
// reason in reviewReasons' order, each group's rows by project, then the
// split plans' batches, then what agents filed and what is left from before.
func reviewGroups(plans []planGroup, sections []queueSection) []reviewGroup {
	byKey := map[string]*reviewGroup{}
	var extra []string // section groups for reasons the table lacks, in first-seen order
	for _, sec := range sections {
		for _, c := range sec.Rows {
			rr := reviewReasonFor(reviewReasonOf(c), sec.Key)
			g := byKey[rr.Key]
			if g == nil {
				g = &reviewGroup{Key: rr.Key, Section: rr.Section, Icon: rr.Icon, Verb: rr.Verb, OwnVerbs: rr.Section == ""}
				byKey[rr.Key] = g
				if strings.HasPrefix(rr.Key, "other-") {
					extra = append(extra, rr.Key)
				}
			}
			g.Rows = append(g.Rows, c)
		}
	}
	var out []reviewGroup
	add := func(key string) {
		g := byKey[key]
		if g == nil {
			return
		}
		rr := reviewReasonFor(key, g.Section)
		slices.SortStableFunc(g.Rows, func(a, b proposalCard) int { return cmp.Compare(a.SubjectProject, b.SubjectProject) })
		blocked := 0
		for i := range g.Rows {
			g.Rows[i].ProjectHead = i == 0 || g.Rows[i].SubjectProject != g.Rows[i-1].SubjectProject
			if g.Rows[i].BulkBlock != "" {
				blocked++
				if g.Blocked == "" {
					g.Blocked = g.Rows[i].BulkBlock
				}
			}
		}
		n := len(g.Rows)
		g.Words = rr.Many
		if n == 1 {
			g.Words = rr.One
		}
		if key == "quiet" {
			g.Words = quietWords(g.Rows)
		}
		g.Label = strconv.Itoa(n) + " " + g.Words
		if key == reasonBefore {
			g.Label, g.Words = "From before", "from before"
		}
		for i := range g.Rows {
			g.Rows[i].GroupLabel = g.Label
			if g.OwnVerbs {
				// Several kinds share the group, so each row says its own verb.
				g.Rows[i].SubjectNote = g.Rows[i].RowTitle
			}
		}
		if g.Verb != "" {
			g.ApplyAll = blocked == 0
			g.Decision = g.Verb
			if n > 1 {
				g.Decision = fmt.Sprintf(rr.All, n)
			}
		}
		out = append(out, *g)
	}
	for _, rr := range reviewReasons {
		if rr.Section != "" {
			add(rr.Key)
		}
	}
	for _, key := range extra {
		add(key)
	}
	for i := range plans {
		p := &plans[i]
		g := reviewGroup{Key: "plan-" + p.Slug, Label: "Split plan: " + p.Slug, Icon: "split",
			OwnVerbs: true, Rows: slices.Clone(p.Cards), Plan: p}
		for i := range g.Rows {
			g.Rows[i].SubjectNote = g.Rows[i].RowTitle
		}
		out = append(out, g)
	}
	add(reasonFiled)
	add(reasonBefore)
	return out
}

// quietWords is the quiet group's words: "quiet for 90 days", or, where its
// rows were raised under different horizons, the shortest "or more".
func quietWords(rows []proposalCard) string {
	low, mixed := 0, false
	for _, c := range rows {
		m := reasonQuiet.FindStringSubmatch(c.Reason)
		if m == nil {
			continue
		}
		d, err := strconv.Atoi(m[1])
		if err != nil { // more digits than a number holds: no horizon to say
			continue
		}
		switch {
		case low == 0:
			low = d
		case d != low:
			mixed = true
			low = min(low, d)
		}
	}
	if low == 0 {
		return "quiet"
	}
	words := "quiet for " + plural(low, "day", "days")
	if mixed {
		words += " or more"
	}
	return words
}

// reviewOrder returns pointers to every row in rail order, into the groups
// themselves, so writing through them updates what the rail draws.
func reviewOrder(groups []reviewGroup) []*proposalCard {
	var order []*proposalCard
	for gi := range groups {
		for ri := range groups[gi].Rows {
			order = append(order, &groups[gi].Rows[ri])
		}
	}
	return order
}

// findReviewCard returns the rail row with this id, or, for an empty id, the
// first row. nil means the rail has no such row.
func findReviewCard(groups []reviewGroup, id string) *proposalCard {
	for _, c := range reviewOrder(groups) {
		if id == "" || c.ID == id {
			return c
		}
	}
	return nil
}

// maxGroupUndo bounds the proposals one Undo names: the answer carries them
// in a header (follow.go's undoHeader), and a group past it is undone from
// the decision history, row by row.
const maxGroupUndo = 200

// offerGroupUndo names, on a followed answer, the one POST that takes a whole
// group's decision back. It reports whether it did: a caller that could not
// says where each undo is instead.
func offerGroupUndo(w http.ResponseWriter, r *http.Request, ids []string) bool {
	if !followed(r) || len(ids) == 0 || len(ids) > maxGroupUndo {
		return false
	}
	offerUndo(w, r, "/console/gardener/group/undo", url.Values{"id": ids})
	return true
}

// gardenerGroupUndo takes a group's decision back: the proposals a group
// apply or a group dismiss just resolved, named one id= each, as the answer
// to that decision named them (offerGroupUndo). Each goes through the
// service's Undo, one at a time, so each inverse keeps its own precondition
// and its own event: one the world moved past since (the memory was archived
// again by hand, the task was picked up) refuses with its reason and stays
// decided, whole, while the others return to the queue. The answer says how
// many came back, how many did not, and the first reason.
func (s *Service) gardenerGroupUndo(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Gardener == nil {
		s.serverError(w, r, errNoGardener)
		return
	}
	ctx := r.Context()
	var ids []string
	seen := map[string]bool{}
	for _, raw := range r.PostForm["id"] {
		if id := strings.TrimSpace(raw); id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		s.badRequest(w, r, "name each proposal to restore with id=<proposal id>")
		return
	}
	if len(ids) > maxGroupUndo {
		s.badRequest(w, r, fmt.Sprintf("one Undo restores at most %d proposals: undo the rest from the decision history", maxGroupUndo))
		return
	}
	// Every id is read through the request's handle first, as a single undo's
	// is (proposalReachable): one this console cannot read refuses the batch
	// before anything is restored.
	for _, id := range ids {
		_, found, err := store.ProposalByID(ctx, s.db(ctx), id)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if !found {
			s.notFound(w, r, "No proposal with id "+id+".")
			return
		}
	}
	restored, kept, firstErr := 0, 0, ""
	decide := deciding(r)
	// Last applied, first undone: a later one of the batch may stand on what
	// an earlier one changed.
	for _, id := range slices.Backward(ids) {
		if err := s.cfg.Gardener.Undo(decide, id); err != nil {
			s.logger.Warn("console: gardener group undo", "id", id, "error", err)
			kept++
			if firstErr == "" {
				firstErr = err.Error()
			}
			continue
		}
		restored++
	}
	if kept > 0 {
		stays := strconv.Itoa(kept) + " stay"
		if kept == 1 {
			stays = "1 stays"
		}
		gardenerRedirect(w, r, "", "error", fmt.Sprintf("Restored %d of %d to the queue. %s decided: %s",
			restored, len(ids), stays, firstErr))
		return
	}
	gardenerRedirect(w, r, "", "notice", fmt.Sprintf("Restored %s to the queue.", plural(restored, "proposal", "proposals")))
}
