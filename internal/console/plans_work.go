package console

// The lenses of the Plans board, and the address of a plan on it. What waits
// on the owner is answered on Home: neither Plans, Tasks nor a project's
// Plans & tasks tab keeps a second list of it. A plan's card says how many
// things wait and names them (plan_shared.html's plan-now); the Tasks list
// has them as its first group.

import "net/url"

// The board's lenses: the plans still open, and the ones that shipped.
const (
	workLensPlans   = "plans"
	workLensShipped = "shipped"
)

// workLensParam is the query parameter that names the Shipped lens on Plans.
const workLensParam = "lens"

// planLineHref is an open plan on the Plans board, at its card: the board
// with the plan's project as its scope, which opens the card the address
// names (page-plan-steps.js). A plan whose every step closed has no card
// there.
func planLineHref(project, slug string) string {
	return "/console/plans?project=" + url.QueryEscape(planProjectParam(project)) + "#" + planAnchor(project, slug)
}
