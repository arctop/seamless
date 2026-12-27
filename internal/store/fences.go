package store

// Family fences (plan family-fences-board-warrants, FF1 section 1-3; tables
// of migration 064): a family of projects isolated as one unit. Open families
// stay in the project_families setting and only add sibling briefings; a
// fenced family lives in fenced_families, its members in
// fenced_family_members (one fenced family per project, by primary key), and
// the standing flows the owner approved out of it in family_flows.
//
// A member's role is derived, never stored: a member whose own isolation
// (projects.isolation) is open is a plain member, and one that is
// confidential or sealed is a compartment at that level. The isolation column
// keeps meaning "this project's own fence"; what a project presents to the
// outside is its fence's Outer level (FenceOf), which IsolationOf returns.
//
// Enforcement never reads the family_fences feature switch: with no fenced
// family these tables are empty, every fence is the project's own column, and
// every label normalizes to itself. A fence that exists keeps holding with the
// switch off.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// ErrFamilyFenced is returned when an open-family writer (the
// project_families setting, the family CLI's add and remove) names a fenced
// family: a fenced family's membership changes only through
// PreviewFamilyChange and ApplyFamilyChange.
var ErrFamilyFenced = errors.New("store: project family is fenced")

// Fence is where one project sits in the fence topology, and the levels it
// presents (FF1 section 1.3):
//
//   - standalone: Inner = Outer = its own isolation;
//   - a plain member of F: Inner open, Outer F's level;
//   - a compartment of F: Inner its own level, Outer the tighter of its own
//     and F's.
//
// The global scope ("") and an unregistered slug are standalone and open.
type Fence struct {
	Project string `json:"project"`
	// Family is the fenced family the project is a member of, "" when it is
	// standalone.
	Family string `json:"family,omitempty"`
	// Compartment reports a member whose own isolation is confidential or
	// sealed: it keeps its own fence against its siblings.
	Compartment bool           `json:"compartment,omitempty"`
	Inner       core.Isolation `json:"inner"`
	Outer       core.Isolation `json:"outer"`
}

// Plain reports a plain member of a fenced family.
func (f Fence) Plain() bool { return f.Family != "" && !f.Compartment }

// SameFamily reports that f and other are members of one fenced family.
func (f Fence) SameFamily(other Fence) bool { return f.Family != "" && f.Family == other.Family }

// SameUnit reports that f and other are one unit: the same project, or plain
// members of one fenced family. A unit reads and writes itself freely.
func (f Fence) SameUnit(other Fence) bool {
	return f.Project == other.Project || (f.Plain() && other.Plain() && f.Family == other.Family)
}

// Facing is the level f presents to other: Inner when both are members of
// one fenced family, Outer otherwise. The matrix judges each side by it, and
// the approval kinds (grant or move) follow it.
func (f Fence) Facing(other Fence) core.Isolation {
	if f.SameFamily(other) {
		return f.Inner
	}
	return f.Outer
}

// Unit names f's unit: its family's label (access.FamilyLabel) for a plain
// member, the project otherwise.
func (f Fence) Unit() string {
	if f.Plain() {
		return access.FamilyLabel(f.Family)
	}
	return f.Project
}

// deriveFence builds a project's fence from its own isolation and, for a
// fenced family's member, the family and its level ("" for standalone).
func deriveFence(slug string, own core.Isolation, family string, level core.Isolation) Fence {
	if own == "" {
		own = core.IsolationOpen
	}
	f := Fence{Project: slug, Inner: own, Outer: own}
	if family == "" {
		return f
	}
	f.Family = family
	if own.FencesOutbound() {
		f.Compartment = true
		f.Outer = stricterIsolation(own, level)
		return f
	}
	f.Inner, f.Outer = core.IsolationOpen, level
	return f
}

// FenceOf returns slug's fence as it stands now. The global scope and an
// unregistered slug are standalone and open; a member of a fenced family
// reads its family's level.
func FenceOf(ctx context.Context, db *sql.DB, slug string) (Fence, error) {
	f, err := fenceOfTx(ctx, readHandle(db), slug)
	if err != nil {
		return Fence{}, fmt.Errorf("store.FenceOf: %w", err)
	}
	return f, nil
}

// fenceOfTx is FenceOf over any read executor, in one query: the project's own
// isolation and, when it is a fenced family's member, the family and its
// level.
func fenceOfTx(ctx context.Context, q rowQuerier, slug string) (Fence, error) {
	if slug == "" {
		return deriveFence("", core.IsolationOpen, "", ""), nil
	}
	rows, err := q.QueryContext(ctx, `SELECT COALESCE(p.isolation, ''), COALESCE(m.family, ''), COALESCE(f.isolation, '')
		FROM (SELECT ? AS slug) s
		LEFT JOIN projects p ON p.slug = s.slug
		LEFT JOIN fenced_family_members m ON m.project_slug = s.slug
		LEFT JOIN fenced_families f ON f.name = m.family
		LIMIT 1`, slug)
	if err != nil {
		return Fence{}, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Fence{}, err
		}
		return deriveFence(slug, core.IsolationOpen, "", ""), nil
	}
	var own, family, level string
	if err := rows.Scan(&own, &family, &level); err != nil {
		return Fence{}, err
	}
	if family != "" && !core.Isolation(level).FencesOutbound() {
		// A member row whose family row is gone or unreadable: a fence that
		// silently failed open would be the worst answer, so it is an error.
		return Fence{}, fmt.Errorf("project %q is a member of fenced family %q, which has no level", slug, family)
	}
	return deriveFence(slug, core.Isolation(own), family, core.Isolation(level)), nil
}

// fencePair reads the caller's and the target's fences.
func fencePair(ctx context.Context, q rowQuerier, caller, target string) (Fence, Fence, error) {
	cf, err := fenceOfTx(ctx, q, caller)
	if err != nil {
		return Fence{}, Fence{}, err
	}
	tf, err := fenceOfTx(ctx, q, target)
	if err != nil {
		return Fence{}, Fence{}, err
	}
	return cf, tf, nil
}

// FenceTopology reads the fence topology every clearance judges by: each
// fenced family's members, with their paths, and the open standing flows
// (access.Topology). With no fenced family it is the zero Topology.
func FenceTopology(ctx context.Context, db *sql.DB) (access.Topology, error) {
	t, err := fenceTopologyTx(ctx, db)
	if err != nil {
		return access.Topology{}, fmt.Errorf("store.FenceTopology: %w", err)
	}
	return t, nil
}

func fenceTopologyTx(ctx context.Context, q rowQuerier) (access.Topology, error) {
	var t access.Topology
	rows, err := q.QueryContext(ctx, `SELECT m.project_slug, m.family, COALESCE(p.isolation, '')
		FROM fenced_family_members m LEFT JOIN projects p ON p.slug = m.project_slug
		ORDER BY m.project_slug`)
	if err != nil {
		return access.Topology{}, fmt.Errorf("members: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var slug, family, own string
		if err := rows.Scan(&slug, &family, &own); err != nil {
			return access.Topology{}, fmt.Errorf("members: %w", err)
		}
		if t.Members == nil {
			t.Members = map[string]access.FencePath{}
		}
		t.Members[slug] = access.FencePath{Family: family, Compartment: core.Isolation(own).FencesOutbound()}
	}
	if err := rows.Err(); err != nil {
		return access.Topology{}, fmt.Errorf("members: %w", err)
	}
	// The pool has one connection: close before the next query.
	if err := rows.Close(); err != nil {
		return access.Topology{}, fmt.Errorf("members: %w", err)
	}
	flows, err := openFamilyFlowsTx(ctx, q, "")
	if err != nil {
		return access.Topology{}, err
	}
	for _, f := range flows {
		t.Flows = append(t.Flows, access.StandingFlow{ID: f.ID, Family: f.Family, To: f.To, Kinds: slices.Clone(f.Kinds)})
	}
	return t, nil
}

// FencedFamily is one fenced family as the family page and the CLI list it.
type FencedFamily struct {
	Name      string         `json:"name"`
	Isolation core.Isolation `json:"isolation"`
	// Members are its members' fences, sorted by project.
	Members   []Fence      `json:"members"`
	Flows     []FamilyFlow `json:"flows,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// FamilyFlow is one standing flow: content of Family may be written into To,
// for Kinds. EndedAt is nil while it is open.
type FamilyFlow struct {
	ID        string     `json:"id"`
	Family    string     `json:"family"`
	To        string     `json:"to"`
	Kinds     []string   `json:"kinds"`
	ChangeID  string     `json:"change_id"`
	CreatedAt time.Time  `json:"created_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// FencedFamilies returns every fenced family, by name, each with its members'
// fences and its open standing flows.
func FencedFamilies(ctx context.Context, db *sql.DB) ([]FencedFamily, error) {
	out, err := fencedFamiliesTx(ctx, db, "")
	if err != nil {
		return nil, fmt.Errorf("store.FencedFamilies: %w", err)
	}
	return out, nil
}

// FencedFamilyByName returns the fenced family name. found is false when no
// fenced family has that name.
func FencedFamilyByName(ctx context.Context, db *sql.DB, name string) (FencedFamily, bool, error) {
	out, err := fencedFamiliesTx(ctx, db, name)
	if err != nil {
		return FencedFamily{}, false, fmt.Errorf("store.FencedFamilyByName: %w", err)
	}
	if len(out) == 0 {
		return FencedFamily{}, false, nil
	}
	return out[0], true, nil
}

// fencedFamiliesTx lists the fenced families (only name, when it is set).
func fencedFamiliesTx(ctx context.Context, q rowQuerier, name string) ([]FencedFamily, error) {
	out, err := fencedFamilyRowsTx(ctx, q, name)
	if err != nil {
		return nil, err
	}
	for i := range out {
		members, err := familyMembersTx(ctx, q, out[i].Name)
		if err != nil {
			return nil, err
		}
		for _, m := range members {
			f, err := fenceOfTx(ctx, q, m)
			if err != nil {
				return nil, err
			}
			out[i].Members = append(out[i].Members, f)
		}
		if out[i].Flows, err = openFamilyFlowsTx(ctx, q, out[i].Name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fencedFamilyRowsTx reads the fenced_families rows (only name, when it is
// set), by name. Its rows close before the caller's next query: the pool has
// one connection.
func fencedFamilyRowsTx(ctx context.Context, q rowQuerier, name string) ([]FencedFamily, error) {
	query := `SELECT name, isolation, created_at, updated_at FROM fenced_families`
	var args []any
	if name != "" {
		query += ` WHERE name = ?`
		args = append(args, name)
	}
	rows, err := q.QueryContext(ctx, query+` ORDER BY name`, args...)
	if err != nil {
		return nil, fmt.Errorf("families: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []FencedFamily
	for rows.Next() {
		var (
			f                FencedFamily
			level            string
			created, updated string
		)
		if err := rows.Scan(&f.Name, &level, &created, &updated); err != nil {
			return nil, fmt.Errorf("families: %w", err)
		}
		f.Isolation = core.Isolation(level)
		if f.CreatedAt, err = core.ParseTime(created); err != nil {
			return nil, fmt.Errorf("family %s created_at: %w", f.Name, err)
		}
		if f.UpdatedAt, err = core.ParseTime(updated); err != nil {
			return nil, fmt.Errorf("family %s updated_at: %w", f.Name, err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("families: %w", err)
	}
	return out, nil
}

// familyMembersTx returns family's members, sorted.
func familyMembersTx(ctx context.Context, q rowQuerier, family string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT project_slug FROM fenced_family_members WHERE family = ? ORDER BY project_slug`, family)
	if err != nil {
		return nil, fmt.Errorf("members of %s: %w", family, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, fmt.Errorf("members of %s: %w", family, err)
		}
		out = append(out, slug)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("members of %s: %w", family, err)
	}
	return out, nil
}

// fencedFamilyNameTaken reports whether a fenced family is named name: the
// open-family writers refuse such a name, so a family name is unique across
// both stores.
func fencedFamilyNameTaken(ctx context.Context, q rowQuerier, name string) (bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT 1 FROM fenced_families WHERE name = ? LIMIT 1`, name)
	if err != nil {
		return false, fmt.Errorf("fenced family %s: %w", name, err)
	}
	defer func() { _ = rows.Close() }()
	found := rows.Next()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("fenced family %s: %w", name, err)
	}
	return found, nil
}

// fencedMembersAmong returns the slugs among slugs that are a fenced family's
// members, in the order given: the open-family writers refuse them, so a
// fenced member belongs to no other family.
func fencedMembersAmong(ctx context.Context, q rowQuerier, slugs []string) ([]string, error) {
	var out []string
	for _, slug := range slugs {
		f, err := fenceOfTx(ctx, q, strings.TrimSpace(slug))
		if err != nil {
			return nil, err
		}
		if f.Family != "" {
			out = append(out, f.Project)
		}
	}
	return out, nil
}

// FamilyFlows returns family's standing flows, open and ended, oldest first.
func FamilyFlows(ctx context.Context, db *sql.DB, family string) ([]FamilyFlow, error) {
	out, err := familyFlowsTx(ctx, db, `WHERE family = ? ORDER BY created_at, id`, family)
	if err != nil {
		return nil, fmt.Errorf("store.FamilyFlows: %w", err)
	}
	return out, nil
}

// openFamilyFlowsTx returns the open standing flows, of family only when it is
// set, by family then destination.
func openFamilyFlowsTx(ctx context.Context, q rowQuerier, family string) ([]FamilyFlow, error) {
	if family == "" {
		return familyFlowsTx(ctx, q, `WHERE ended_at IS NULL ORDER BY family, to_project`)
	}
	return familyFlowsTx(ctx, q, `WHERE ended_at IS NULL AND family = ? ORDER BY to_project`, family)
}

func familyFlowsTx(ctx context.Context, q rowQuerier, where string, args ...any) ([]FamilyFlow, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, family, to_project, kinds, change_id, created_at, ended_at
		FROM family_flows `+where, args...)
	if err != nil {
		return nil, fmt.Errorf("standing flows: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []FamilyFlow
	for rows.Next() {
		var (
			f              FamilyFlow
			kinds, created string
			ended          sql.NullString
		)
		if err := rows.Scan(&f.ID, &f.Family, &f.To, &kinds, &f.ChangeID, &created, &ended); err != nil {
			return nil, fmt.Errorf("standing flows: %w", err)
		}
		if err := json.Unmarshal([]byte(kinds), &f.Kinds); err != nil {
			return nil, fmt.Errorf("standing flow %s kinds: %w", f.ID, err)
		}
		if f.CreatedAt, err = core.ParseTime(created); err != nil {
			return nil, fmt.Errorf("standing flow %s created_at: %w", f.ID, err)
		}
		if f.EndedAt, err = nullTimePtr(ended); err != nil {
			return nil, fmt.Errorf("standing flow %s ended_at: %w", f.ID, err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("standing flows: %w", err)
	}
	return out, nil
}

// StandingFlowCovers reports whether an open standing flow of family into
// dest carries kind ("" never does): what lets a plain member's write of that
// kind leave the family (CanWriteKind), and a proposal reach a fenced project
// outside it.
func StandingFlowCovers(ctx context.Context, db *sql.DB, family, dest, kind string) (bool, error) {
	ok, err := standingFlowCovers(ctx, db, family, dest, kind)
	if err != nil {
		return false, fmt.Errorf("store.StandingFlowCovers: %w", err)
	}
	return ok, nil
}

// standingFlowCovers is StandingFlowCovers over any read executor.
func standingFlowCovers(ctx context.Context, q rowQuerier, family, dest, kind string) (bool, error) {
	if family == "" || dest == "" || kind == "" {
		return false, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT 1 FROM family_flows, json_each(family_flows.kinds) k
		WHERE family = ? AND to_project = ? AND ended_at IS NULL AND k.value = ? LIMIT 1`, family, dest, kind)
	if err != nil {
		return false, fmt.Errorf("standing flow %s -> %s: %w", family, dest, err)
	}
	defer func() { _ = rows.Close() }()
	found := rows.Next()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("standing flow %s -> %s: %w", family, dest, err)
	}
	return found, nil
}
