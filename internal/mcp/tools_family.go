package mcp

// family_change (plan family-fences-board-warrants, FF3; owner answer F7): a
// restricted account whose family-shaped entry sets tighten: true previews and
// confirms pure tightenings of its own family -- fencing it, a tighter level,
// a plain member made a compartment (or a compartment made tighter), the end
// of a standing flow -- through store.PreviewFamilyChange and
// store.ApplyFamilyChange, the confirm carrying the preview hash. A release
// (anything that lets content reach a place it could not before) is the
// owner's, in the console: it is refused here, and the store refuses it again
// for any decider but the owner.
//
// The tool is not part of the catalog (Catalog, ToolCount): a server
// registers it only when its config lets an account tighten
// (Config.OfferFamilyChange), and offers it -- tools/list and tools/call alike
// (exposedTools) -- only to such an account, while the family_fences feature
// is on. Every other install's tool surface, doctor lines and documented
// catalog are exactly as before.
//
// Its answers carry fixed fields, never a member's slug or a parent link: the
// account may not reach every member of its family, and a preview's effects
// name them all. Counts stand in for them.

import (
	"context"
	"errors"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

// FamilyChangeTool is the tool's name.
const FamilyChangeTool = "family_change"

// Its actions.
const (
	familyActionPreview = "preview"
	familyActionConfirm = "confirm"
)

// familyTightenKinds are the change kinds the tool takes: those a pure
// tightening can be. Whether one is (a role or level change can loosen too) is
// the preview's to say.
var familyTightenKinds = []string{store.FamilyChangeFence, store.FamilyChangeLevel, store.FamilyChangeRole,
	store.FamilyChangeFlowEnd}

// familyDecidedByPrefix opens a family change's decided_by for an account's
// confirm: an OS account name never holds ':', so "account:<label>" never
// reads as store.FamilyDecidedByOwner, whatever the account is called.
const familyDecidedByPrefix = "account:"

func familyChangeTool() mcp.Tool {
	return mcp.NewTool(FamilyChangeTool, hintSet(),
		mcp.WithDescription("Preview, then confirm, a pure tightening of the fenced family this account's entry names: "+
			"fence the family (kind fence, with level), make its level tighter (kind level, with level), make a plain "+
			"member a compartment or a compartment tighter (kind role, with project and own), or end a standing flow "+
			"(kind flow_end, with flow). Call it with action=preview first: the answer carries the change's hash and "+
			"what it moves, in counts. Then call it again with action=confirm, the same change and that hash; the "+
			"change is applied only while its effects still hash to it. A change that lets content reach a place it "+
			"could not reach before -- a release -- is refused: releases are the owner's, in the console."),
		mcp.WithString("action", mcp.Required(), mcp.Enum(familyActionPreview, familyActionConfirm),
			mcp.Description("preview: report the change and its hash, changing nothing; confirm: apply it with hash")),
		mcp.WithString("kind", mcp.Required(), mcp.Enum(familyTightenKinds...),
			mcp.Description("the change: fence, level, role or flow_end")),
		mcp.WithString("family", mcp.Description("the fenced family; defaults to the one this account's entry names, "+
			"the only one it may tighten")),
		mcp.WithString("level", enumOf([]core.Isolation{core.IsolationConfidential, core.IsolationSealed}),
			mcp.Description("fence and level: the family's level")),
		mcp.WithString("project", mcp.Description("role: the member whose role changes")),
		mcp.WithString("own", enumOf(core.Isolations),
			mcp.Description("role: the member's own isolation -- confidential or sealed makes it a compartment at that level")),
		mcp.WithString("flow", mcp.Description("flow_end: the standing flow's id")),
		mcp.WithString("hash", mcp.Description("confirm: the hash the preview answered")),
	)
}

// offerFamilyChange drops family_change from tools unless the caller may use
// it: a restricted account whose entry may tighten its family, while the
// family_fences feature is on. Every other caller -- the owner included --
// sees the list without it, and a call to it is refused as an unknown tool.
func (s *Server) offerFamilyChange(ctx context.Context, tools []mcp.Tool) []mcp.Tool {
	if !s.cfg.OfferFamilyChange {
		return tools
	}
	if _, ok := access.TightenFamily(ctx); ok && features.Enabled(s.effectiveFeatures(ctx), features.FamilyFences) {
		return tools
	}
	out := make([]mcp.Tool, 0, len(tools))
	for _, t := range tools {
		if t.Name != FamilyChangeTool {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) handleFamilyChange(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = FamilyChangeTool
	// The tool filter already hides it from everyone else; this is the same
	// rule, held where the change is made.
	family, ok := access.TightenFamily(ctx)
	if !ok || !features.Enabled(s.effectiveFeatures(ctx), features.FamilyFences) {
		return errResult(tool, errors.New("not available to this connection: only a restricted account whose entry may "+
			"tighten its family confirms family changes, while family fences are on"))
	}
	account := access.AccountOf(ctx)
	if named := argString(req, "family"); named != "" && named != family {
		return errResult(tool, fmt.Errorf("account %s tightens only family %s, the one its entry names", account, family))
	}
	change := store.FamilyChange{
		Kind: argString(req, "kind"), Family: family, Project: argString(req, "project"),
		Level: core.Isolation(argString(req, "level")), Own: core.Isolation(argString(req, "own")), Flow: argString(req, "flow"),
	}
	now := s.now()
	preview, err := store.PreviewFamilyChange(ctx, s.cfg.DB, change, now)
	if err != nil {
		return errResult(tool, familyChangeError(family, err))
	}
	if preview.Effects.Release {
		return errResult(tool, fmt.Errorf("this %s change is a release -- it lets content reach a place it could not "+
			"reach before -- and releases are the owner's: the owner applies it in the console", change.Kind))
	}
	answer := map[string]any{
		"action": argString(req, "action"), "family": family, "kind": preview.Effects.Change.Kind,
		"hash": preview.Hash, "release": false,
		"fences_moved": len(preview.Effects.Fences), "flows_ended": len(preview.Effects.EndsFlows),
		"parents_detached": len(preview.Effects.DetachesParents), "blocked": preview.Effects.Blocked(),
	}
	if argString(req, "action") != familyActionConfirm {
		answer["next"] = "confirm with family_change action=confirm, the same change and this hash"
		return jsonResult(answer)
	}
	hash := argString(req, "hash")
	if hash == "" {
		return errResult(tool, errors.New("hash is required to confirm: preview the change first (action=preview) and "+
			"confirm with the hash it answered"))
	}
	if preview.Effects.Blocked() {
		return errResult(tool, errors.New("the change is blocked by parent links across the family's fence: the owner "+
			"settles those first"))
	}
	rec, err := store.ApplyFamilyChange(ctx, s.cfg.DB, change, store.FamilyDecision{
		Hash: hash, Proof: store.FamilyProofConfirm, DecidedBy: familyDecidedByPrefix + account,
		PasskeyRequired: access.PeerAuthenticated(ctx),
	}, now)
	if err != nil {
		return errResult(tool, familyChangeError(family, err))
	}
	answer["applied"], answer["change_id"], answer["at"] = true, rec.ID, rec.At
	return jsonResult(answer)
}

// familyChangeError is the store's refusal of a change as the account reads
// it: the rule, never a project outside what it named (a member of another
// family, a parent link), which a preview of its whole family could name.
func familyChangeError(family string, err error) error {
	switch {
	case errors.Is(err, store.ErrFamilyMember):
		return fmt.Errorf("a project of family %s already belongs to another fenced family: the owner settles that in "+
			"the console", family)
	case errors.Is(err, store.ErrFamilyChangeBlocked):
		return errors.New("the change is blocked by parent links across the family's fence: the owner settles those first")
	case errors.Is(err, store.ErrFamilyChangeMoved):
		return errors.New("the family changed since that preview, so its hash no longer matches: preview it again " +
			"and confirm the new hash")
	case errors.Is(err, store.ErrFamilyProof):
		return errors.New("this change is a release, and releases are the owner's: the owner applies it in the console")
	case errors.Is(err, store.ErrFamilyNotFound):
		return fmt.Errorf("family %s is not fenced: fence it first (kind fence)", family)
	}
	return err
}
