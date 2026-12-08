package store

// Family changes as releases (FF1 section 3, as G1 answered it): every change
// to a fenced family -- fence one, attach or detach a member, change a
// member's role or the family's level, add or end a standing flow, unfence --
// is previewed, then applied with a proof bound to the preview.
//
// PreviewFamilyChange mutates nothing. Its effects say, by unit and never by
// item, what the change does: the fences that move, the reach that opens or
// closes, the open-family memberships and parent links it drops, the
// children that block it, and the standing flows it ends. Their canonical
// form (RFC 8785) hashed with SHA-256 is the preview hash, and the passkey's
// challenge when one signs. ApplyFamilyChange recomputes the effects inside
// its transaction and refuses when their hash differs from the one the
// decider approved: the world moved.
//
// The proof (R1, F7): a change that lets content reach a place it could not
// reach before is a release -- attach, detach, compartment to plain, a looser
// level, a standing flow, unfence, or any change whose reach opens -- and is
// the owner's alone: with peer_auth on it takes the owner's approver passkey,
// and without it today's loosen proof (the surface refuses an agent's process,
// then the owner confirms). A pure tightening -- fencing a family, a tighter
// level, plain to compartment, ending a flow -- takes a confirm carrying the
// preview hash, from the owner or from whoever the surface lets confirm it
// (the owner's agents, a configured dispatcher account): decided_by records
// who.
//
// The store records and checks; it verifies no passkey assertion (the
// approver ceremony does, internal/approval) and records no event (the
// surface that applies a change records family.changed).

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/validate"
)

// Family change kinds.
const (
	// FamilyChangeFence fences a family: an open family of that name moves
	// out of the project_families setting, with any Members added; or a new
	// family is made of Members. Members that are open join as plain
	// members, fenced ones as compartments at their own level.
	FamilyChangeFence = "fence"
	// FamilyChangeAttach attaches Project, as a plain member (Own open) or a
	// compartment at Own.
	FamilyChangeAttach = "attach"
	// FamilyChangeDetach detaches Project. It leaves at the level it
	// presented (its Outer), never open: loosening it afterwards is today's
	// loosen.
	FamilyChangeDetach = "detach"
	// FamilyChangeRole sets Project's own isolation: open makes it a plain
	// member, confidential or sealed a compartment at that level.
	FamilyChangeRole = "role"
	// FamilyChangeLevel sets the family's level.
	FamilyChangeLevel = "level"
	// FamilyChangeFlowAdd opens a standing flow of the family into Project,
	// for Kinds (access.FlowKinds).
	FamilyChangeFlowAdd = "flow_add"
	// FamilyChangeFlowEnd ends the standing flow Flow.
	FamilyChangeFlowEnd = "flow_end"
	// FamilyChangeUnfence dissolves the family: every member leaves at the
	// level it presented, as a detach does, and every standing flow ends.
	FamilyChangeUnfence = "unfence"
)

// FamilyChangeKinds is the canonical family change kind set.
var FamilyChangeKinds = []string{FamilyChangeFence, FamilyChangeAttach, FamilyChangeDetach, FamilyChangeRole,
	FamilyChangeLevel, FamilyChangeFlowAdd, FamilyChangeFlowEnd, FamilyChangeUnfence}

// Family change proofs (family_changes.proof).
const (
	// FamilyProofPasskey is an approver passkey's assertion over the preview
	// hash: a release's proof under peer_auth.
	FamilyProofPasskey = "passkey"
	// FamilyProofConfirm is a confirm carrying the preview hash: a pure
	// tightening's proof, and a release's without peer_auth (today's loosen
	// proof).
	FamilyProofConfirm = "confirm"
)

// FamilyProofs is the canonical proof set.
var FamilyProofs = []string{FamilyProofPasskey, FamilyProofConfirm}

// FamilyDecidedByOwner is decided_by for the owner's decision. A release is
// decided by the owner alone.
const FamilyDecidedByOwner = "owner"

// The reach a change opens or closes (ReachChange).
const (
	ReachOpens  = "opens"
	ReachCloses = "closes"
)

// The outsiders a preview's reach is judged against, beside the family's
// members: any project outside the family at each level (an open one stands
// for the global scope too, which the matrix judges alike).
const (
	ReachOutsideOpen         = "outside:open"
	ReachOutsideConfidential = "outside:confidential"
	ReachOutsideSealed       = "outside:sealed"
)

const (
	// familyEffectsVersion versions the effects' canonical form.
	familyEffectsVersion = 1
	// familyMaxMembers bounds the members one change names.
	familyMaxMembers = 256
	// familyMaxDeciderBytes bounds decided_by and credential_id.
	familyMaxDeciderBytes = 255
	// familyHashPrefix opens a preview hash.
	familyHashPrefix = "sha256:"
)

var (
	// ErrInvalidFamilyChange is a family change or decision that does not
	// parse: an unknown kind, a missing or extra field, a bad name.
	ErrInvalidFamilyChange = errors.New("store: invalid family change")
	// ErrFamilyNoChange is a family change that would change nothing.
	ErrFamilyNoChange = errors.New("store: the family change changes nothing")
	// ErrFamilyChangeBlocked is a family change its effects block: children
	// a member's new fence would leave across a unit (BlockedBy).
	ErrFamilyChangeBlocked = errors.New("store: the family change is blocked")
	// ErrFamilyChangeMoved is a family change whose effects changed since the
	// preview the decider approved: nothing was written.
	ErrFamilyChangeMoved = errors.New("store: the family change's effects changed since its preview")
	// ErrFamilyProof is a decision whose proof does not cover the change: a
	// release decided by anyone but the owner, or without the passkey that
	// peer_auth requires.
	ErrFamilyProof = errors.New("store: the family change needs another proof")
	// ErrFamilyFlowExists is a standing flow into a project the family
	// already has an open flow into.
	ErrFamilyFlowExists = errors.New("store: the family already has an open standing flow there")
	// ErrFamilyFlowNotFound names no open standing flow of the family.
	ErrFamilyFlowNotFound = errors.New("store: no such open standing flow")
)

// FamilyChange is one change to a fenced family. Which fields it carries
// depends on Kind (FamilyChangeKinds); a field the kind does not take is
// refused, never ignored.
type FamilyChange struct {
	Kind   string `json:"kind"`
	Family string `json:"family"`
	// Project is the member an attach, detach or role names, and a
	// standing flow's destination (flow_add).
	Project string `json:"project,omitempty"`
	// Level is the family's level (fence, level): confidential or sealed.
	Level core.Isolation `json:"level,omitempty"`
	// Own is the member's own isolation (attach, role): open for a plain
	// member, confidential or sealed for a compartment at that level.
	Own core.Isolation `json:"own,omitempty"`
	// Members are the projects a fence adds, beside the members of an open
	// family of the same name.
	Members []string `json:"members,omitempty"`
	// Kinds are a standing flow's item kinds (flow_add).
	Kinds []string `json:"kinds,omitempty"`
	// Flow is the standing flow a flow_end ends.
	Flow string `json:"flow,omitempty"`
}

// subject is the project or flow the change names, for family_changes.
func (c FamilyChange) subject() string {
	if c.Kind == FamilyChangeFlowEnd {
		return c.Flow
	}
	return c.Project
}

// normalized returns c trimmed, its lists sorted and distinct, checked
// against what its kind takes.
func (c FamilyChange) normalized() (FamilyChange, error) {
	c.Kind, c.Family, c.Project, c.Flow = strings.TrimSpace(c.Kind), strings.TrimSpace(c.Family),
		strings.TrimSpace(c.Project), strings.TrimSpace(c.Flow)
	if !slices.Contains(FamilyChangeKinds, c.Kind) {
		return FamilyChange{}, fmt.Errorf("%w: kind %q: valid values are %s", ErrInvalidFamilyChange, c.Kind,
			strings.Join(FamilyChangeKinds, ", "))
	}
	if err := validate.Name(c.Family); err != nil {
		return FamilyChange{}, fmt.Errorf("%w: family: %w", ErrInvalidFamilyChange, err)
	}
	members := dedupeSlugs(c.Members)
	slices.Sort(members)
	c.Members = members
	if len(c.Members) == 0 {
		c.Members = nil
	}
	kinds := dedupeSlugs(c.Kinds)
	slices.Sort(kinds)
	c.Kinds = kinds
	if len(c.Kinds) == 0 {
		c.Kinds = nil
	}

	takes := map[string]bool{}
	switch c.Kind {
	case FamilyChangeFence:
		takes["level"], takes["members"] = true, true
	case FamilyChangeAttach, FamilyChangeRole:
		takes["project"], takes["own"] = true, true
	case FamilyChangeDetach:
		takes["project"] = true
	case FamilyChangeLevel:
		takes["level"] = true
	case FamilyChangeFlowAdd:
		takes["project"], takes["kinds"] = true, true
	case FamilyChangeFlowEnd:
		takes["flow"] = true
	}
	present := map[string]bool{"project": c.Project != "", "level": c.Level != "", "own": c.Own != "",
		"members": len(c.Members) > 0, "kinds": len(c.Kinds) > 0, "flow": c.Flow != ""}
	for _, field := range slices.Sorted(maps.Keys(present)) {
		if present[field] && !takes[field] {
			return FamilyChange{}, fmt.Errorf("%w: a %s change takes no %s", ErrInvalidFamilyChange, c.Kind, field)
		}
		// A fence's members are optional: an open family of its name may
		// supply them all.
		if !present[field] && takes[field] && field != "members" {
			return FamilyChange{}, fmt.Errorf("%w: a %s change names its %s", ErrInvalidFamilyChange, c.Kind, field)
		}
	}
	if c.Project != "" {
		if err := validate.Name(c.Project); err != nil {
			return FamilyChange{}, fmt.Errorf("%w: project: %w", ErrInvalidFamilyChange, err)
		}
	}
	if len(c.Members) > familyMaxMembers {
		return FamilyChange{}, fmt.Errorf("%w: %d members, at most %d", ErrInvalidFamilyChange, len(c.Members), familyMaxMembers)
	}
	for _, m := range c.Members {
		if err := validate.Name(m); err != nil {
			return FamilyChange{}, fmt.Errorf("%w: member %q: %w", ErrInvalidFamilyChange, m, err)
		}
	}
	if c.Level != "" && !c.Level.FencesOutbound() {
		return FamilyChange{}, fmt.Errorf("%w: level %q: valid values are %s, %s", ErrInvalidFamilyChange, c.Level,
			core.IsolationConfidential, core.IsolationSealed)
	}
	if c.Own != "" && !c.Own.Valid() {
		return FamilyChange{}, fmt.Errorf("%w: own isolation %q: valid values are %s", ErrInvalidFamilyChange, c.Own,
			isolationWords())
	}
	for _, k := range c.Kinds {
		if !slices.Contains(access.FlowKinds, k) {
			return FamilyChange{}, fmt.Errorf("%w: flow kind %q: valid values are %s", ErrInvalidFamilyChange, k,
				strings.Join(access.FlowKinds, ", "))
		}
	}
	return c, nil
}

func isolationWords() string {
	words := make([]string, len(core.Isolations))
	for i, iso := range core.Isolations {
		words[i] = string(iso)
	}
	return strings.Join(words, ", ")
}

// FenceChange is one project whose fence a change moves.
type FenceChange struct {
	Project string `json:"project"`
	Before  Fence  `json:"before"`
	After   Fence  `json:"after"`
}

// ReachChange is one reach a change opens or closes, by unit: whether From's
// sessions may read To's content (Read), and write into it (Write), as the
// matrix judges them with no grant and no standing flow. From and To are
// project slugs, a family's label (access.FamilyLabel) for its plain members
// that move alike, or an outsider (ReachOutside*).
type ReachChange struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Read  string `json:"read,omitempty"`
	Write string `json:"write,omitempty"`
}

// FamilyLeave is an open family a member leaves: a fenced family's member
// belongs to no other family.
type FamilyLeave struct {
	Project string `json:"project"`
	Family  string `json:"family"`
}

// ParentLink is one parent link: Child is parented to Parent.
type ParentLink struct {
	Child  string `json:"child"`
	Parent string `json:"parent"`
}

// FamilyChangeEffects is what a family change does, the part the preview hash
// covers: decisions, never volumes. Every list is sorted.
type FamilyChangeEffects struct {
	V      int          `json:"v"`
	Change FamilyChange `json:"change"`
	// Release reports a change that lets content reach a place it could not
	// reach before: the owner's alone, with the passkey under peer_auth.
	Release bool `json:"release"`
	// Fences are the projects whose fence moves.
	Fences []FenceChange `json:"fences,omitempty"`
	// Reach is the reach that opens or closes.
	Reach []ReachChange `json:"reach,omitempty"`
	// MovesOpenFamily reports a fence of an open family of the same name,
	// which leaves the project_families setting.
	MovesOpenFamily bool `json:"moves_open_family,omitempty"`
	// LeavesFamilies are the open families members leave.
	LeavesFamilies []FamilyLeave `json:"leaves_families,omitempty"`
	// DetachesParents are the parent links the change drops: a link that
	// would cross a unit, from a project whose fence moves.
	DetachesParents []ParentLink `json:"detaches_parents,omitempty"`
	// BlockedBy are the children a moving project's new fence would leave
	// across a unit: non-empty blocks the change, which writes nothing.
	// Re-parent them first.
	BlockedBy []ParentLink `json:"blocked_by,omitempty"`
	// EndsFlows are the standing flows the change ends.
	EndsFlows []string `json:"ends_flows,omitempty"`
}

// Blocked reports children that block the change.
func (e FamilyChangeEffects) Blocked() bool { return len(e.BlockedBy) > 0 }

// HomeCount is how many live conversations are homed in one project.
type HomeCount struct {
	Project string `json:"project"`
	Count   int    `json:"count"`
}

// FamilyChangeInfo is what a family change touches that the hash does not
// cover, because it moves while the owner decides without being a decision:
// the apply acts on it as it stands then.
type FamilyChangeInfo struct {
	// EndsGrants are the live grants whose target or source project changes
	// unit: the apply ends them (LeaseRevokedFamily).
	EndsGrants []string `json:"ends_grants,omitempty"`
	// Conversations are the live conversations homed in a project whose
	// fence moves, by home. Each is judged by the new topology at its next
	// request.
	Conversations []HomeCount `json:"conversations,omitempty"`
	// Copies is, for a detach, how many of the project's items (memories and
	// tasks) sessions homed elsewhere in the family wrote: the copies the
	// detach releases.
	Copies int `json:"copies,omitempty"`
}

// FamilyChangePreview is PreviewFamilyChange's answer.
type FamilyChangePreview struct {
	Effects FamilyChangeEffects `json:"effects"`
	// Hash is "sha256:<hex>" over the effects' canonical form: what a
	// decision carries (FamilyDecision.Hash) and a passkey signs.
	Hash string           `json:"hash"`
	Info FamilyChangeInfo `json:"info"`
}

// Proof is the proof the change takes: FamilyProofPasskey for a release
// when passkeyRequired (peer_auth on), FamilyProofConfirm otherwise.
func (p FamilyChangePreview) Proof(passkeyRequired bool) string {
	if p.Effects.Release && passkeyRequired {
		return FamilyProofPasskey
	}
	return FamilyProofConfirm
}

// FamilyDecision is a decider's approval of one previewed change.
type FamilyDecision struct {
	// Hash is the preview hash the decider approved.
	Hash string
	// Proof is FamilyProofPasskey or FamilyProofConfirm.
	Proof string
	// CredentialID is the approver credential whose assertion over Hash the
	// surface verified (passkey); "" for a confirm.
	CredentialID string
	// DecidedBy is who decided: FamilyDecidedByOwner, or the account or
	// session the surface names for a pure tightening.
	DecidedBy string
	// PasskeyRequired reports that a release takes the owner's passkey
	// (peer_auth on, R1).
	PasskeyRequired bool
}

// FamilyChangeRecord is one applied change (a family_changes row), with what
// its apply ended.
type FamilyChangeRecord struct {
	ID           string              `json:"id"`
	Family       string              `json:"family"`
	Kind         string              `json:"kind"`
	Subject      string              `json:"subject,omitempty"`
	Effects      FamilyChangeEffects `json:"effects"`
	Hash         string              `json:"hash"`
	Proof        string              `json:"proof"`
	CredentialID string              `json:"credential_id,omitempty"`
	DecidedBy    string              `json:"decided_by"`
	At           time.Time           `json:"at"`
	// Info is what the apply acted on beyond the effects; only
	// ApplyFamilyChange's answer carries it.
	Info FamilyChangeInfo `json:"info"`
}

// PreviewFamilyChange reports what change would do at now, mutating nothing.
// Blocking children are part of the effects, not an error (Blocked). Errors
// are reserved for what makes the question unanswerable: a change that does
// not parse (ErrInvalidFamilyChange), an unknown family or project
// (ErrFamilyNotFound, ErrProjectNotFound), a name or member already fenced
// (ErrFamilyExists, ErrFamilyMember), a change that changes nothing
// (ErrFamilyNoChange), or a standing flow that exists or does not
// (ErrFamilyFlowExists, ErrFamilyFlowNotFound).
func PreviewFamilyChange(ctx context.Context, db *sql.DB, change FamilyChange, now time.Time) (FamilyChangePreview, error) {
	p, _, err := previewFamilyChange(ctx, db, change, now)
	if err != nil {
		return FamilyChangePreview{}, fmt.Errorf("store.PreviewFamilyChange: %w", err)
	}
	return p, nil
}

// ApplyFamilyChange applies change as decision approved it, at now, in one
// transaction: it recomputes the effects there, refuses a moved world
// (ErrFamilyChangeMoved), a blocked change (ErrFamilyChangeBlocked) or a proof
// that does not cover the change (ErrFamilyProof), then writes the fence
// tables, the members' own isolation, the open families, the dropped parent
// links and the standing flows, ends the grants that change unit, and records
// the family_changes row. Nothing is written when it refuses.
func ApplyFamilyChange(ctx context.Context, db *sql.DB, change FamilyChange, decision FamilyDecision, now time.Time) (FamilyChangeRecord, error) {
	const op = "store.ApplyFamilyChange"
	if err := decision.check(); err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: %w", op, err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: begin: %w", op, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit

	p, plan, err := previewFamilyChange(ctx, tx, change, now)
	if err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: %w", op, err)
	}
	if p.Hash != decision.Hash {
		return FamilyChangeRecord{}, fmt.Errorf("%s: %w: approved %s, now %s", op, ErrFamilyChangeMoved, decision.Hash, p.Hash)
	}
	if p.Effects.Blocked() {
		return FamilyChangeRecord{}, fmt.Errorf("%s: %w: re-parent %s first", op, ErrFamilyChangeBlocked, parentLinkWords(p.Effects.BlockedBy))
	}
	if p.Effects.Release {
		if decision.DecidedBy != FamilyDecidedByOwner {
			return FamilyChangeRecord{}, fmt.Errorf("%s: %w: a release is the owner's decision", op, ErrFamilyProof)
		}
		if decision.PasskeyRequired && decision.Proof != FamilyProofPasskey {
			return FamilyChangeRecord{}, fmt.Errorf("%s: %w: a release takes the owner's passkey", op, ErrFamilyProof)
		}
	}
	id, err := core.NewID()
	if err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: %w", op, err)
	}
	if err := plan.write(ctx, tx, id, p, now); err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: %w", op, err)
	}
	effects, err := familyEffectsCanonical(p.Effects)
	if err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: %w", op, err)
	}
	c := p.Effects.Change
	if _, err := tx.ExecContext(ctx, `INSERT INTO family_changes
		(id, family, kind, subject, effects, preview_hash, proof, credential_id, decided_by, at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, c.Family, c.Kind, c.subject(), string(effects), p.Hash, decision.Proof, decision.CredentialID,
		decision.DecidedBy, core.FormatTime(now)); err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: record: %w", op, err)
	}
	if err := tx.Commit(); err != nil {
		return FamilyChangeRecord{}, fmt.Errorf("%s: commit: %w", op, err)
	}
	return FamilyChangeRecord{ID: id, Family: c.Family, Kind: c.Kind, Subject: c.subject(), Effects: p.Effects,
		Hash: p.Hash, Proof: decision.Proof, CredentialID: decision.CredentialID, DecidedBy: decision.DecidedBy,
		At: now, Info: p.Info}, nil
}

// check validates the decision's own fields.
func (d FamilyDecision) check() error {
	if !strings.HasPrefix(d.Hash, familyHashPrefix) || len(d.Hash) != len(familyHashPrefix)+2*sha256.Size {
		return fmt.Errorf("%w: hash %q is no preview hash", ErrInvalidFamilyChange, d.Hash)
	}
	if !slices.Contains(FamilyProofs, d.Proof) {
		return fmt.Errorf("%w: proof %q: valid values are %s", ErrInvalidFamilyChange, d.Proof, strings.Join(FamilyProofs, ", "))
	}
	if (d.Proof == FamilyProofPasskey) != (d.CredentialID != "") {
		return fmt.Errorf("%w: a passkey proof names its credential, and a confirm none", ErrInvalidFamilyChange)
	}
	for _, f := range []struct{ what, v string }{{"decided_by", d.DecidedBy}, {"credential_id", d.CredentialID}} {
		if f.v == "" && f.what == "credential_id" {
			continue
		}
		if f.v == "" || len(f.v) > familyMaxDeciderBytes || !utf8.ValidString(f.v) ||
			strings.IndexFunc(f.v, func(r rune) bool { return unicode.IsControl(r) }) >= 0 {
			return fmt.Errorf("%w: %s %q", ErrInvalidFamilyChange, f.what, f.v)
		}
	}
	return nil
}

// FamilyChanges returns the changes applied to family, newest first.
func FamilyChanges(ctx context.Context, db *sql.DB, family string) ([]FamilyChangeRecord, error) {
	const op = "store.FamilyChanges"
	var out []FamilyChangeRecord
	err := eachRow(ctx, db, `SELECT id, family, kind, subject, effects, preview_hash, proof, credential_id, decided_by, at
		FROM family_changes WHERE family = ? ORDER BY at DESC, id DESC`, []any{family}, func(rows *sql.Rows) error {
		var (
			r           FamilyChangeRecord
			effects, at string
		)
		if err := rows.Scan(&r.ID, &r.Family, &r.Kind, &r.Subject, &effects, &r.Hash, &r.Proof, &r.CredentialID,
			&r.DecidedBy, &at); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(effects), &r.Effects); err != nil {
			return fmt.Errorf("change %s effects: %w", r.ID, err)
		}
		var err error
		if r.At, err = core.ParseTime(at); err != nil {
			return fmt.Errorf("change %s at: %w", r.ID, err)
		}
		out = append(out, r)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return out, nil
}

// FamilyEffectsHash returns the preview hash of effects: "sha256:<hex>" over
// their canonical form (RFC 8785). A family_changes row's preview_hash is the
// hash of its effects column, so a reader can check one without the store.
func FamilyEffectsHash(effects FamilyChangeEffects) (string, error) {
	b, err := familyEffectsCanonical(effects)
	if err != nil {
		return "", fmt.Errorf("store.FamilyEffectsHash: %w", err)
	}
	sum := sha256.Sum256(b)
	return familyHashPrefix + hex.EncodeToString(sum[:]), nil
}

// familyWorld is the fence topology a change is judged against, read whole
// inside the preview's (or the apply's) transaction.
type familyWorld struct {
	// own is every registered project's own isolation; parent its parent.
	own    map[string]core.Isolation
	parent map[string]string
	// families are the fenced families' levels, members their members.
	families map[string]core.Isolation
	members  map[string]string
	// open is the project_families setting.
	open map[string][]string
	// flows are the open standing flows.
	flows []FamilyFlow
}

func loadFamilyWorld(ctx context.Context, q isolationExecutor) (familyWorld, error) {
	w := familyWorld{own: map[string]core.Isolation{}, parent: map[string]string{},
		families: map[string]core.Isolation{}, members: map[string]string{}}
	steps := []struct {
		query string
		scan  func(*sql.Rows) error
	}{
		{`SELECT slug, isolation, parent_slug FROM projects`, func(rows *sql.Rows) error {
			var slug, own, parent string
			if err := rows.Scan(&slug, &own, &parent); err != nil {
				return err
			}
			w.own[slug] = core.Isolation(own)
			if w.own[slug] == "" {
				w.own[slug] = core.IsolationOpen
			}
			if parent != "" {
				w.parent[slug] = parent
			}
			return nil
		}},
		{`SELECT name, isolation FROM fenced_families`, func(rows *sql.Rows) error {
			var name, level string
			if err := rows.Scan(&name, &level); err != nil {
				return err
			}
			w.families[name] = core.Isolation(level)
			return nil
		}},
		{`SELECT project_slug, family FROM fenced_family_members`, func(rows *sql.Rows) error {
			var slug, family string
			if err := rows.Scan(&slug, &family); err != nil {
				return err
			}
			w.members[slug] = family
			return nil
		}},
	}
	for _, step := range steps {
		if err := eachRowQ(ctx, q, step.query, step.scan); err != nil {
			return familyWorld{}, err
		}
	}
	var err error
	if w.flows, err = openFamilyFlowsTx(ctx, q, ""); err != nil {
		return familyWorld{}, err
	}
	if w.open, err = projectFamiliesTx(ctx, q); err != nil {
		return familyWorld{}, err
	}
	return w, nil
}

// eachRowQ is eachRow over any read executor.
func eachRowQ(ctx context.Context, q rowQuerier, query string, fn func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (w familyWorld) clone() familyWorld {
	out := familyWorld{own: maps.Clone(w.own), parent: maps.Clone(w.parent), families: maps.Clone(w.families),
		members: maps.Clone(w.members), open: map[string][]string{}, flows: slices.Clone(w.flows)}
	for k, v := range w.open {
		out.open[k] = slices.Clone(v)
	}
	return out
}

// fence is slug's fence in w.
func (w familyWorld) fence(slug string) Fence {
	family := w.members[slug]
	return deriveFence(slug, w.own[slug], family, w.families[family])
}

// membersOf returns family's members in w, sorted.
func (w familyWorld) membersOf(family string) []string {
	var out []string
	for slug, f := range w.members {
		if f == family {
			out = append(out, slug)
		}
	}
	slices.Sort(out)
	return out
}

// linkAllowed reports whether a parent link from child to parent stays inside
// a unit in w: both plain members of one fenced family, or neither fenced.
func (w familyWorld) linkAllowed(child, parent string) bool {
	cf, pf := w.fence(child), w.fence(parent)
	if cf.Plain() && pf.Plain() && cf.Family == pf.Family {
		return true
	}
	return !cf.Outer.FencesOutbound() && !pf.Outer.FencesOutbound()
}

// leaveOpenFamilies takes slug out of every open family, recording each.
func (w *familyWorld) leaveOpenFamilies(slug string, leaves *[]FamilyLeave) {
	for name, members := range w.open {
		if !slices.Contains(members, slug) {
			continue
		}
		*leaves = append(*leaves, FamilyLeave{Project: slug, Family: name})
		w.open[name] = slices.DeleteFunc(members, func(m string) bool { return m == slug })
		if len(w.open[name]) == 0 {
			delete(w.open, name)
		}
	}
}

// endFlows ends the open standing flows keep refuses, recording each.
func (w *familyWorld) endFlows(drop func(FamilyFlow) bool, ended *[]string) {
	w.flows = slices.DeleteFunc(w.flows, func(f FamilyFlow) bool {
		if drop(f) {
			*ended = append(*ended, f.ID)
			return true
		}
		return false
	})
}

// familyPlan is a change applied to a copy of the world: what the apply
// writes.
type familyPlan struct {
	change        FamilyChange
	before, after familyWorld
	release       bool
	movesOpen     bool
	leaves        []FamilyLeave
	endsFlows     []string
	newFlow       *FamilyFlow
}

// planFamilyChange applies c to a copy of w, refusing what makes it
// unanswerable.
func planFamilyChange(w familyWorld, c FamilyChange) (familyPlan, error) {
	p := familyPlan{change: c, before: w, after: w.clone()}
	a := &p.after
	level, fenced := w.families[c.Family]
	if c.Kind != FamilyChangeFence && !fenced {
		return familyPlan{}, fmt.Errorf("%w: no fenced family %q", ErrFamilyNotFound, c.Family)
	}
	member := func(slug string) error {
		if w.members[slug] != c.Family {
			return fmt.Errorf("%w: %q is not a member of fenced family %q", ErrInvalidFamilyChange, slug, c.Family)
		}
		return nil
	}
	registered := func(slug string) error {
		if _, ok := w.own[slug]; !ok {
			return fmt.Errorf("%w: %q", ErrProjectNotFound, slug)
		}
		return nil
	}
	switch c.Kind {
	case FamilyChangeFence:
		if fenced {
			return familyPlan{}, fmt.Errorf("%w: %q is fenced already", ErrFamilyExists, c.Family)
		}
		members := dedupeSlugs(append(slices.Clone(w.open[c.Family]), c.Members...))
		slices.Sort(members)
		if len(members) == 0 {
			return familyPlan{}, fmt.Errorf("%w: %q", ErrFamilyNoMembers, c.Family)
		}
		if _, ok := w.open[c.Family]; ok {
			p.movesOpen = true
			delete(a.open, c.Family)
		}
		a.families[c.Family] = c.Level
		for _, m := range members {
			if err := registered(m); err != nil {
				return familyPlan{}, err
			}
			if f := w.members[m]; f != "" {
				return familyPlan{}, fmt.Errorf("%w %s: %q", ErrFamilyMember, f, m)
			}
			a.members[m] = c.Family
			a.leaveOpenFamilies(m, &p.leaves)
		}
	case FamilyChangeAttach:
		if err := registered(c.Project); err != nil {
			return familyPlan{}, err
		}
		if f := w.members[c.Project]; f != "" {
			return familyPlan{}, fmt.Errorf("%w %s: %q", ErrFamilyMember, f, c.Project)
		}
		a.members[c.Project], a.own[c.Project] = c.Family, c.Own
		a.leaveOpenFamilies(c.Project, &p.leaves)
		// A standing flow into a project that joins the family flows nowhere.
		a.endFlows(func(f FamilyFlow) bool { return f.Family == c.Family && f.To == c.Project }, &p.endsFlows)
		p.release = true
	case FamilyChangeDetach:
		if err := member(c.Project); err != nil {
			return familyPlan{}, err
		}
		if len(w.membersOf(c.Family)) == 1 {
			return familyPlan{}, fmt.Errorf("%w: %q is the last member of %q: unfence the family instead",
				ErrFamilyNoMembers, c.Project, c.Family)
		}
		a.own[c.Project] = w.fence(c.Project).Outer
		delete(a.members, c.Project)
		p.release = true
	case FamilyChangeRole:
		if err := member(c.Project); err != nil {
			return familyPlan{}, err
		}
		if w.own[c.Project] == c.Own {
			return familyPlan{}, fmt.Errorf("%w: %q is %s already", ErrFamilyNoChange, c.Project, c.Own)
		}
		a.own[c.Project] = c.Own
		p.release = isolationRank(c.Own) < isolationRank(w.own[c.Project])
	case FamilyChangeLevel:
		if level == c.Level {
			return familyPlan{}, fmt.Errorf("%w: %q is %s already", ErrFamilyNoChange, c.Family, c.Level)
		}
		a.families[c.Family] = c.Level
		p.release = isolationRank(c.Level) < isolationRank(level)
	case FamilyChangeFlowAdd:
		if err := registered(c.Project); err != nil {
			return familyPlan{}, err
		}
		if w.members[c.Project] == c.Family {
			return familyPlan{}, fmt.Errorf("%w: %q is a member of %q: a standing flow goes out of the family",
				ErrInvalidFamilyChange, c.Project, c.Family)
		}
		if slices.ContainsFunc(w.flows, func(f FamilyFlow) bool { return f.Family == c.Family && f.To == c.Project }) {
			return familyPlan{}, fmt.Errorf("%w: %s -> %s", ErrFamilyFlowExists, c.Family, c.Project)
		}
		p.newFlow = &FamilyFlow{Family: c.Family, To: c.Project, Kinds: slices.Clone(c.Kinds)}
		a.flows = append(a.flows, *p.newFlow)
		p.release = true
	case FamilyChangeFlowEnd:
		if !slices.ContainsFunc(w.flows, func(f FamilyFlow) bool { return f.Family == c.Family && f.ID == c.Flow }) {
			return familyPlan{}, fmt.Errorf("%w: %q of %q", ErrFamilyFlowNotFound, c.Flow, c.Family)
		}
		a.endFlows(func(f FamilyFlow) bool { return f.ID == c.Flow }, &p.endsFlows)
	case FamilyChangeUnfence:
		for _, m := range w.membersOf(c.Family) {
			a.own[m] = w.fence(m).Outer
			delete(a.members, m)
		}
		delete(a.families, c.Family)
		a.endFlows(func(f FamilyFlow) bool { return f.Family == c.Family }, &p.endsFlows)
		p.release = true
	}
	slices.SortFunc(p.leaves, func(x, y FamilyLeave) int {
		return cmp.Or(cmp.Compare(x.Project, y.Project), cmp.Compare(x.Family, y.Family))
	})
	slices.Sort(p.endsFlows)
	return p, nil
}

// previewFamilyChange computes change's preview at now over any executor: the
// one implementation behind both the preview and the apply, so what the
// decider approves is what the transaction performs.
func previewFamilyChange(ctx context.Context, q isolationExecutor, change FamilyChange, now time.Time) (FamilyChangePreview, familyPlan, error) {
	c, err := change.normalized()
	if err != nil {
		return FamilyChangePreview{}, familyPlan{}, err
	}
	w, err := loadFamilyWorld(ctx, q)
	if err != nil {
		return FamilyChangePreview{}, familyPlan{}, err
	}
	plan, err := planFamilyChange(w, c)
	if err != nil {
		return FamilyChangePreview{}, familyPlan{}, err
	}
	eff := plan.effects()
	hash, err := FamilyEffectsHash(eff)
	if err != nil {
		return FamilyChangePreview{}, familyPlan{}, err
	}
	info, err := plan.info(ctx, q, eff, now)
	if err != nil {
		return FamilyChangePreview{}, familyPlan{}, err
	}
	return FamilyChangePreview{Effects: eff, Hash: hash, Info: info}, plan, nil
}

// candidates are the projects whose fence the change may move: the family's
// members before and after, and the project it names.
func (p familyPlan) candidates() []string {
	set := map[string]bool{}
	for _, m := range p.before.membersOf(p.change.Family) {
		set[m] = true
	}
	for _, m := range p.after.membersOf(p.change.Family) {
		set[m] = true
	}
	switch p.change.Kind {
	case FamilyChangeAttach, FamilyChangeDetach, FamilyChangeRole:
		set[p.change.Project] = true
	}
	return slices.Sorted(maps.Keys(set))
}

// moved returns the candidates whose fence the change moves, sorted.
func (p familyPlan) moved() []string {
	var out []string
	for _, slug := range p.candidates() {
		if p.before.fence(slug) != p.after.fence(slug) {
			out = append(out, slug)
		}
	}
	return out
}

// effects computes the hashed effects of the plan.
func (p familyPlan) effects() FamilyChangeEffects {
	eff := FamilyChangeEffects{V: familyEffectsVersion, Change: p.change, Release: p.release,
		MovesOpenFamily: p.movesOpen, LeavesFamilies: p.leaves, EndsFlows: p.endsFlows}
	moved := p.moved()
	isMoved := map[string]bool{}
	for _, slug := range moved {
		isMoved[slug] = true
		eff.Fences = append(eff.Fences, FenceChange{Project: slug, Before: p.before.fence(slug), After: p.after.fence(slug)})
	}
	// Parent links: a moving project's parent link that would cross a unit
	// is dropped; a child's that would is dropped when the child moves too,
	// and blocks the change when the child is someone else's project.
	children := map[string][]string{}
	for child, parent := range p.after.parent {
		children[parent] = append(children[parent], child)
	}
	for _, slug := range moved {
		if parent := p.after.parent[slug]; parent != "" && !p.after.linkAllowed(slug, parent) {
			eff.DetachesParents = append(eff.DetachesParents, ParentLink{Child: slug, Parent: parent})
		}
		for _, child := range children[slug] {
			if !isMoved[child] && !p.after.linkAllowed(child, slug) {
				eff.BlockedBy = append(eff.BlockedBy, ParentLink{Child: child, Parent: slug})
			}
		}
	}
	sortLinks(eff.DetachesParents)
	sortLinks(eff.BlockedBy)
	eff.Reach = p.reach(moved, isMoved)
	for _, r := range eff.Reach {
		if r.Read == ReachOpens || r.Write == ReachOpens {
			eff.Release = true
		}
	}
	return eff
}

func sortLinks(links []ParentLink) {
	slices.SortFunc(links, func(a, b ParentLink) int {
		return cmp.Or(cmp.Compare(a.Child, b.Child), cmp.Compare(a.Parent, b.Parent))
	})
}

// reach computes the reach the change opens or closes between the projects it
// moves, the family's other members and the outsiders, by unit: plain members
// that move alike (the same family after, the same fence before) are one
// row, under the family's label.
func (p familyPlan) reach(moved []string, isMoved map[string]bool) []ReachChange {
	if len(moved) == 0 {
		return nil
	}
	outsiders := []Fence{
		deriveFence(ReachOutsideOpen, core.IsolationOpen, "", ""),
		deriveFence(ReachOutsideConfidential, core.IsolationConfidential, "", ""),
		deriveFence(ReachOutsideSealed, core.IsolationSealed, "", ""),
	}
	type party struct {
		before, after Fence
		group         string
	}
	var parties []party
	groupSize := map[string]int{}
	for _, slug := range p.candidates() {
		b, a := p.before.fence(slug), p.after.fence(slug)
		group := slug
		if a.Plain() {
			group = fmt.Sprintf("plain\x00%s\x00%s\x00%t\x00%s\x00%s", a.Family, b.Family, b.Compartment, b.Inner, b.Outer)
		}
		groupSize[group]++
		parties = append(parties, party{before: b, after: a, group: group})
	}
	for _, o := range outsiders {
		parties = append(parties, party{before: o, after: o, group: o.Project})
	}
	label := func(x party) string {
		if x.after.Plain() && groupSize[x.group] > 1 {
			return access.FamilyLabel(x.after.Family)
		}
		return x.after.Project
	}
	word := func(was, is bool) string {
		switch {
		case was == is:
			return ""
		case is:
			return ReachOpens
		}
		return ReachCloses
	}
	seen := map[ReachChange]bool{}
	for _, x := range parties {
		for _, y := range parties {
			if x.after.Project == y.after.Project || x.group == y.group ||
				(!isMoved[x.after.Project] && !isMoved[y.after.Project]) {
				continue
			}
			r := ReachChange{From: label(x), To: label(y),
				Read:  word(readsFence(x.before, y.before, false), readsFence(x.after, y.after, false)),
				Write: word(writesFence(x.before, y.before, false, false), writesFence(x.after, y.after, false, false))}
			if r.Read != "" || r.Write != "" {
				seen[r] = true
			}
		}
	}
	out := slices.Collect(maps.Keys(seen))
	slices.SortFunc(out, func(a, b ReachChange) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Read, b.Read),
			cmp.Compare(a.Write, b.Write))
	})
	return out
}

// info reads what the change touches beyond its effects, at now.
func (p familyPlan) info(ctx context.Context, q rowQuerier, eff FamilyChangeEffects, now time.Time) (FamilyChangeInfo, error) {
	var info FamilyChangeInfo
	var unitMoved, homes []string
	for _, f := range eff.Fences {
		homes = append(homes, f.Project)
		if f.Before.Unit() != f.After.Unit() {
			unitMoved = append(unitMoved, f.Project)
		}
	}
	if len(unitMoved) > 0 {
		in := placeholders(len(unitMoved))
		args := []any{core.FormatTime(now)}
		for range 2 {
			for _, s := range unitMoved {
				args = append(args, s)
			}
		}
		rows, err := q.QueryContext(ctx, `SELECT id FROM access_grants WHERE revoked_at IS NULL AND expires_at > ?
			AND (project_slug IN (`+in+`) OR from_project IN (`+in+`)) ORDER BY id`, args...)
		if err != nil {
			return FamilyChangeInfo{}, fmt.Errorf("grants that change unit: %w", err)
		}
		if info.EndsGrants, err = scanStrings(rows); err != nil {
			return FamilyChangeInfo{}, fmt.Errorf("grants that change unit: %w", err)
		}
	}
	if len(homes) > 0 {
		args := make([]any, len(homes))
		for i, s := range homes {
			args[i] = s
		}
		rows, err := q.QueryContext(ctx, `SELECT project_slug, COUNT(*) FROM sessions
			WHERE ambient = 1 AND status = ? AND project_slug IN (`+placeholders(len(homes))+`)
			GROUP BY project_slug ORDER BY project_slug`, append([]any{string(core.SessionActive)}, args...)...)
		if err != nil {
			return FamilyChangeInfo{}, fmt.Errorf("live conversations: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var h HomeCount
			if err := rows.Scan(&h.Project, &h.Count); err != nil {
				return FamilyChangeInfo{}, fmt.Errorf("live conversations: %w", err)
			}
			info.Conversations = append(info.Conversations, h)
		}
		if err := rows.Err(); err != nil {
			return FamilyChangeInfo{}, fmt.Errorf("live conversations: %w", err)
		}
		if err := rows.Close(); err != nil {
			return FamilyChangeInfo{}, fmt.Errorf("live conversations: %w", err)
		}
	}
	if p.change.Kind == FamilyChangeDetach {
		var others []any
		for _, m := range p.before.membersOf(p.change.Family) {
			if m != p.change.Project {
				others = append(others, m)
			}
		}
		if len(others) > 0 {
			in := placeholders(len(others))
			sessions := `SELECT id FROM sessions WHERE project_slug IN (` + in + `)
				UNION SELECT name FROM sessions WHERE project_slug IN (` + in + `)`
			args := []any{p.change.Project}
			args = append(append(args, others...), others...)
			args = append(append(append(args, p.change.Project), others...), others...)
			rows, err := q.QueryContext(ctx, `SELECT
				(SELECT COUNT(*) FROM memories_index WHERE project = ? AND invalid_at IS NULL
					AND source_session <> '' AND source_session IN (`+sessions+`))
				+ (SELECT COUNT(*) FROM tasks WHERE project_slug = ?
					AND created_by <> '' AND created_by IN (`+sessions+`))`, args...)
			if err != nil {
				return FamilyChangeInfo{}, fmt.Errorf("copies the detach releases: %w", err)
			}
			defer func() { _ = rows.Close() }()
			if rows.Next() {
				if err := rows.Scan(&info.Copies); err != nil {
					return FamilyChangeInfo{}, fmt.Errorf("copies the detach releases: %w", err)
				}
			}
			if err := rows.Err(); err != nil {
				return FamilyChangeInfo{}, fmt.Errorf("copies the detach releases: %w", err)
			}
		}
	}
	return info, nil
}

// scanStrings reads one string column from every row, and closes rows.
func scanStrings(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// write performs the plan inside the apply's transaction: the fence tables by
// the difference between the two worlds, the members' own isolation (no
// updated_at bump: isolation is owner curation), the open families, the
// dropped parent links, the standing flows and the grants that change unit.
func (p familyPlan) write(ctx context.Context, tx *sql.Tx, changeID string, prev FamilyChangePreview, now time.Time) error {
	at := core.FormatTime(now)
	exec := func(what, query string, args ...any) error {
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		return nil
	}
	// Families first (members reference them), members next, families gone
	// last.
	for _, name := range slices.Sorted(maps.Keys(p.after.families)) {
		level := p.after.families[name]
		was, ok := p.before.families[name]
		switch {
		case !ok:
			if err := exec("fence "+name, `INSERT INTO fenced_families (name, isolation, created_at, updated_at)
				VALUES (?, ?, ?, ?)`, name, string(level), at, at); err != nil {
				return err
			}
		case was != level:
			if err := exec("level of "+name, `UPDATE fenced_families SET isolation = ?, updated_at = ? WHERE name = ?`,
				string(level), at, name); err != nil {
				return err
			}
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(p.before.members)) {
		if p.after.members[slug] != p.before.members[slug] {
			if err := exec("member "+slug, `DELETE FROM fenced_family_members WHERE project_slug = ?`, slug); err != nil {
				return err
			}
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(p.after.members)) {
		if p.after.members[slug] != p.before.members[slug] {
			if err := exec("member "+slug, `INSERT INTO fenced_family_members (project_slug, family, joined_at) VALUES (?, ?, ?)`,
				slug, p.after.members[slug], at); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.before.families)) {
		if _, ok := p.after.families[name]; !ok {
			if err := exec("unfence "+name, `DELETE FROM fenced_families WHERE name = ?`, name); err != nil {
				return err
			}
		}
	}
	for _, slug := range slices.Sorted(maps.Keys(p.after.own)) {
		if p.after.own[slug] != p.before.own[slug] {
			if err := exec("isolation of "+slug, `UPDATE projects SET isolation = ? WHERE slug = ?`,
				string(p.after.own[slug]), slug); err != nil {
				return err
			}
		}
	}
	if p.movesOpen || len(p.leaves) > 0 {
		if err := setProjectFamiliesTx(ctx, tx, p.after.open); err != nil {
			return fmt.Errorf("open families: %w", err)
		}
	}
	for _, l := range prev.Effects.DetachesParents {
		if err := exec("parent of "+l.Child, `UPDATE projects SET parent_slug = '', updated_at = ? WHERE slug = ? AND parent_slug = ?`,
			at, l.Child, l.Parent); err != nil {
			return err
		}
	}
	for _, id := range p.endsFlows {
		if err := exec("end flow "+id, `UPDATE family_flows SET ended_at = ? WHERE id = ? AND ended_at IS NULL`, at, id); err != nil {
			return err
		}
	}
	if p.newFlow != nil {
		id, err := core.NewID()
		if err != nil {
			return err
		}
		kinds, err := json.Marshal(p.newFlow.Kinds)
		if err != nil {
			return fmt.Errorf("flow kinds: %w", err)
		}
		if err := exec("standing flow", `INSERT INTO family_flows (id, family, to_project, kinds, change_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, id, p.newFlow.Family, p.newFlow.To, string(kinds), changeID, at); err != nil {
			return err
		}
	}
	for _, id := range prev.Info.EndsGrants {
		if err := exec("end grant "+id, `UPDATE access_grants SET revoked_at = ?, revoked_reason = ?
			WHERE id = ? AND revoked_at IS NULL`, at, LeaseRevokedFamily, id); err != nil {
			return err
		}
	}
	return nil
}

// parentLinkWords renders links as "child (parent)" for a refusal's copy.
func parentLinkWords(links []ParentLink) string {
	parts := make([]string, len(links))
	for i, l := range links {
		parts[i] = l.Child + " (" + l.Parent + ")"
	}
	return strings.Join(parts, ", ")
}
