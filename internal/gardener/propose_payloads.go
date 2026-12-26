package gardener

// The proposals a structured request files (ProposeOps): each kind's dedup key
// and payload, and what a split's projects may be called.
//
// The shapes are older than ProposeOps. Two interpreters that turned a
// sentence into proposals with a chat model wrote them first, and the
// proposals those filed are still in the queues of existing databases, so a
// change here is a change to what apply, undo and the console read there too
// (propose_stored_test.go holds both to the stored form). "source": "request"
// marks a proposal somebody asked for, as opposed to one a pass found.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// ErrIsolatedProject is returned for a split whose source is isolated. A split
// relocates the source's memories into new projects and leaves it with
// children, and isolation requires a standalone project -- so the fence has to
// come down before the split, not after.
var ErrIsolatedProject = errors.New("gardener: project is isolated")

// requestKindList renders core.MemoryKinds for a refusal that names a kind, so
// its vocabulary follows the enum instead of a hand-written copy.
func requestKindList() string {
	parts := make([]string, len(core.MemoryKinds))
	for i, k := range core.MemoryKinds {
		parts[i] = string(k)
	}
	return strings.Join(parts, ", ")
}

func projectLabel(project string) string {
	if project == "" {
		return "global"
	}
	return project
}

// ReprojectKey is the dedup key of a move: the memory and where it goes, so
// two moves of one memory are two questions. The key named the memory alone
// before; what a row says it asked is its payload's id and to (moveLog), which
// reads both forms the same.
func ReprojectKey(memoryID, to string) string { return "reproject:" + memoryID + ":" + to }

// reprojectDraft is the proposal that moves m to project to.
func reprojectDraft(m core.Memory, to, reason, text string) (kind, key string, payload map[string]any) {
	return store.ProposalReproject, ReprojectKey(m.ID, to), map[string]any{
		"id": m.ID, "name": m.Name, "from": m.Project, "to": to,
		"rationale": strings.TrimSpace(reason), "source": "request", "request_text": text,
	}
}

// rekindDraft is the proposal that changes m's kind to to.
func rekindDraft(m core.Memory, to core.MemoryKind, reason, text string) (kind, key string, payload map[string]any) {
	return store.ProposalRekind, "rekind:" + m.ID + ":" + string(to), map[string]any{
		"id": m.ID, "name": m.Name, "project": m.Project,
		"from": string(m.Kind), "to": string(to),
		"rationale": strings.TrimSpace(reason), "source": "request", "request_text": text,
	}
}

// mergeDraft is the proposal that supersedes drop by keep. Its key is the
// dedup pass's own (mergeKey), so a pair is proposed once whoever finds it.
func mergeDraft(keep, drop core.Memory, text string) (kind, key string, payload map[string]any) {
	return store.ProposalMerge, mergeKey(keep.ID, drop.ID), map[string]any{
		"keep":         requestBrief(keep),
		"drop":         requestBrief(drop),
		"source":       "request",
		"request_text": text,
	}
}

// archiveDraft is the proposal that archives target. A request that gives no
// reason is recorded as "requested".
func archiveDraft(target core.Memory, reason, text string) (kind, key string, payload map[string]any) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "requested"
	}
	return store.ProposalArchive, "archive:" + target.ID, map[string]any{
		"id": target.ID, "name": target.Name, "project": target.Project,
		"kind": string(target.Kind), "description": target.Description,
		"reason": reason, "source": "request", "request_text": text,
	}
}

// consolidateDraft is the proposal that writes one new memory (name, kind,
// description, body) and supersedes every source by it. The new memory lives
// with its sources: in the project of the first source that has one, the
// global scope when every source is global (consolidateProject).
func consolidateDraft(name, kind, description, body string, sources []core.Memory, text string) (string, string, map[string]any) {
	srcObjs := make([]map[string]any, 0, len(sources))
	srcIDs := make([]string, 0, len(sources))
	for _, m := range sources {
		srcObjs = append(srcObjs, map[string]any{"id": m.ID, "name": m.Name})
		srcIDs = append(srcIDs, m.ID)
	}
	slices.Sort(srcIDs) // canonical key regardless of source order
	return store.ProposalConsolidate, "consolidate:" + strings.Join(srcIDs, "|"), map[string]any{
		"name": name, "kind": kind, "project": consolidateProject(sources),
		"description": strings.TrimSpace(description), "body": body,
		"sources": srcObjs, "source": "request", "request_text": text,
	}
}

// consolidateProject is the project a consolidated memory is written to: the
// first source's that is not the global scope, "" (global) when all are.
func consolidateProject(sources []core.Memory) string {
	for _, m := range sources {
		if m.Project != "" {
			return m.Project
		}
	}
	return ""
}

// requestBrief is the compact memory descriptor embedded in a merge payload,
// matching the shape the apply path and console card read (see memoryBrief).
func requestBrief(m core.Memory) map[string]any {
	return map[string]any{
		"id": m.ID, "name": m.Name, "project": m.Project,
		"description": m.Description, "kind": string(m.Kind),
	}
}

// splitSourceFence refuses a split of a source that is isolated, wrapping
// ErrIsolatedProject. An isolated source is excluded entirely: every
// assignment a split could produce moves one of its memories out of the
// fence, and the setup proposal would hand it a family and children. A fenced
// family's member, plain or compartment, is one too: the children a split
// creates stand outside the family until the owner attaches them, so every
// move into one would be a release (store.RelocationReleases). Its children
// stay in the family by being attached first, as members.
func (s *Service) splitSourceFence(ctx context.Context, source string) error {
	fence, err := store.FenceOf(ctx, s.db, source)
	if err != nil {
		return err
	}
	if fence.Family != "" {
		return fmt.Errorf("%w: %s is a member of fenced family %s -- the projects a split "+
			"creates would stand outside the family: the owner attaches new projects to the family first, then memories "+
			"move between its members", ErrIsolatedProject, source, fence.Family)
	}
	if iso := fence.Outer; iso.FencesOutbound() {
		return fmt.Errorf("%w: %s is %s -- set it back to open to split it", ErrIsolatedProject, source, iso)
	}
	return nil
}

// splitPlanSlug is the plan a split's proposals share, so they review as one
// batch.
func splitPlanSlug(source string) string { return "split-" + source }

// splitSetupKey is the dedup key of a split's setup proposal.
func splitSetupKey(source string) string { return "split:" + source }

// splitSetupPayload is the setup proposal of a split: the child projects and
// the shared parent to create, the family that links them, and the source to
// retire. children and shared are validateSplitTargets' output.
func splitSetupPayload(source string, children []splitTarget, shared splitTarget, planSlug, text string) map[string]any {
	sharedObj := map[string]any{}
	if shared.slug != "" {
		sharedObj = map[string]any{"slug": shared.slug, "label": shared.label}
	}
	childObjs := make([]any, 0, len(children))
	for _, c := range children {
		childObjs = append(childObjs, map[string]any{"slug": c.slug, "label": c.label})
	}
	return map[string]any{
		"source_project": source, "children": childObjs, "shared": sharedObj,
		"family": shared.slug, "retire_source": true, "plan": planSlug,
		"source": "request", "request_text": text,
	}
}

// splitMovePayload is one memory's move in a split: a reproject out of the
// source into one of the split's targets, tagged with the split's plan.
func splitMovePayload(mem core.Memory, source, to, rationale, planSlug, text string) map[string]any {
	return map[string]any{
		"id": mem.ID, "name": mem.Name, "from": source, "to": to,
		"rationale": strings.TrimSpace(rationale), "plan": planSlug,
		"source": "request", "request_text": text,
	}
}

// splitTarget is one project the split creates (a child or the shared parent).
type splitTarget struct{ slug, label string }

// splitPlan is the projects a split creates, before validateSplitTargets.
type splitPlan struct {
	Children []splitTarget
	Shared   splitTarget
}

// validateSplitTargets normalizes and validates the split's child/shared projects
// and returns the cleaned children, the shared parent, and the set of valid target
// slugs (children + shared). It errors if there are not at least two distinct
// children, or if any target slugifies to the source (a memory cannot be split
// back into the project being emptied).
//
// A blank slug names no project: it is dropped before it is slugified, since
// core.Slugify answers "untitled" for an empty string and an omitted shared
// parent ("shared": {}) used to become a project of that name.
func validateSplitTargets(plan splitPlan, source string) ([]splitTarget, splitTarget, map[string]bool, error) {
	targets := map[string]bool{}
	children := make([]splitTarget, 0, len(plan.Children))
	for _, c := range plan.Children {
		slug := splitSlug(c.slug)
		if slug == "" || targets[slug] {
			continue
		}
		if slug == source {
			return nil, splitTarget{}, nil, fmt.Errorf("child project %q is the source project", slug)
		}
		label := strings.TrimSpace(c.label)
		if label == "" {
			label = slug
		}
		children = append(children, splitTarget{slug: slug, label: label})
		targets[slug] = true
	}
	if len(children) < 2 {
		return nil, splitTarget{}, nil, fmt.Errorf("a split needs at least two child projects (got %d)", len(children))
	}

	var shared splitTarget
	if slug := splitSlug(plan.Shared.slug); slug != "" && slug != source && !targets[slug] {
		label := strings.TrimSpace(plan.Shared.label)
		if label == "" {
			label = slug
		}
		shared = splitTarget{slug: slug, label: label}
		targets[slug] = true
	}
	return children, shared, targets, nil
}

// splitSlug is a split target's slug as given, normalized: "" for a blank one
// (which core.Slugify would turn into "untitled").
func splitSlug(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	return core.Slugify(raw)
}
