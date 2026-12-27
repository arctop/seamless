package console

// Optional-feature gating for the console.
//
// The registry (internal/features) is the single source of truth for what an
// optional feature owns; this file is the console's half of it: resolving the
// effective state per request, gating the feature's routes, hiding its surfaces,
// and rendering the friendly page a gated route answers with.
//
// Two deliberate choices live here:
//
//   - Resolution is LIVE, not frozen at construction. The Settings save writes a
//     settings row, and the very next render must reflect it -- that is what
//     makes the nav entries appear and disappear on the existing form-POST morph
//     with no reload.
//   - Resolution is FAILURE-SOFT. A corrupt override row must never take the
//     console down: it logs and falls back to the file/env base, which is the
//     conservative answer (an optional feature stays as configured rather than
//     flipping on because a row failed to parse).
//
// A disabled route is NOT a 404. The console is owner-only, so the honest answer
// to "you asked for a screen you switched off" is to say so and offer the switch
// back -- see gate/featureOff below.

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// featuresConfig resolves the optional-feature config for this request -- the
// file/env base with the stored override row layered over it -- and reports
// whether such a row is in force (what the Settings reset button and precedence
// breadcrumb key off).
//
// It returns no error on purpose: failure-soft is the contract, so the decision
// is made once, here, rather than at every call site. A failed read (a corrupt
// row among them) is logged and keeps the request handle's last good override
// (store.LiveFeaturesConfig), so a page does not drop a feature the owner
// turned on here; with nothing read yet, the base config.
func (s *Service) featuresConfig(ctx context.Context) (config.Features, bool) {
	cfg, overridden, err := store.LiveFeaturesConfig(ctx, s.db(ctx), s.cfg.Features)
	if err != nil {
		s.logger.Warn("console: features override unreadable", "error", err)
	}
	return cfg, overridden
}

// effectiveFeatures is featuresConfig for the gates and the surface guards,
// which only need the resolved state.
func (s *Service) effectiveFeatures(ctx context.Context) config.Features {
	cfg, _ := s.featuresConfig(ctx)
	return cfg
}

// gate wraps a handler so it runs only while its feature is on. Composed into
// the route helpers in Register, so a gated route keeps the same security
// headers, auth, and form handling as every other route.
func (s *Service) gate(key features.Key, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if features.Enabled(s.effectiveFeatures(r.Context()), key) {
			next(w, r)
			return
		}
		s.featureOff(w, r, key)
	}
}

// featureOffData is the payload for the "this feature is off" page.
type featureOffData struct {
	Key   string `json:"feature"`
	Label string `json:"label"`
	Blurb string `json:"blurb,omitempty"`
	// Error is the same message the JSON branch returns, so a caller reading
	// either shape sees one sentence.
	Error string `json:"error"`
	// SettingsHref is where the owner turns the feature back on.
	SettingsHref string `json:"settingsHref"`
	// Kept is what the feature still holds ("12 trials kept"), "" when nothing (featureOffKept).
	Kept string `json:"kept,omitempty"`
}

// featureOffMessage is the one sentence every disabled surface says, in the
// JSON body and on the page.
func featureOffMessage(key features.Key) string {
	return fmt.Sprintf("the %s feature is disabled", key)
}

// featureOff answers a request for a screen whose feature is switched off.
//
// A JSON caller (the seam CLI) gets 403 with the house {"error": ...} shape. A
// browser gets 200 and a short explanation: this is not an error, it is the
// console telling its only user what they already decided, plus the data
// reassurance and a link back to the switch. A ?peek=1 fetch gets a
// fragment-shaped notice instead, because the pane injects the response body
// verbatim and a layout-wrapped page there would nest the whole console.
func (s *Service) featureOff(w http.ResponseWriter, r *http.Request, key features.Key) {
	msg := featureOffMessage(key)
	if wantsJSON(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": msg})
		return
	}
	f, ok := features.Get(key)
	label := string(key)
	blurb := ""
	if ok {
		label, blurb = f.Label, f.Blurb
	}
	if r.URL.Query().Get("peek") == "1" {
		e := featureOffEmpty(string(key), label, "/console/settings?s=features", s.featureOffKept(r.Context(), key))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w,
			`<article class="peek-entity" data-feature-off="%s"><div class="peek-head"><span class="badge">off</span></div>`+
				`<h2 class="peek-title">%s</h2><p class="peek-desc">%s</p>`+
				`<p class="peek-note"><a href="%s">%s</a></p></article>`,
			template.HTMLEscapeString(string(key)), template.HTMLEscapeString(e.What), template.HTMLEscapeString(e.How),
			template.HTMLEscapeString(e.Link.Href), template.HTMLEscapeString(e.Link.Label))
		return
	}
	s.render(w, r, "feature_off", pageData{
		Title:  label,
		Active: "settings",
		Data: featureOffData{
			Key: string(key), Label: label, Blurb: blurb, Error: msg,
			SettingsHref: "/console/settings?s=features",
			Kept:         s.featureOffKept(r.Context(), key),
		},
	})
}

// ---------------------------------------------------------------------------
// Settings rows
// ---------------------------------------------------------------------------

// featureCard is one optional feature as the Settings section renders it (one
// row: its icon, name, hint, data-kept chip, line and switch) -- and, by the
// same struct, as `GET /console/settings?format=json` exposes it. Key and
// Enabled are the machine-readable contract (`seam doctor` computes the expected
// tool count from Tools and Enabled); the rest is owner-facing copy.
type featureCard struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Blurb   string   `json:"blurb"`
	Enabled bool     `json:"enabled"`
	Default bool     `json:"default"`
	Tools   []string `json:"tools"`
	// Field is the form field name the toggle submits under.
	Field string `json:"field"`
	// Line is the registry's one short sentence, the row's description.
	Line string `json:"line"`
	// WhenOff spells out what switching this off hides, generated from the
	// registry rather than transcribed, so it cannot drift from what the gates
	// actually do.
	WhenOff string `json:"whenOff"`
	// WhenOffPlain is WhenOff without the agent tool names, for the Basic
	// Settings page: the same promise in words a non-technical owner can use.
	WhenOffPlain string `json:"-"`
	// DataKept is the live reassurance line ("Data kept: 12 trials across 3
	// labs"), empty when the console has no count to offer for this feature.
	DataKept string `json:"dataKept,omitempty"`
	// Kept is DataKept as the row's chip ("12 trials kept", "1 write held"),
	// empty while the feature holds no data.
	Kept string `json:"-"`
	// Icon is the row's glyph (featureIcons).
	Icon string `json:"-"`
	// Hint is the row's (i) hint at Standard and above: what the feature is
	// (Blurb), what turning it off hides (WhenOff) and, while it holds data,
	// what stays (DataKept). HintPlain is the same at Basic, with WhenOffPlain.
	Hint      string `json:"-"`
	HintPlain string `json:"-"`
	// Prompt is the row's prompt for an agent, when the feature has a part
	// its switch cannot change on its own (toolRulesPrompt: Claude Code's
	// hook); nil on every other row. SwitchNote is such a row's sentence in
	// the toast its switch's save shows, pointing at the prompt.
	Prompt     *featurePrompt `json:"-"`
	SwitchNote string         `json:"-"`
	// Needs is why the feature does nothing on this daemon yet: a feature that
	// needs peer_auth, on a daemon without it, in the Privacy screen's name for
	// it (needsOwnAccount). NeedsHref is the guide that sets it up, which the
	// row links. Both are empty on every other row.
	Needs     string `json:"needs,omitempty"`
	NeedsHref string `json:"needsHref,omitempty"`
	// Screens are the feature's own screens this request's sidebar offers
	// (withFeatureScreens): the row's way to them, so a feature just turned
	// on is one click from where it lives. Empty for a feature with no screen
	// (tool-time rules) and for one whose screens are hidden.
	Screens []featureScreen `json:"-"`
}

// featureScreen is one link from a feature's Settings row to a screen it owns.
type featureScreen struct {
	Label string
	Href  string
}

// withFeatureScreens gives each row the screens of its feature that offered
// holds, in sidebar order. offered is the request's own list (offeredScreens),
// so a row never links a screen the sidebar hides: one of a feature that is
// off, or of a level that does not show it. A screen that outlives its switch
// (Held for restricted accounts' proposals) stays linked from its row, as it
// stays in the sidebar. Families, a Settings section, is added by
// withFeatureSections.
func withFeatureScreens(cards []featureCard, offered []screen) []featureCard {
	for i, c := range cards {
		for _, sc := range offered {
			if sc.NavRow && sc.Feature != "" && string(sc.Feature) == c.Key {
				cards[i].Screens = append(cards[i].Screens, featureScreen{Label: sc.Label, Href: sc.Href})
			}
		}
	}
	return cards
}

// featureIcons are the rows' glyphs, by feature. A feature missing here gets
// featureIconDefault; a guard test keeps every registered feature in the map
// and every glyph in lucidePaths.
var featureIcons = map[features.Key]string{
	features.Research:  "flask-conical",
	features.Screening: "shield",
	features.RepoLocks: "git-branch",
	features.Diary:     "book-open",

	// Tool-time rules: patterns over the commands agents run.
	features.ToolRules: "terminal",

	// The message board: sessions linked by their messages.
	features.MessageBoard: "share-2",

	// Family fences: a family of projects isolated as one unit.
	features.FamilyFences: "folder-tree",

	// Warrants: requests the owner signs.
	features.Warrants: "shield-check",
}

// featureIconDefault is the Features section's own glyph.
const featureIconDefault = "toggle-right"

// featureIcon is a feature's row glyph.
func featureIcon(key features.Key) string {
	if name, ok := featureIcons[key]; ok {
		return name
	}
	return featureIconDefault
}

// featureFieldPrefix namespaces the toggle form fields, so the features form's
// inputs can never collide with another Settings form's field names.
const featureFieldPrefix = "feature_"

// featureField is the form field name for a feature's toggle.
func featureField(key features.Key) string { return featureFieldPrefix + string(key) }

// featureWhenOff generates the "what disappears" line from registry metadata:
// the in-page surfaces (Surfaces, verbatim), the screens (NavIDs), the search
// scope (a NavID that is also a search scope), and the agent tools by name.
// Everything it names is something a gate in this package or in internal/mcp
// actually enforces.
func featureWhenOff(f features.Feature) string {
	return featureHides(f, true, false)
}

// heldScreenNav is the Held screen's nav id: the one screen a feature's switch
// does not always take away (heldModeFor).
const heldScreenNav = "held"

// heldScreeningParts names what the Held screen loses while screening is off
// but restricted accounts keep it for their proposals (heldProposals): every
// part held_proposals.go leaves behind the feature.
const heldScreeningParts = "the Held writes screen's screening parts (lockdown, the corpus review, drift, session marks, " +
	"and the writes screening held)"

// heldStaysForProposals ends the screening card's line while restricted
// accounts are configured: the screen itself outlives the switch.
const heldStaysForProposals = " The Held writes screen stays, for restricted accounts' proposals."

// featureHides builds the "what disappears" sentence, naming the agent tools
// when toolNames is set (WhenOff) and counting them otherwise (WhenOffPlain:
// agents lose the matching tools without their identifiers spelled out).
// keepsHeld says the Held screen outlives the screening switch (restricted
// accounts are configured, peer_auth.restricted): the screening row then
// names the screen's screening parts instead of the screen, and says the
// screen stays. Every other row, and every row of an install without
// restricted accounts, is unchanged. The sentence sits in the row's hint, on
// rows that are on and off alike, so it names the act ("Turning this off
// hides ..."), never a state.
func featureHides(f features.Feature, toolNames, keepsHeld bool) string {
	parts := slices.Clone(f.Surfaces)
	navIDs := f.NavIDs
	keptHeld := keepsHeld && f.Key == features.Screening && slices.Contains(navIDs, heldScreenNav)
	if keptHeld {
		navIDs = slices.DeleteFunc(slices.Clone(navIDs), func(id string) bool { return id == heldScreenNav })
		parts = append(parts, heldScreeningParts)
	}
	if len(navIDs) > 0 {
		screens := make([]string, 0, len(navIDs))
		for _, id := range navIDs {
			// One that is part of another screen (Trials, in Labs) goes with it.
			if !slices.ContainsFunc(mergedScreens, func(sc screen) bool { return sc.ID == id }) {
				screens = append(screens, screenLabel(id))
			}
		}
		noun := "screens"
		if len(screens) == 1 {
			noun = "screen"
		}
		parts = append(parts, "the "+strings.Join(screens, " & ")+" "+noun)
	}
	var scopes []string
	for _, id := range navIDs {
		if slices.Contains(searchScopes, id) {
			scopes = append(scopes, id)
		}
	}
	if len(scopes) > 0 {
		noun := "search scopes"
		if len(scopes) == 1 {
			noun = "search scope"
		}
		parts = append(parts, "the "+strings.Join(scopes, " and ")+" "+noun)
	}
	if len(f.Tools) > 0 {
		tools := plural(len(f.Tools), "agent tool", "agent tools")
		if toolNames {
			tools += " (" + strings.Join(f.Tools, ", ") + ")"
		}
		parts = append(parts, tools)
	}
	if len(parts) == 0 {
		return "Turning this off hides nothing on its own."
	}
	line := "Turning this off hides " + joinWithAnd(parts) + "."
	if keptHeld {
		line += heldStaysForProposals
	}
	return line
}

// featureDataKept states what the feature's data amounts to right now -- the
// concrete half of "nothing is ever deleted". It is keyed by feature because
// only the console knows where a feature's rows live; an unknown key yields no
// line rather than an invented one.
func featureDataKept(key features.Key, n navCounts) string {
	switch key {
	case features.Research:
		if n.Trials == 0 {
			return "No trial data yet."
		}
		return fmt.Sprintf("Data kept: %s across %s.",
			plural(n.Trials, "trial", "trials"), plural(n.Labs, "lab", "labs"))
	case features.Screening:
		// Turning screening off never releases what it holds: the writes stay
		// out of the corpus until it is back on and the owner decides.
		if n.Held == 0 {
			return "Nothing is held."
		}
		return fmt.Sprintf("Data kept: %s waiting for review; turning this off releases none of them.",
			plural(n.Held, "held write", "held writes"))
	default:
		return ""
	}
}

// featureKept is featureDataKept as a chip: the feature's own data in a few
// words ("12 trials kept", "1 write held"), or "" while it holds none, so a
// row shows a chip only when there is data to keep.
func featureKept(key features.Key, n navCounts) string {
	switch key {
	case features.Research:
		if n.Trials == 0 {
			return ""
		}
		return plural(n.Trials, "trial", "trials") + " kept"
	case features.Screening:
		if n.Held == 0 {
			return ""
		}
		return plural(n.Held, "write held", "writes held")
	default:
		return ""
	}
}

// featureHint joins a row's hint: what the feature is, what turning it off
// hides, and -- only while the feature holds data (kept is set) -- the
// data-kept sentence, so the hint says what stays.
func featureHint(blurb, whenOff, kept, dataKept string) string {
	parts := []string{blurb, whenOff}
	if kept != "" && dataKept != "" {
		parts = append(parts, dataKept)
	}
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " ")
}

// featureCards builds the Settings section's rows from the registry, in
// registry order, so a newly registered feature appears with no template
// change. counts must be the RAW nav counts (not the feature-filtered ones the
// sidebar uses): the data-kept chip and line have to report the data of a
// feature that is off.
func featureCards(cfg config.Features, counts navCounts) []featureCard {
	return featureCardsFor(cfg, counts, false)
}

// featureCardsFor is featureCards for an install whose restricted local
// accounts (peer_auth.restricted, Config.RestrictedAccounts) may be
// configured. With restricted set, the screening row's "what disappears"
// line stays true: switching screening off leaves the Held screen up for the
// accounts' proposals (heldProposals) and takes away only its screening
// parts. With restricted false every row is exactly featureCards'.
func featureCardsFor(cfg config.Features, counts navCounts, restricted bool) []featureCard {
	reg := features.Registry()
	cards := make([]featureCard, 0, len(reg))
	for _, f := range reg {
		c := featureCard{
			Key:          string(f.Key),
			Label:        f.Label,
			Blurb:        f.Blurb,
			Enabled:      f.Enabled(cfg),
			Default:      f.Default,
			Tools:        f.Tools,
			Field:        featureField(f.Key),
			Line:         f.Line,
			WhenOff:      featureHides(f, true, restricted),
			WhenOffPlain: featureHides(f, false, restricted),
			// The counts are the feature's own data, so they are reported
			// whether it is on or off -- that is the whole point of the line.
			DataKept: featureDataKept(f.Key, counts),
			Kept:     featureKept(f.Key, counts),
			Icon:     featureIcon(f.Key),
		}
		c.Hint = featureHint(c.Blurb, c.WhenOff, c.Kept, c.DataKept)
		c.HintPlain = featureHint(c.Blurb, c.WhenOffPlain, c.Kept, c.DataKept)
		cards = append(cards, c)
	}
	return cards
}

// featureNeedsOwnAccount is what the row of a feature that needs peer_auth
// says on a daemon without it: Privacy's words for peer_auth (needsOwnAccount),
// and that the switch does nothing meanwhile. The row links the guide after it.
const featureNeedsOwnAccount = needsOwnAccount + ": until then this switch turns nothing on."

// withPeerAuth marks the rows of features that need peer_auth, on a daemon
// whose peer_auth is off, with why their switch changes nothing yet and the
// guide that sets it up. With peer_auth on, or for any other feature, a row
// is unchanged.
func withPeerAuth(cards []featureCard, peerAuth bool) []featureCard {
	for i, c := range cards {
		if f, ok := features.Get(features.Key(c.Key)); ok && !f.Available(peerAuth) {
			cards[i].Needs, cards[i].NeedsHref = featureNeedsOwnAccount, peerAuthGuide
		}
	}
	return cards
}

// titleWord upper-cases the first rune of a nav id for display ("labs" ->
// "Labs"). Nav ids are lowercase ASCII slugs by construction.
func titleWord(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// joinWithAnd renders a list as prose: "a", "a and b", "a, b, and c".
func joinWithAnd(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
	}
}
