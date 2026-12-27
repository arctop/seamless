package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// FamilyMap is every project's parent, family and fence at one moment, for a
// reader that asks about all of them: it answers what ProjectBySlug,
// SiblingProjects, FenceOf and CanRead answer about one, from two statements
// whatever the number of projects.
type FamilyMap struct {
	fences   map[string]Fence
	parents  map[string]string
	families map[string][]string
	// plain is each fenced family's plain members, sorted.
	plain map[string][]string
}

// LoadFamilyMap reads the map through the handle it is given: on a filtered
// handle a locked project is absent.
func LoadFamilyMap(ctx context.Context, db *sql.DB) (FamilyMap, error) {
	m := FamilyMap{fences: map[string]Fence{}, parents: map[string]string{}, plain: map[string][]string{}}
	err := eachRowQ(ctx, db, `SELECT p.slug, p.parent_slug, COALESCE(p.isolation, ''), COALESCE(m.family, ''), COALESCE(f.isolation, '')
		FROM projects p
		LEFT JOIN fenced_family_members m ON m.project_slug = p.slug
		LEFT JOIN fenced_families f ON f.name = m.family
		ORDER BY p.slug`, func(rows *sql.Rows) error {
		var slug, parent, own, family, level string
		if err := rows.Scan(&slug, &parent, &own, &family, &level); err != nil {
			return err
		}
		if family != "" && !core.Isolation(level).FencesOutbound() {
			// As fenceOfTx: a fence never fails open.
			return fmt.Errorf("project %q is a member of fenced family %q, which has no level", slug, family)
		}
		fence := deriveFence(slug, core.Isolation(own), family, core.Isolation(level))
		m.fences[slug] = fence
		if parent != "" {
			m.parents[slug] = parent
		}
		if fence.Plain() {
			m.plain[family] = append(m.plain[family], slug)
		}
		return nil
	})
	if err != nil {
		return FamilyMap{}, fmt.Errorf("store.LoadFamilyMap: %w", err)
	}
	if m.families, err = ProjectFamilies(ctx, db); err != nil {
		return FamilyMap{}, fmt.Errorf("store.LoadFamilyMap: %w", err)
	}
	return m, nil
}

// Projects is every registered project and every open family's member, sorted.
func (m FamilyMap) Projects() []string {
	all := map[string]bool{}
	for slug := range m.fences {
		all[slug] = true
	}
	for _, members := range m.families {
		for _, slug := range members {
			if slug != "" {
				all[slug] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(all))
}

// Parent is slug's shared parent, "" without one.
func (m FamilyMap) Parent(slug string) string { return m.parents[slug] }

// Fence is FenceOf: the global scope and an unregistered slug are standalone
// and open.
func (m FamilyMap) Fence(slug string) Fence {
	if f, ok := m.fences[slug]; ok {
		return f
	}
	return deriveFence(slug, core.IsolationOpen, "", "")
}

// Siblings is SiblingProjects.
func (m FamilyMap) Siblings(slug string) []string {
	if slug == "" {
		return nil
	}
	f := m.Fence(slug)
	if f.Family == "" {
		return openSiblings(m.families, slug)
	}
	var out []string
	for _, member := range m.plain[f.Family] {
		if member != slug {
			out = append(out, member)
		}
	}
	return out
}

// CanRead is store.CanRead: the request's View first, then the read matrix.
func (m FamilyMap) CanRead(ctx context.Context, caller, target string) bool {
	if !access.Visible(ctx, target) || !access.Visible(ctx, caller) {
		return false
	}
	return caller == target || readsFence(m.Fence(caller), m.Fence(target), access.ReadGranted(ctx, caller, target))
}
