package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
)

// Doctor's fenced families (plan family-fences-board-warrants, FF7): one row
// per fenced family -- its level, its plain members, its compartments with
// their own levels, and its open standing flows -- then what the fences rely
// on: the family_fences switch while a fence holds, access requests beside
// them (isolation.requests, which the switch turns on while it is on), and
// the proof a release takes. Fences hold whatever the switch says,
// so a fence with the switch off is a warning, never a failure. No row while
// the switch is off and no family is fenced: an install that never fenced
// one reads as before. A restricted account's family-shaped reach has its
// own rows, in the peer_auth section (familyReachRow).

// familiesCheckName is the rows' name.
const familiesCheckName = "families"

// familyDoctorChecks is the families section of doctor's report.
func familyDoctorChecks(ctx context.Context, cfg config.Config, d doctorDB) []check {
	on := familyFencesOn(ctx, cfg, d.handle)
	if d.current == nil {
		if on {
			return []check{{statusInfo, familiesCheckName, "skipped: " + d.why}}
		}
		return nil
	}
	families, err := store.FencedFamilies(ctx, d.current)
	if err != nil {
		return []check{{statusFail, familiesCheckName, err.Error()}}
	}
	if !on && len(families) == 0 {
		return nil
	}
	var out []check
	if len(families) == 0 {
		out = append(out, check{statusInfo, familiesCheckName, "family_fences is on and no family is fenced yet: fence one on " +
			"the console's family page (/console/families)"})
	}
	for _, f := range families {
		out = append(out, check{statusOK, familiesCheckName, fencedFamilyRow(f)})
	}
	if !on {
		out = append(out, check{statusWarn, familiesCheckName, fmt.Sprintf("family_fences is off and %s still %s: "+
			"their fences keep holding, the family page shows them read-only, and nothing changes them until it is on "+
			"again (the console's Settings > Features)", countOf(len(families), "fenced family", "fenced families"),
			triggerPlural(len(families), "holds", "hold"))})
	}
	switch {
	case cfg.Isolation.Requests:
	case on:
		out = append(out, check{statusInfo, familiesCheckName, "isolation.requests is off in the config and turned on by " +
			"family_fences: while the switch is on, each conversation is judged by everything it read, and a refusal at a " +
			"fence asks you instead; turning it off returns access requests to the config's value"})
	default:
		out = append(out, check{statusWarn, familiesCheckName, "isolation.requests is off: the fences judge the session each " +
			"call is bound to, and an agent can change its binding, so one that read a compartment can bind to a plain member, " +
			"or one that read the family to a project outside it, and write there; turn family_fences or isolation.requests " +
			"on so each conversation is judged by everything it read (a family-shaped restricted account is judged so " +
			"either way)"})
	}
	out = append(out, familyProofRow(ctx, cfg, d))
	return out
}

// fencedFamilyRow is one fenced family's row: "example-co (confidential):
// plain members [...]; compartments [example-vault (sealed)]; standing flows
// into example-tracker for task, note (flow 01...)".
func fencedFamilyRow(f store.FencedFamily) string {
	var plain, compartments []string
	for _, m := range f.Members {
		if m.Compartment {
			compartments = append(compartments, fmt.Sprintf("%s (%s)", m.Project, isolationWord(m.Inner)))
			continue
		}
		plain = append(plain, m.Project)
	}
	list := func(items []string) string {
		if len(items) == 0 {
			return "none"
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	text := fmt.Sprintf("%s (%s): plain members %s; compartments %s", f.Name, isolationWord(f.Isolation), list(plain),
		list(compartments))
	if len(f.Flows) == 0 {
		return text + "; no standing flows"
	}
	flows := make([]string, 0, len(f.Flows))
	for _, fl := range f.Flows {
		flows = append(flows, fmt.Sprintf("into %s for %s (flow %s)", fl.To, strings.Join(fl.Kinds, ", "), fl.ID))
	}
	return text + "; standing flows " + strings.Join(flows, "; ")
}

// familyProofRow says what proof a release of a fenced family, and the
// approval of proposed tasks, take here: under peer_auth the owner's
// passkey, which must be enrolled first; without it the owner's confirm on
// the console, which the bearer key gives.
func familyProofRow(ctx context.Context, cfg config.Config, d doctorDB) check {
	if !cfg.PeerAuth.Enabled {
		return check{statusInfo, familiesCheckName, "without peer_auth a release (a change that lets content reach a place " +
			"it could not before) and the approval of proposed tasks take your confirm on the console, which whoever holds " +
			"the bearer key can give; pure tightenings take a confirm everywhere; peer_auth puts your passkey on releases"}
	}
	creds, err := store.ApproverCredentials(ctx, d.current, store.ApproverPasskey)
	if err != nil {
		return check{statusFail, familiesCheckName, "approver passkeys: " + err.Error()}
	}
	if len(creds) == 0 {
		return check{statusWarn, familiesCheckName, "under peer_auth a release of a fenced family and the approval of " +
			"proposed tasks take your passkey, and no passkey is enrolled, so neither can be done until one is: enroll one on " +
			"the console's Approvers page, on the passkey origin (the peer_auth guide's Enroll an approver); pure tightenings " +
			"take a confirm"}
	}
	return check{statusOK, familiesCheckName, fmt.Sprintf("under peer_auth a release of a fenced family and the approval "+
		"of proposed tasks take your passkey (%s enrolled), from the browser you sign in to the console with, on the passkey "+
		"origin; pure tightenings take a confirm", countOf(len(creds), "passkey", "passkeys"))}
}
