package retrieve

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The rule for whose memories enter whose briefing beyond the project's own:
// the shared parent's, the siblings' and the global ones. The assembler asks
// it about one project, from the database; the console's reach and ledger ask
// it about every project at once, from one map (MemoryFlows). Both go through
// the functions here, so a figure over the memories a session could have had
// cannot disagree with what a briefing gives.

// familyReader is what the rule reads.
type familyReader interface {
	parent(ctx context.Context, project string) (string, error)
	siblings(ctx context.Context, project string) ([]string, error)
	fence(ctx context.Context, project string) (store.Fence, error)
	canRead(ctx context.Context, caller, target string) (bool, error)
}

// dbFamilies reads one project at a time.
type dbFamilies struct{ db *sql.DB }

func (f dbFamilies) parent(ctx context.Context, project string) (string, error) {
	p, ok, err := store.ProjectBySlug(ctx, f.db, project)
	if err != nil || !ok {
		return "", err
	}
	return p.ParentSlug, nil
}

func (f dbFamilies) siblings(ctx context.Context, project string) ([]string, error) {
	return store.SiblingProjects(ctx, f.db, project)
}

func (f dbFamilies) fence(ctx context.Context, project string) (store.Fence, error) {
	return store.FenceOf(ctx, f.db, project)
}

func (f dbFamilies) canRead(ctx context.Context, caller, target string) (bool, error) {
	return store.CanRead(ctx, f.db, caller, target)
}

// mapFamilies reads a map of them all.
type mapFamilies struct{ m store.FamilyMap }

func (f mapFamilies) parent(_ context.Context, project string) (string, error) {
	return f.m.Parent(project), nil
}

func (f mapFamilies) siblings(_ context.Context, project string) ([]string, error) {
	return f.m.Siblings(project), nil
}

func (f mapFamilies) fence(_ context.Context, project string) (store.Fence, error) {
	return f.m.Fence(project), nil
}

func (f mapFamilies) canRead(ctx context.Context, caller, target string) (bool, error) {
	return f.m.CanRead(ctx, caller, target), nil
}

// parentScope is the extra project whose active memories, of every kind, are
// folded into project's briefing: its shared parent, when set and the
// IncludeParentMemories knob is on (the default). It is a no-op (nil) for the
// global scope or a project with no parent. Kept small on purpose -- a child
// inherits its parent's shared memories, not its siblings' platform-specific
// ones (those cross over only via siblingFindings/siblingMemories).
func parentScope(ctx context.Context, r familyReader, project string, cfg config.Briefing) ([]string, error) {
	if project == "" || !cfg.IncludeParentMemories {
		return nil, nil
	}
	parent, err := r.parent(ctx, project)
	if err != nil || parent == "" {
		return nil, err
	}
	// The isolation fence applies to the parent link like every other family
	// surface: an isolated project neither folds a parent's memories into its
	// own scope nor lends its own to one.
	return familyPeers(ctx, r, project, []string{parent})
}

// siblingScope is the family members whose active memories, of the kinds
// crossesToSiblings names, may fill project's "Sibling memories" section
// (IncludeSiblingMemories, default off). Slugs already folded into the main
// scope (the shared parent) are skipped so nothing renders twice, and the
// isolation fence drops family members in either direction (familyPeers).
func siblingScope(ctx context.Context, r familyReader, project string, already []string, cfg config.Briefing) ([]string, error) {
	if !cfg.IncludeSiblingMemories {
		return nil, nil
	}
	siblings, err := r.siblings(ctx, project)
	if err != nil || len(siblings) == 0 {
		return nil, err
	}
	siblings, err = familyPeers(ctx, r, project, siblings)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(siblings, func(slug string) bool { return slices.Contains(already, slug) }), nil
}

// crossesToSiblings reports whether a sibling's memory of kind may enter a
// briefing: a sibling's constraints and stages bind its own sessions, not this
// one.
func crossesToSiblings(kind core.MemoryKind) bool {
	return kind != core.KindConstraint && kind != core.KindStage
}

// MemoryFlows is which projects' sessions a memory reaches beyond its own
// project's, for every project at once, under cfg: the briefing's rule read
// backwards. It reads the families through db, in two statements.
func MemoryFlows(ctx context.Context, db *sql.DB, cfg config.Briefing) (store.MemoryFlows, error) {
	m, err := store.LoadFamilyMap(ctx, db)
	if err != nil {
		return store.MemoryFlows{}, fmt.Errorf("retrieve.MemoryFlows: %w", err)
	}
	var out store.MemoryFlows
	r := mapFamilies{m}
	for _, project := range m.Projects() {
		global, err := r.canRead(ctx, project, "")
		if err != nil {
			return store.MemoryFlows{}, fmt.Errorf("retrieve.MemoryFlows: %w", err)
		}
		if !global {
			out.NoGlobal = append(out.NoGlobal, project)
		}
		parents, err := parentScope(ctx, r, project, cfg)
		if err != nil {
			return store.MemoryFlows{}, fmt.Errorf("retrieve.MemoryFlows: %w", err)
		}
		for _, from := range parents {
			out.Edges = append(out.Edges, store.MemoryFlow{From: from, To: project, Rules: true})
		}
		siblings, err := siblingScope(ctx, r, project, parents, cfg)
		if err != nil {
			return store.MemoryFlows{}, fmt.Errorf("retrieve.MemoryFlows: %w", err)
		}
		for _, from := range siblings {
			out.Edges = append(out.Edges, store.MemoryFlow{From: from, To: project})
		}
	}
	return out, nil
}
