package console

import (
	"context"
	"slices"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// Settings > Locked projects: locking a project, at every level (plan:console-
// next S8). It was three steps into Privacy, a screen Basic does not list. The
// section says what a lock needs before the owner starts, then lists the
// projects ready for one, the open ones that need a fence first, and the ones
// that have a lock. It decides nothing: each row leads to the project's lock
// page (lock.go), whose passkey ceremony and refusals are as they were.

// lockedSection is the section's id.
const lockedSection = "locked"

// lockNeed is one thing a lock needs: done, now (the first one missing) or
// todo, the steps' words (kit_shared.html).
type lockNeed struct {
	State, Title, Text string
	Href, Label        string
}

// lockProject is one project of the section's lists.
type lockProject struct {
	Slug, Name string
	Fence      core.Isolation
}

// lockedPanel is the section.
type lockedPanel struct {
	// On says this daemon can lock a project at all (peer_auth).
	On    bool
	Needs []lockNeed
	// Locked have a lock, Ready the fence one sits on, and Open neither.
	Locked, Ready, Open []lockProject
}

// Missing says a lock needs something first.
func (p lockedPanel) Missing() bool {
	return slices.ContainsFunc(p.Needs, func(n lockNeed) bool { return n.State != "done" })
}

// lockedPanelFor reads the section. A read that fails costs its part, never
// the page.
func (s *Service) lockedPanelFor(ctx context.Context) lockedPanel {
	p := lockedPanel{On: s.cfg.Approvals != nil}
	var locked []string
	if s.cfg.Views != nil {
		locked = s.cfg.Views.Lockable()
	}
	// The main handle: a locked project shows by name here, as it does on
	// the Privacy section and in the sidebar's unlock pages.
	projects, err := store.ListProjects(ctx, s.writeDB())
	if err != nil {
		s.logger.Warn("console: locked projects", "error", err)
	}
	for _, pr := range projects {
		row := lockProject{Slug: pr.Slug, Name: pr.Name, Fence: isolationOf(pr)}
		switch {
		case slices.Contains(locked, pr.Slug):
			p.Locked = append(p.Locked, row)
		case pr.Slug == "" || pr.Retired():
		case row.Fence.FencesOutbound():
			p.Ready = append(p.Ready, row)
		default:
			p.Open = append(p.Open, row)
		}
	}
	passkeys := 0
	if p.On {
		creds, err := store.ApproverCredentials(ctx, s.writeDB(), store.ApproverPasskey)
		if err != nil {
			s.logger.Warn("console: locked projects", "error", err)
		}
		passkeys = len(creds)
	}
	p.Needs = lockNeeds(p.On, s.cfg.Deployment.DaemonUser, passkeys, len(p.Locked)+len(p.Ready))
	return p
}

// lockNeeds says what a lock needs and which of it is there.
func lockNeeds(own bool, account string, passkeys, fenced int) []lockNeed {
	needs := []lockNeed{
		{Title: ownAccountName, Text: "Your agents and Seamless share one account now, so an agent could open the files beside the lock.",
			Href: peerAuthGuide, Label: "How to set that up"},
		{Title: "A passkey", Text: "It proves that a lock, and each approval after it, is yours. You add one once Seamless has its own account."},
		{Title: "A fence around the project", Text: "A lock sits on a fence: make the project confidential or sealed on its Isolation card."},
	}
	if own {
		needs[0].State, needs[0].Href, needs[0].Label = "done", "", ""
		needs[0].Text = "The system keeps your agents out of its files."
		if account != "" {
			needs[0].Text = "It runs as " + account + ", and the system keeps your agents out of its files."
		}
		sec, _ := settingsSectionByID("approvers")
		needs[1].Text, needs[1].Href, needs[1].Label = "It proves that a lock, and each approval after it, is yours.", sec.Href(), "Add one in Approvers"
		if passkeys > 0 {
			needs[1].State, needs[1].Text, needs[1].Label = "done", plural(passkeys, "passkey", "passkeys")+" added.", "Approvers"
		}
	}
	if fenced > 0 {
		needs[2].State, needs[2].Text = "done", plural(fenced, "project has", "projects have")+" one."
	}
	now := false
	for i := range needs {
		if needs[i].State == "done" {
			continue
		}
		needs[i].State = "todo"
		if !now {
			needs[i].State, now = "now", true
		}
	}
	return needs
}

// lockedState is the section's chip.
func (s *Service) lockedState() sectionState {
	if s.cfg.Approvals == nil {
		return sectionState{Word: "Not set up", Tone: "quiet"}
	}
	if s.cfg.Views != nil {
		if n := len(s.cfg.Views.Lockable()); n > 0 {
			return sectionState{Word: plural(n, "locked", "locked"), Tone: "quiet"}
		}
	}
	return sectionState{Word: "None yet", Tone: "quiet"}
}
