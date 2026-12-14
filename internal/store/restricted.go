package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// OpenProjectSlugs returns the slug of every registered project whose isolation
// is open, sorted: the reach the peer_auth transport hands a restricted local
// account for one request (access.View.WithOpenProjects), which then drops the
// locked ones. A project in any other state -- confidential, sealed, or a value
// this build does not know -- is left out, so an unknown state fails closed.
func OpenProjectSlugs(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT slug FROM projects WHERE isolation = ? ORDER BY slug`,
		string(core.IsolationOpen))
	if err != nil {
		return nil, fmt.Errorf("store.OpenProjectSlugs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, fmt.Errorf("store.OpenProjectSlugs: %w", err)
		}
		out = append(out, slug)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.OpenProjectSlugs: %w", err)
	}
	return out, nil
}

// RestrictedReachStates is the registered projects a restricted account's
// reach is drawn from for one request (access.View.WithReachStates): the
// slugs that present open to the outside, and those that present confidential
// or sealed (Fenced), each sorted, and the fence topology at the request. A
// project presents its fence's Outer level (FenceOf): a fenced family's plain
// member presents its family's level, so it is in Fenced, where no bare,
// exclude or multi-project only entry reaches it. With no fenced family that
// is every project's own isolation, as before. A project in a state this
// build does not know is in neither list, so it fails closed.
type RestrictedReachStates struct {
	Open     []string
	Fenced   []string
	Topology access.Topology
	// Sealed are the registered projects whose own isolation is sealed,
	// sorted: no tab grant ever reaches one (plan dispatcher-hub, DA-T3).
	Sealed []string
}

// States is s as the access layer draws a reach from it, with the
// family_fences feature's state (familyFences).
func (s RestrictedReachStates) States(familyFences bool) access.ReachStates {
	return access.ReachStates{Open: s.Open, Fenced: s.Fenced, Topology: s.Topology, Sealed: s.Sealed,
		FamilyFences: familyFences}
}

// ReachProjects loads RestrictedReachStates: the projects' states in one
// query, then the fence topology (FenceTopology). It reads through the read
// pool (readHandle): under peer_auth the socket's edge loads a restricted
// account's reach on every request before the route runs, and must not wait
// for a write on the writer.
func ReachProjects(ctx context.Context, db *sql.DB) (RestrictedReachStates, error) {
	const op = "store.ReachProjects"
	db = readHandle(db)
	out, err := reachStates(ctx, db)
	if err != nil {
		return RestrictedReachStates{}, fmt.Errorf("%s: %w", op, err)
	}
	if out.Topology, err = fenceTopologyTx(ctx, db); err != nil {
		return RestrictedReachStates{}, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// reachStates reads the registered projects' Outer levels. Its rows close
// before the caller's next query: the pool has one connection.
func reachStates(ctx context.Context, db *sql.DB) (RestrictedReachStates, error) {
	rows, err := db.QueryContext(ctx, `SELECT p.slug, p.isolation, COALESCE(m.family, ''), COALESCE(f.isolation, '')
		FROM projects p
		LEFT JOIN fenced_family_members m ON m.project_slug = p.slug
		LEFT JOIN fenced_families f ON f.name = m.family
		WHERE p.isolation IN (?, ?, ?) ORDER BY p.slug`,
		string(core.IsolationOpen), string(core.IsolationConfidential), string(core.IsolationSealed))
	if err != nil {
		return RestrictedReachStates{}, err
	}
	defer func() { _ = rows.Close() }()
	var out RestrictedReachStates
	for rows.Next() {
		var slug, own, family, level string
		if err := rows.Scan(&slug, &own, &family, &level); err != nil {
			return RestrictedReachStates{}, err
		}
		if family != "" && !core.Isolation(level).FencesOutbound() {
			// A member whose family row is gone: never read as open (fenceOfTx).
			return RestrictedReachStates{}, fmt.Errorf("project %q is a member of fenced family %q, which has no level", slug, family)
		}
		if core.Isolation(own) == core.IsolationSealed {
			out.Sealed = append(out.Sealed, slug)
		}
		if deriveFence(slug, core.Isolation(own), family, core.Isolation(level)).Outer == core.IsolationOpen {
			out.Open = append(out.Open, slug)
		} else {
			out.Fenced = append(out.Fenced, slug)
		}
	}
	if err := rows.Err(); err != nil {
		return RestrictedReachStates{}, err
	}
	return out, nil
}
