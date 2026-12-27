package console

// Settings' frame, and the sections that were screens of their own
// (plan:console-next S8): System, Privacy, Families, Devices and Approvers.
//
// Each of the five keeps its page: its handler, its template, its stylesheet
// and scripts, its POST routes, its ceremonies and its level. What it lost is
// a row of the sidebar. The page is drawn beside Settings' list of sections
// (render fills pageData.Settings, templates/settings_frame_shared.html draws
// it), at /console/settings?s=<id>. The address it had still answers
// (sectionAddress): a browser is sent to the section with its query, a client
// that asks for JSON gets the answer it always got, and the pages below it (a
// family's) stay where they are. Its g key opens the section.

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// settingsPath is the page of every section.
const settingsPath = "/console/settings"

// settingsFrame is what a section's page draws around the section.
type settingsFrame struct {
	Section settingsSection
	Subnav  []settingsNavEntry
	// Pages are the pages of their own the list ends with: what they hold is
	// a queue, not a setting.
	Pages []screen
	// Above names what the levels above this one add to the list.
	Above []settingsAbove
}

// settingsAbove is one level's line at the list's foot.
type settingsAbove struct {
	Level level
	Names string
}

// deploymentSection reports a section only some deployments have (hasSection).
func deploymentSection(id string) bool { return id == "devices" || id == "approvers" }

// hasSection reports whether this deployment has the section at all: Devices
// on a server that pairs other computers, Approvers while peer_auth is on. One
// it does not have is named nowhere.
func (s *Service) hasSection(id string) bool {
	switch id {
	case "devices":
		return s.cfg.Devices != nil
	case "approvers":
		return s.cfg.Approvals != nil
	}
	return true
}

// offeredSections is the sections this request's Settings lists: the ones the
// deployment has, from their level up. Families is there at every level while
// a fence stands or its feature is on, and counts as Basic then.
func (s *Service) offeredSections(ctx context.Context, feats config.Features, lvl level) []settingsSection {
	var out []settingsSection
	for _, sec := range settingsSections {
		if !s.hasSection(sec.ID) {
			continue
		}
		if sec.ID == "families" && lvl < sec.Min && s.familiesOffered(ctx, feats) {
			sec.Min = levelBasic
		}
		if lvl >= sec.Min {
			out = append(out, sec)
		}
	}
	return out
}

// settingsSectionAt is the section a console address opens: one the settings
// page names (?s=, absent for the default), or the address of a section that
// was a screen, and any page below it.
func settingsSectionAt(u *url.URL) (settingsSection, bool) {
	if u.Path == settingsPath {
		q := u.Query()
		if !q.Has("s") {
			return settingsSectionByID(defaultSettingsSection)
		}
		return settingsSectionByID(q.Get("s"))
	}
	for _, sec := range settingsSections {
		if sec.Path != "" && (u.Path == sec.Path || strings.HasPrefix(u.Path, sec.Path+"/")) {
			return sec, true
		}
	}
	return settingsSection{}, false
}

// framedSection is the section a page draws: the settings page's own, or the
// one whose page this is. ok is false for a page outside Settings.
func framedSection(page string, pd pageData) (settingsSection, bool) {
	if d, is := pd.Data.(settingsData); is {
		return settingsSectionByID(d.Section)
	}
	sec, found := settingsSectionByID(page)
	return sec, found && sec.Path != ""
}

// inSettings marks pd as the page of sec: the sidebar's row, the title, and
// what the page is for the events it draws itself again for.
func (pd pageData) inSettings(sec settingsSection) pageData {
	pd.Active = "settings"
	if sec.Path != "" {
		pd.Screen = sec.ID
	}
	if pd.Title == sec.Label {
		pd.Title = "Settings \u00b7 " + sec.Label
	}
	return pd
}

// settingsFrameFor is the list of sections around sec, with each one's state,
// and the banner when sec is above the level. The settings page has read the
// states already (settingsData.SectionStatus).
func (s *Service) settingsFrameFor(ctx context.Context, sec settingsSection, pd pageData) (*settingsFrame, *levelBanner) {
	offered := pd.sections
	if i := slices.IndexFunc(offered, func(o settingsSection) bool { return o.ID == sec.ID }); i >= 0 {
		sec = offered[i]
	}
	var states map[string]sectionState
	if d, is := pd.Data.(settingsData); is {
		states = d.SectionStatus
	} else {
		states = s.frameStates(ctx, pd.Features, pd.Level)
	}
	f := &settingsFrame{Section: sec, Subnav: settingsSubnav(offered, sec, states)}
	for _, sc := range pd.Screens {
		if sc.ID == "access" || sc.ID == warrantsScreen.ID {
			f.Pages = append(f.Pages, sc)
		}
	}
	for _, lvl := range allLevels() {
		var names []string
		for _, known := range settingsSections {
			if lvl > pd.Level && known.Min == lvl && known.ID != sec.ID && s.hasSection(known.ID) &&
				!slices.ContainsFunc(offered, func(o settingsSection) bool { return o.ID == known.ID }) {
				names = append(names, known.Label)
			}
		}
		if len(names) > 0 {
			f.Above = append(f.Above, settingsAbove{Level: lvl, Names: joinWithAnd(names)})
		}
	}
	return f, sectionBanner(sec, pd.Level)
}

// frameStates reads what the list says of each section, for a section's page
// that is not the settings page: the facts settings reads whole, and no more.
func (s *Service) frameStates(ctx context.Context, feats config.Features, lvl level) map[string]sectionState {
	d := settingsData{
		Features:         withPeerAuth(featureCardsFor(feats, navCounts{}, s.cfg.RestrictedAccounts), s.cfg.PeerAuth),
		Embeddings:       embeddingsPanel{EmbeddingRuntime: s.cfg.Embedding},
		Gardener:         s.cfg.GardenerCfg,
		GardenerSwitches: gardenerPanel{gardenerSwitches: s.gardenerSwitches(ctx)},
	}
	read := func(what string, err error) {
		if err != nil {
			s.logger.Warn("console: settings list", "read", what, "error", err)
		}
	}
	var err error
	d.Briefing, _, err = store.BriefingConfig(ctx, s.db(ctx), s.cfg.BriefingCfg)
	read("briefing", err)
	d.Projects, err = store.ListProjects(ctx, s.db(ctx))
	read("projects", err)
	families, err := store.ProjectFamilies(ctx, s.db(ctx))
	read("families", err)
	d.Families = sortedFamilies(families)
	return s.settingsSectionStates(ctx, &d, lvl, time.Now())
}

// sectionAddress answers the address of a screen that is a section now. A
// client that asks for JSON gets the screen's own answer, and so does a
// deployment without the section (its 404 in words); a browser is sent to the
// section with the query it came with.
func (s *Service) sectionAddress(id string, page http.HandlerFunc) http.HandlerFunc {
	sec, ok := settingsSectionByID(id)
	return func(w http.ResponseWriter, r *http.Request) {
		if !ok || wantsJSON(r) || !s.hasSection(id) {
			page(w, r)
			return
		}
		http.Redirect(w, r, joinQuery(sec.Href(), r.URL.RawQuery), http.StatusFound)
	}
}

// joinQuery is href with more of a query after its own.
func joinQuery(href, raw string) string {
	switch {
	case raw == "":
		return href
	case strings.Contains(href, "?"):
		return href + "&" + raw
	}
	return href + "?" + raw
}

// framedPage is the handler of a section that has a page of its own; nil for a
// section the settings page draws.
func (s *Service) framedPage(id string) http.HandlerFunc {
	switch id {
	case "system":
		return s.systemPage
	case "privacy":
		return s.privacyPage
	case "families":
		return s.familiesPage
	case "devices":
		return s.devicesPage
	case "approvers":
		return s.approversPage
	}
	return nil
}

// --- What the list says of each of them ---------------------------------------

// systemState is System's chip: whether a part needs the owner,
// and which (partsInTrouble, the screen's own rule).
func systemState(parts []partTrouble) sectionState {
	if len(parts) == 0 {
		return sectionState{Word: "Running", Tone: "ok"}
	}
	names := make([]string, 0, len(parts))
	for _, p := range parts {
		names = append(names, p.Label)
	}
	verb := " needs you"
	if len(parts) > 1 {
		verb = " need you"
	}
	return sectionState{Word: "Needs you", Tone: "warn", Why: joinWithAnd(names) + verb + "."}
}

// fencedProjects counts the projects behind a fence or a lock: the Privacy
// page's Fenced.
func (s *Service) fencedProjects(projects []core.Project) int {
	var locked []string
	if s.cfg.Views != nil {
		locked = s.cfg.Views.Lockable()
	}
	n := len(locked)
	for _, p := range projects {
		if p.Slug != "" && !p.Retired() && !slices.Contains(locked, p.Slug) && isolationOf(p) != core.IsolationOpen {
			n++
		}
	}
	return n
}

// privacyState is Privacy's chip: how many projects are fenced.
func privacyState(fenced int) sectionState {
	if fenced == 0 {
		return sectionState{Word: "All open", Tone: "quiet"}
	}
	return sectionState{Word: plural(fenced, "fenced", "fenced"), Tone: "quiet"}
}

// familiesState is Families' chip: how many there are, fenced ones included.
func (s *Service) familiesState(ctx context.Context, open int) sectionState {
	fenced, err := store.FencedFamilies(ctx, s.writeDB())
	if err != nil {
		s.logger.Warn("console: settings list", "read", "fenced families", "error", err)
	}
	if n := open + len(fenced); n > 0 {
		return sectionState{Word: plural(n, "family", "families"), Tone: "quiet"}
	}
	return sectionState{Word: "None yet", Tone: "quiet"}
}

// devicesState is Devices' chip: a pairing that waits for the owner first,
// then how many are paired.
func (s *Service) devicesState(ctx context.Context, now time.Time) sectionState {
	list, err := s.cfg.Devices.List(ctx)
	if err != nil {
		s.logger.Warn("console: settings list", "read", "devices", "error", err)
		return sectionState{Word: "Unreadable", Tone: "warn"}
	}
	waiting, paired := 0, 0
	for _, d := range list {
		switch st := d.StatusAt(now); {
		case st == store.DevicePending || st == store.DeviceActive && s.cfg.Devices.InPlace(d):
			waiting++
		case st == store.DeviceActive:
			paired++
		}
	}
	// Paired phones count as paired (the phones feature; off, no read is
	// added). One that waits is never "waits on you" here: the terminal
	// step pairs it, and nothing on the page does.
	if _, on := s.cfg.Devices.PhoneFacts(); on {
		phones, err := s.cfg.Devices.ListPhones(ctx)
		if err != nil {
			s.logger.Warn("console: settings list", "read", "phones", "error", err)
			return sectionState{Word: "Unreadable", Tone: "warn"}
		}
		for _, p := range phones {
			if p.StatusAt(now) == store.DeviceActive {
				paired++
			}
		}
	}
	switch {
	case waiting > 0 && s.cfg.Devices.PeerAuth():
		return sectionState{Word: plural(waiting, "waits on you", "wait on you"), Tone: "warn"}
	case paired > 0:
		return sectionState{Word: plural(paired, "paired", "paired"), Tone: "quiet"}
	}
	return sectionState{Word: "None yet", Tone: "quiet"}
}

// approversState is Approvers' chip: how many keys can approve.
func (s *Service) approversState(ctx context.Context) sectionState {
	n, err := store.CountApprovers(ctx, s.writeDB())
	if err != nil {
		s.logger.Warn("console: settings list", "read", "approvers", "error", err)
	}
	if n == 0 {
		return sectionState{Word: "None yet", Tone: "quiet"}
	}
	return sectionState{Word: plural(n, "added", "added"), Tone: "quiet"}
}

// withFeatureSections adds the section a feature owns to its row's links:
// Families, while the fence surfaces show.
func withFeatureSections(cards []featureCard, fences bool) []featureCard {
	sec, ok := settingsSectionByID("families")
	i := slices.IndexFunc(cards, func(c featureCard) bool { return c.Key == string(features.FamilyFences) })
	if ok && i >= 0 && fences {
		cards[i].Screens = append(cards[i].Screens, featureScreen{Label: sec.Label, Href: sec.Href()})
	}
	return cards
}
