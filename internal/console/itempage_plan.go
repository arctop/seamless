package console

// A plan's own page (plan:console-ux-pass UX 32): /console/plans/{slug}?project=
// in the reading frame a memory, a note and a task open in (itempage.go,
// templates/item_shared.html), so the four read alike. The model is
// planDetailIn's, unchanged: its JSON is what `seam plan show` reads, and the
// ?peek=1, ?reader=1 and ?steps=1 fragments answer from it as before. This
// file only places it in the frame:
//
//   - the way back: the Plans board scoped to the plan's project;
//   - where it lives: project, then Plans;
//   - the title row: the narrative's title (the slug without a note) with
//     copy and the star, then plan:<slug> with copy, the status in words, and
//     Approve while a capture awaits it;
//   - the facts: where it came from, its pace, model tokens as the plan card
//     shows them, updated;
//   - the body column: where the plan stands, its steps in dependency order,
//     then the narrative;
//   - the context column: the narrative note and the attached notes.
//
// A plan has no place in a list (the board groups by state, which only the
// whole board knows), so the frame draws no previous or next. Every read is
// planDetailIn's or projectCrumb's, through the request's handle (s.db).
// templates/plans.html fills the frame's blocks.

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/arctop/seamless/internal/store"
)

// planItemPage is a plan's own page: the frame every kind shares (itemPage,
// whose fields the frame reads promoted) and the plan's own view.
type planItemPage struct {
	itemPage
	Plan *planDetailData
	// StateText says, for a plan with no status of its own (a composed
	// plan), the state the board groups it under, with StateTone its tone;
	// a capture says its own status, as its card does. A stalled plan says
	// so with its stalled mark instead, and one under Ready of which no step
	// can start reads waiting: its head says on whom.
	StateText, StateTone string
	// Proposals are the plan's proposed steps with their approval
	// (proposals.go), nil when none waits.
	Proposals *proposalsPanel
}

// planStateWords names a board state for a plan's title row: its group,
// in the words a sentence uses, and a tone. Stalled has none: the stalled
// mark ("stalled 9d") says it with how long.
func planStateWords(state string) (text, tone string) {
	switch state {
	case planStateNeeds:
		return "needs you", "warn"
	case planStateInProgress:
		return "in progress", "accent"
	case planStateReady:
		return "ready", ""
	case planStateShipped:
		return "shipped", "ok"
	}
	return "", ""
}

// planTitleText is a plan's title as the console shows it (shownTitle), in
// plain text: a title that opens by saying it is a plan, or with the plan's
// own slug ("PLAN: storage-move: move the volumes"), starts at what the plan
// is for. The place says plan, and the slug stands beside the title. The
// stored title is untouched.
func planTitleText(slug, title string) string {
	shown := shownTitle(title)
	out := shown
	for _, lead := range []string{"plan", slug} {
		if lead == "" || len(out) <= len(lead) || !strings.EqualFold(out[:len(lead)], lead) {
			continue
		}
		rest, led := strings.CutPrefix(out[len(lead):], ":")
		if rest = strings.TrimSpace(rest); led && rest != "" {
			out = rest
		}
	}
	if out == shown || out == slug {
		return out
	}
	return whySentence(out)
}

// planBackLabel is the way back to a plan's project's plans.
func planBackLabel(project string) string {
	if project == "" {
		return "Plans in the global scope"
	}
	return project + "’s plans"
}

// planPage answers a plan's own URL in HTML: d (planDetailIn's) in the
// item frame.
func (s *Service) planPage(w http.ResponseWriter, r *http.Request, d planDetailData) {
	ctx := r.Context()
	project := d.Row.Project
	board := "/console/plans?project=" + url.QueryEscape(planProjectParam(project))
	page := &planItemPage{
		itemPage: itemPage{
			Kind: "plan", ID: d.Row.Slug, Title: planTitleText(d.Row.Slug, d.Row.Title), Lead: d.Lead,
			Back:   frameLink{Label: planBackLabel(project), Href: board},
			Crumbs: []frameLink{s.projectCrumb(ctx, project, board, "global"), {Label: "Plans", Href: board}},
		},
		Plan: &d,
	}
	// A plan stars through its narrative note: without one there is nothing
	// to star, and the frame draws no star (an itemStar with no Action).
	if d.Card.HasNote {
		page.Star = itemStar{Action: d.Card.StarAction(), Next: d.Return, On: d.Card.Favorite, Noun: "plan"}
	}
	if d.Card.StatusText == "" {
		page.StateText, page.StateTone = planStateWords(d.Card.State)
		if d.Card.State == planStateReady && !d.Card.NoteOnly && d.Card.Claimable == 0 {
			page.StateText = "waiting"
		}
	}
	proposed, err := store.ProposedTasksForPlan(ctx, s.db(ctx), project, d.Row.Slug)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if page.Proposals, err = s.proposalsPanelFor(r, proposed, planHref(project, d.Row.Slug)+"#proposals"); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, "plans", pageData{Title: "Plan " + d.Row.Title, Active: "plans", Data: plansData{Item: page, Return: d.Return}})
}
