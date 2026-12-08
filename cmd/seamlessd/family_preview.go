package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// familyPreviewUsage is the preview verb's usage: one line per change.
const familyPreviewUsage = `seamlessd.family: usage: family preview [--json] <change> <name> [args]:
  fence    <name> <confidential|sealed> [<slug>...]
  attach   <name> <slug> <plain|confidential|sealed>
  detach   <name> <slug>
  role     <name> <slug> <plain|confidential|sealed>
  level    <name> <confidential|sealed>
  flow-add <name> <slug> <kind>[,<kind>...]   (kinds: task, note, board, warrant)
  flow-end <name> <flow id>
  unfence  <name>`

// parseFamilyChange reads a preview's arguments into a family change, before
// anything is opened: a typo touches no database.
func parseFamilyChange(args []string) (store.FamilyChange, bool, error) {
	asJSON := false
	if len(args) > 0 && args[0] == "--json" {
		asJSON, args = true, args[1:]
	}
	if len(args) < 2 {
		return store.FamilyChange{}, false, fmt.Errorf("%s", familyPreviewUsage)
	}
	verb, name, rest := args[0], args[1], args[2:]
	c := store.FamilyChange{Family: name}
	want := func(n int) error {
		if len(rest) != n {
			return fmt.Errorf("seamlessd.family: preview %s takes %d argument(s) after the family's name\n%s", verb, n, familyPreviewUsage)
		}
		return nil
	}
	var err error
	switch verb {
	case "fence":
		if len(rest) < 1 {
			return store.FamilyChange{}, false, fmt.Errorf("seamlessd.family: preview fence names the family's level\n%s", familyPreviewUsage)
		}
		c.Kind, c.Members = store.FamilyChangeFence, rest[1:]
		c.Level, err = familyLevelArg(rest[0])
	case "attach", "role":
		if err = want(2); err == nil {
			c.Kind, c.Project = store.FamilyChangeAttach, rest[0]
			if verb == "role" {
				c.Kind = store.FamilyChangeRole
			}
			c.Own, err = familyRoleArg(rest[1])
		}
	case "detach":
		if err = want(1); err == nil {
			c.Kind, c.Project = store.FamilyChangeDetach, rest[0]
		}
	case "level":
		if err = want(1); err == nil {
			c.Kind = store.FamilyChangeLevel
			c.Level, err = familyLevelArg(rest[0])
		}
	case "flow-add":
		if err = want(2); err == nil {
			c.Kind, c.Project, c.Kinds = store.FamilyChangeFlowAdd, rest[0], strings.Split(rest[1], ",")
		}
	case "flow-end":
		if err = want(1); err == nil {
			c.Kind, c.Flow = store.FamilyChangeFlowEnd, rest[0]
		}
	case "unfence":
		if err = want(0); err == nil {
			c.Kind = store.FamilyChangeUnfence
		}
	default:
		return store.FamilyChange{}, false, fmt.Errorf("seamlessd.family: unknown change %q\n%s", verb, familyPreviewUsage)
	}
	if err != nil {
		return store.FamilyChange{}, false, err
	}
	return c, asJSON, nil
}

// familyLevelArg reads a family's level.
func familyLevelArg(s string) (core.Isolation, error) {
	switch level := core.Isolation(s); level {
	case core.IsolationConfidential, core.IsolationSealed:
		return level, nil
	}
	return "", fmt.Errorf("seamlessd.family: level %q: valid values are confidential, sealed", s)
}

// familyRoleArg reads a member's role: plain, or a compartment's level.
func familyRoleArg(s string) (core.Isolation, error) {
	if s == "plain" {
		return core.IsolationOpen, nil
	}
	if level, err := familyLevelArg(s); err == nil {
		return level, nil
	}
	return "", fmt.Errorf("seamlessd.family: role %q: valid values are plain, confidential, sealed", s)
}

// familyPreview prints what change would do at now, changing nothing.
func familyPreview(ctx context.Context, db *sql.DB, out io.Writer, change store.FamilyChange, asJSON bool, now time.Time) error {
	p, err := store.PreviewFamilyChange(ctx, db, change, now)
	if err != nil {
		return fmt.Errorf("seamlessd.family: %w", err)
	}
	if asJSON {
		b, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return fmt.Errorf("seamlessd.family: %w", err)
		}
		_, err = fmt.Fprintln(out, string(b))
		return err
	}
	e := p.Effects
	var b strings.Builder
	fmt.Fprintf(&b, "change: %s\n", familyChangeWords(e.Change))
	if e.Release {
		b.WriteString("proof: a release, the owner's alone: the owner's passkey under peer_auth, otherwise the owner's confirm\n")
	} else {
		b.WriteString("proof: a pure tightening: a confirm carrying the hash\n")
	}
	fmt.Fprintf(&b, "hash: %s\n", p.Hash)
	if e.MovesOpenFamily {
		fmt.Fprintf(&b, "the open family %s leaves the project families setting\n", e.Change.Family)
	}
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&b, "%s:\n", title)
		for _, l := range lines {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}
	var lines []string
	for _, f := range e.Fences {
		lines = append(lines, fmt.Sprintf("%s: %s -> %s", f.Project, fenceWords(f.Before), fenceWords(f.After)))
	}
	section("fences", lines)
	lines = nil
	for _, r := range e.Reach {
		var parts []string
		if r.Read != "" {
			parts = append(parts, "read "+r.Read)
		}
		if r.Write != "" {
			parts = append(parts, "write "+r.Write)
		}
		lines = append(lines, fmt.Sprintf("%s -> %s: %s", r.From, r.To, strings.Join(parts, ", ")))
	}
	section("reach", lines)
	lines = nil
	for _, l := range e.LeavesFamilies {
		lines = append(lines, l.Project+" leaves "+l.Family)
	}
	section("open families", lines)
	lines = nil
	for _, l := range e.DetachesParents {
		lines = append(lines, l.Child+" leaves its parent "+l.Parent)
	}
	section("parent links dropped", lines)
	lines = nil
	for _, l := range e.BlockedBy {
		lines = append(lines, l.Child+" is parented to "+l.Parent+": re-parent it first")
	}
	section("blocked", lines)
	section("standing flows ended", e.EndsFlows)
	section("grants ended", p.Info.EndsGrants)
	lines = nil
	for _, h := range p.Info.Conversations {
		lines = append(lines, fmt.Sprintf("%s: %d", h.Project, h.Count))
	}
	section("live conversations, judged by the new fences at their next request", lines)
	if p.Info.Copies > 0 {
		fmt.Fprintf(&b, "copies released: %d of %s's items were written by sessions elsewhere in the family\n",
			p.Info.Copies, e.Change.Project)
	}
	b.WriteString("nothing changed: this is a preview\n")
	_, err = io.WriteString(out, b.String())
	return err
}

// familyChangeWords says what a change is, in one line.
func familyChangeWords(c store.FamilyChange) string {
	role := "plain"
	if c.Own.FencesOutbound() {
		role = "a " + string(c.Own) + " compartment"
	}
	switch c.Kind {
	case store.FamilyChangeFence:
		w := "fence family " + c.Family + " at " + string(c.Level)
		if len(c.Members) > 0 {
			w += ", adding " + strings.Join(c.Members, ", ")
		}
		return w
	case store.FamilyChangeAttach:
		return "attach " + c.Project + " to " + c.Family + " as " + role
	case store.FamilyChangeDetach:
		return "detach " + c.Project + " from " + c.Family
	case store.FamilyChangeRole:
		return "make " + c.Project + " " + role + " in " + c.Family
	case store.FamilyChangeLevel:
		return "set " + c.Family + "'s level to " + string(c.Level)
	case store.FamilyChangeFlowAdd:
		return "open a standing flow from " + c.Family + " into " + c.Project + " for " + strings.Join(c.Kinds, ", ")
	case store.FamilyChangeFlowEnd:
		return "end standing flow " + c.Flow + " of " + c.Family
	}
	return "unfence " + c.Family
}

// fenceWords describes one fence.
func fenceWords(f store.Fence) string {
	switch {
	case f.Family == "":
		return string(f.Outer) + " (standalone)"
	case f.Compartment:
		return fmt.Sprintf("%s compartment of %s (presents %s)", f.Inner, f.Family, f.Outer)
	}
	return fmt.Sprintf("plain member of %s (presents %s)", f.Family, f.Outer)
}
