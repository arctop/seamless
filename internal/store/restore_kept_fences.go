package store

// A restore and the family fences (plan family-fences-board-warrants, FF1
// section 6 row 13). The restore's rule for a fence -- every project in both
// keeps the stricter of its two, so a restore never loosens one -- applied to
// fenced families:
//
//   - today's fenced families, their members and their open standing flows
//     stay as they are now, and a family in both keeps the stricter of its two
//     levels;
//   - each project keeps the stricter of its two own levels (its role in a
//     family: open is a plain member, confidential or sealed a compartment),
//     and never presents less to the outside than it did on either side;
//   - a family dissolved since the backup (today's change record names it)
//     and a member detached since do not come back sharing: the project stands
//     alone, at the level it presented;
//   - a standing flow that is not open today is ended: one ended since the
//     backup stays ended, and one only the backup has does not reopen;
//   - a family only the backup has (today's record never names it) comes back
//     only where that tightens: with the members today lacks and those that
//     are open and standalone today. A member fenced today stays standalone,
//     since joining would share its content, or its items' metadata, with the
//     family.
//
// The change record (family_changes) only grows: today's rows are added to
// the backup's.

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// fencedFamilyRow is one fenced_families row.
type fencedFamilyRow struct {
	level            core.Isolation
	created, updated string
}

// familyMemberRow is one fenced_family_members row.
type familyMemberRow struct {
	family, joined string
}

// keptFences is today's fence topology, as a restore carries it over.
type keptFences struct {
	families map[string]fencedFamilyRow
	members  map[string]familyMemberRow
	// flows and changes are today's family_flows (open and ended) and
	// family_changes rows, verbatim.
	flows, changes tableRows
	// known are the families today's change record names: one of them that
	// is not fenced today was dissolved since.
	known map[string]bool
}

// readKeptFences reads today's fence topology from db.
func readKeptFences(ctx context.Context, db *sql.DB) (keptFences, error) {
	var k keptFences
	var err error
	if k.families, k.members, err = readFenceRows(ctx, db); err != nil {
		return keptFences{}, err
	}
	if k.flows, err = readTableRows(ctx, db, "family_flows"); err != nil {
		return keptFences{}, fmt.Errorf("family_flows: %w", err)
	}
	if k.changes, err = readTableRows(ctx, db, "family_changes"); err != nil {
		return keptFences{}, fmt.Errorf("family_changes: %w", err)
	}
	k.known = map[string]bool{}
	if err := eachRowQ(ctx, db, `SELECT DISTINCT family FROM family_changes`, func(rows *sql.Rows) error {
		var f string
		if err := rows.Scan(&f); err != nil {
			return err
		}
		k.known[f] = true
		return nil
	}); err != nil {
		return keptFences{}, fmt.Errorf("family_changes: %w", err)
	}
	return k, nil
}

// readFenceRows reads the fenced_families and fenced_family_members rows.
func readFenceRows(ctx context.Context, q rowQuerier) (map[string]fencedFamilyRow, map[string]familyMemberRow, error) {
	families := map[string]fencedFamilyRow{}
	members := map[string]familyMemberRow{}
	if err := eachRowQ(ctx, q, `SELECT name, isolation, created_at, updated_at FROM fenced_families`, func(rows *sql.Rows) error {
		var name, level string
		var r fencedFamilyRow
		if err := rows.Scan(&name, &level, &r.created, &r.updated); err != nil {
			return err
		}
		r.level = core.Isolation(level)
		families[name] = r
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("fenced_families: %w", err)
	}
	if err := eachRowQ(ctx, q, `SELECT project_slug, family, joined_at FROM fenced_family_members`, func(rows *sql.Rows) error {
		var slug string
		var r familyMemberRow
		if err := rows.Scan(&slug, &r.family, &r.joined); err != nil {
			return err
		}
		members[slug] = r
		return nil
	}); err != nil {
		return nil, nil, fmt.Errorf("fenced_family_members: %w", err)
	}
	return families, members, nil
}

// planKeptFences returns the world a restore leaves, from before (the
// restored database's) and kept (today's): the families, members and own
// isolation the rule at the top of this file gives, locked naming the
// projects a lock holds, which present at least confidential. The open
// families and parent links are before's; applyKeptFences trims them.
func planKeptFences(before familyWorld, kept KeptState, locked map[string]bool) familyWorld {
	today := kept.fences
	after := before.clone()
	after.families = map[string]core.Isolation{}
	after.members = map[string]string{}
	for name, row := range today.families {
		level := row.level
		if was, ok := before.families[name]; ok {
			level = stricterIsolation(level, was)
		}
		after.families[name] = level
	}
	for slug, row := range today.members {
		after.members[slug] = row.family
	}
	// A family only the backup has comes back with the members it tightens.
	for name, level := range before.families {
		if _, ok := today.families[name]; ok || today.known[name] {
			continue
		}
		for _, slug := range before.membersOf(name) {
			if kept.rejoins(slug) {
				after.families[name] = level
				after.members[slug] = name
			}
		}
	}
	for slug, own := range before.own {
		need := before.fence(slug).Outer
		if p, ok := kept.projects[slug]; ok {
			own = stricterIsolation(own, p.own)
			need = stricterIsolation(need, p.isolation)
		}
		if locked[slug] {
			need = stricterIsolation(need, core.IsolationConfidential)
		}
		family := after.members[slug]
		if f := deriveFence(slug, own, family, after.families[family]); isolationRank(f.Outer) < isolationRank(need) {
			own = stricterIsolation(own, need)
		}
		after.own[slug] = own
	}
	return after
}

// rejoins reports whether slug comes back into a family only the backup has:
// today lacks it, or it is open and standalone today, so membership only
// tightens it.
func (k KeptState) rejoins(slug string) bool {
	if _, member := k.fences.members[slug]; member {
		return false
	}
	p, ok := k.projects[slug]
	return !ok || p.own == core.IsolationOpen
}

// applyKeptFences writes the fence topology planKeptFences gives into db, the
// restored database, in one transaction, and reports what it changed in rep:
// every project whose fence differs from the restored one (Tightened), and
// every parent link the new fences do not allow (Detached). A project whose
// fence changed and now fences outbound leaves its open families, and an open
// family named like a fenced one is gone: the fence moved it.
func applyKeptFences(ctx context.Context, db *sql.DB, kept KeptState, locked map[string]bool, now time.Time, rep *KeptReport) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("fences: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit

	before, err := loadFamilyWorld(ctx, tx)
	if err != nil {
		return fmt.Errorf("fences: %w", err)
	}
	restoredFamilies, restoredMembers, err := readFenceRows(ctx, tx)
	if err != nil {
		return fmt.Errorf("fences: %w", err)
	}
	after := planKeptFences(before, kept, locked)
	changed := func(slug string) bool { return after.fence(slug) != before.fence(slug) }

	for _, slug := range slices.Sorted(maps.Keys(after.own)) {
		if changed(slug) {
			rep.Tightened = append(rep.Tightened, slug+": "+fenceWords(before.fence(slug))+" -> "+fenceWords(after.fence(slug)))
		}
	}
	for name, members := range after.open {
		if _, fenced := after.families[name]; fenced {
			delete(after.open, name)
			continue
		}
		after.open[name] = slices.DeleteFunc(slices.Clone(members), func(m string) bool {
			return changed(m) && after.fence(m).Outer.FencesOutbound()
		})
	}
	var detach []ParentLink
	for _, child := range slices.Sorted(maps.Keys(before.parent)) {
		parent := before.parent[child]
		if (changed(child) || changed(parent)) && !after.linkAllowed(child, parent) {
			detach = append(detach, ParentLink{Child: child, Parent: parent})
			rep.Detached = append(rep.Detached, child+" (from "+parent+")")
		}
	}

	at := core.FormatTime(now.UTC())
	exec := func(what, query string, args ...any) error {
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("fences: %s: %w", what, err)
		}
		return nil
	}
	// Members reference families: both go, then families come back first.
	if err := exec("members", `DELETE FROM fenced_family_members`); err != nil {
		return err
	}
	if err := exec("families", `DELETE FROM fenced_families`); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(after.families)) {
		level := after.families[name]
		row, ok := kept.fences.families[name]
		if !ok {
			row = restoredFamilies[name]
		}
		if row.level != level {
			row.updated = at
		}
		if row.created == "" {
			row.created = at
		}
		if err := exec("family "+name, `INSERT INTO fenced_families (name, isolation, created_at, updated_at)
			VALUES (?, ?, ?, ?)`, name, string(level), row.created, row.updated); err != nil {
			return err
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(after.members)) {
		family := after.members[slug]
		joined := at
		if r, ok := kept.fences.members[slug]; ok && r.family == family {
			joined = r.joined
		} else if r, ok := restoredMembers[slug]; ok && r.family == family {
			joined = r.joined
		}
		if err := exec("member "+slug, `INSERT INTO fenced_family_members (project_slug, family, joined_at)
			VALUES (?, ?, ?)`, slug, family, joined); err != nil {
			return err
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(after.own)) {
		if after.own[slug] != before.own[slug] {
			// Isolation is owner curation: no updated_at bump.
			if err := exec("isolation of "+slug, `UPDATE projects SET isolation = ? WHERE slug = ?`,
				string(after.own[slug]), slug); err != nil {
				return err
			}
		}
	}
	if !maps.EqualFunc(after.open, before.open, slices.Equal) {
		if err := setProjectFamiliesTx(ctx, tx, after.open); err != nil {
			return fmt.Errorf("fences: open families: %w", err)
		}
	}
	for _, l := range detach {
		if err := exec("parent of "+l.Child, `UPDATE projects SET parent_slug = '', updated_at = ? WHERE slug = ? AND parent_slug = ?`,
			at, l.Child, l.Parent); err != nil {
			return err
		}
	}
	// The standing flows: every one the backup holds open ends, then today's
	// rows go over them, so exactly today's open flows are open.
	if err := exec("end flows", `UPDATE family_flows SET ended_at = ? WHERE ended_at IS NULL`, at); err != nil {
		return err
	}
	if err := insertTableRows(ctx, tx, "family_flows", kept.fences.flows, "INSERT OR REPLACE"); err != nil {
		return fmt.Errorf("fences: family_flows: %w", err)
	}
	if err := insertTableRows(ctx, tx, "family_changes", kept.fences.changes, "INSERT OR IGNORE"); err != nil {
		return fmt.Errorf("fences: family_changes: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("fences: commit: %w", err)
	}
	return nil
}

// fenceWords renders a fence for the restore's report: the level a standalone
// project presents ("confidential"), and for a fenced family's member that
// level with its role ("confidential (plain member of family F)", "sealed
// (confidential compartment of family F)").
func fenceWords(f Fence) string {
	switch {
	case f.Family == "":
		return string(f.Outer)
	case f.Compartment:
		return fmt.Sprintf("%s (%s compartment of family %s)", f.Outer, f.Inner, f.Family)
	default:
		return fmt.Sprintf("%s (plain member of family %s)", f.Outer, f.Family)
	}
}
