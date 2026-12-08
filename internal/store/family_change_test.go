package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/jcs"
)

// ffSnapshot is everything a family change may write, for "wrote nothing"
// assertions.
func ffSnapshot(t *testing.T, db *sql.DB) map[string][]map[string]any {
	t.Helper()
	out := map[string][]map[string]any{}
	for _, table := range []string{"fenced_families", "fenced_family_members", "family_flows", "family_changes", "projects", "settings", "access_grants"} {
		rows, err := readTableRows(context.Background(), db, table)
		require.NoError(t, err)
		var maps []map[string]any
		for _, r := range rows.rows {
			m := map[string]any{}
			for i, c := range rows.cols {
				m[c] = r[i]
			}
			maps = append(maps, m)
		}
		out[table] = maps
	}
	return out
}

// Fencing an open family moves it out of the setting in one change: its
// members join (open ones plain, a fenced one as a compartment at its own
// level), leave every other open family, and present the family's level.
// The preview mutates nothing, and the apply performs exactly what it
// described.
func TestFamilyChange_FenceAnOpenFamily(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	ffRegister(t, db, map[string]core.Isolation{"example-app": core.IsolationOpen, "example-web": core.IsolationOpen,
		"example-data": core.IsolationConfidential, "example-docs": core.IsolationOpen})
	require.NoError(t, SetProjectFamilies(ctx, db, map[string][]string{
		"example-co":   {"example-app", "example-web"},
		"example-misc": {"example-web", "example-docs"},
	}))
	// A legacy open family holding a fenced project (the writers refuse one
	// now; an older database may have it).
	_, err := db.ExecContext(ctx, `UPDATE settings SET value = ? WHERE key = ?`,
		`{"example-co":["example-app","example-web","example-data"],"example-misc":["example-web","example-docs"]}`,
		SettingProjectFamilies)
	require.NoError(t, err)

	change := FamilyChange{Kind: FamilyChangeFence, Family: "example-co", Level: core.IsolationConfidential}
	before := ffSnapshot(t, db)
	p, err := PreviewFamilyChange(ctx, db, change, ffNow)
	require.NoError(t, err)
	require.Equal(t, before, ffSnapshot(t, db), "a preview writes nothing")

	e := p.Effects
	require.False(t, e.Release, "fencing a family is a pure tightening")
	require.True(t, e.MovesOpenFamily)
	require.Equal(t, []FamilyLeave{{Project: "example-web", Family: "example-misc"}}, e.LeavesFamilies)
	require.Equal(t, []FenceChange{
		{Project: "example-app", Before: Fence{Project: "example-app", Inner: core.IsolationOpen, Outer: core.IsolationOpen},
			After: Fence{Project: "example-app", Family: "example-co", Inner: core.IsolationOpen, Outer: core.IsolationConfidential}},
		{Project: "example-data", Before: Fence{Project: "example-data", Inner: core.IsolationConfidential, Outer: core.IsolationConfidential},
			After: Fence{Project: "example-data", Family: "example-co", Compartment: true, Inner: core.IsolationConfidential,
				Outer: core.IsolationConfidential}},
		{Project: "example-web", Before: Fence{Project: "example-web", Inner: core.IsolationOpen, Outer: core.IsolationOpen},
			After: Fence{Project: "example-web", Family: "example-co", Inner: core.IsolationOpen, Outer: core.IsolationConfidential}},
	}, e.Fences)
	// The family's plain members move alike, so they are one row by unit:
	// outsiders no longer read them, and they no longer write out.
	fam := access.FamilyLabel("example-co")
	require.Contains(t, e.Reach, ReachChange{From: ReachOutsideOpen, To: fam, Read: ReachCloses})
	require.Contains(t, e.Reach, ReachChange{From: fam, To: ReachOutsideOpen, Write: ReachCloses})
	for _, r := range e.Reach {
		require.NotEqual(t, ReachOpens, r.Read, "%+v", r)
		require.NotEqual(t, ReachOpens, r.Write, "%+v", r)
	}
	require.Equal(t, FamilyProofConfirm, p.Proof(true), "a tightening takes a confirm even under peer_auth")

	rec := ffApply(t, db, change)
	require.Equal(t, p.Hash, rec.Hash)
	families, err := ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"example-misc": {"example-docs"}}, families)
	f, ok, err := FencedFamilyByName(ctx, db, "example-co")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, core.IsolationConfidential, f.Isolation)
	require.Len(t, f.Members, 3)
	data, err := FenceOf(ctx, db, "example-data")
	require.NoError(t, err)
	require.True(t, data.Compartment)

	// Family names are unique across both stores.
	_, err = PreviewFamilyChange(ctx, db, change, ffNow)
	require.ErrorIs(t, err, ErrFamilyExists)
	_, err = AddFamilyMembers(ctx, db, "example-co", []string{"example-docs"})
	require.ErrorIs(t, err, ErrFamilyFenced)
	_, err = SaveProjectFamily(ctx, db, "", "example-co", []string{"example-docs"})
	require.ErrorIs(t, err, ErrFamilyExists)
	_, err = RemoveFamilyMembers(ctx, db, "example-co", nil)
	require.ErrorIs(t, err, ErrFamilyFenced)
}

// Apply recomputes the effects inside its transaction and refuses a hash the
// world moved away from, writing nothing.
func TestFamilyChange_ApplyRefusesAMovedHash(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	ffRegister(t, db, map[string]core.Isolation{"example-new": core.IsolationOpen})
	change := FamilyChange{Kind: FamilyChangeAttach, Family: ffCo, Project: "example-new", Own: core.IsolationOpen}
	p, err := PreviewFamilyChange(ctx, db, change, ffNow)
	require.NoError(t, err)

	// The world moves: the family's level changes after the owner looked.
	ffApply(t, db, FamilyChange{Kind: FamilyChangeLevel, Family: ffCo, Level: core.IsolationSealed})
	before := ffSnapshot(t, db)
	_, err = ApplyFamilyChange(ctx, db, change, FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm,
		DecidedBy: FamilyDecidedByOwner}, ffNow)
	require.ErrorIs(t, err, ErrFamilyChangeMoved)
	require.Equal(t, before, ffSnapshot(t, db), "a refused apply writes nothing")

	// A hash that is no preview hash at all is refused before anything is read.
	_, err = ApplyFamilyChange(ctx, db, change, FamilyDecision{Hash: "abc", Proof: FamilyProofConfirm,
		DecidedBy: FamilyDecidedByOwner}, ffNow)
	require.ErrorIs(t, err, ErrInvalidFamilyChange)
}

// Releases are the owner's, with the passkey under peer_auth (R1); a pure
// tightening is confirmed with the preview hash by the owner or by whoever the
// surface lets confirm it (F7).
func TestFamilyChange_ProofRules(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	ffRegister(t, db, map[string]core.Isolation{"example-new": core.IsolationOpen})
	attach := FamilyChange{Kind: FamilyChangeAttach, Family: ffCo, Project: "example-new", Own: core.IsolationOpen}
	p, err := PreviewFamilyChange(ctx, db, attach, ffNow)
	require.NoError(t, err)
	require.True(t, p.Effects.Release)
	require.Equal(t, FamilyProofPasskey, p.Proof(true))
	require.Equal(t, FamilyProofConfirm, p.Proof(false))

	for _, tt := range []struct {
		name string
		d    FamilyDecision
		want error
	}{
		{"a dispatcher may not release", FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm, DecidedBy: "account:_example_dispatch"}, ErrFamilyProof},
		{"under peer_auth a release takes the passkey", FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm,
			DecidedBy: FamilyDecidedByOwner, PasskeyRequired: true}, ErrFamilyProof},
		{"a passkey names its credential", FamilyDecision{Hash: p.Hash, Proof: FamilyProofPasskey,
			DecidedBy: FamilyDecidedByOwner}, ErrInvalidFamilyChange},
		{"a confirm names none", FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm, CredentialID: "cred",
			DecidedBy: FamilyDecidedByOwner}, ErrInvalidFamilyChange},
		{"an unknown proof", FamilyDecision{Hash: p.Hash, Proof: "touchid", DecidedBy: FamilyDecidedByOwner}, ErrInvalidFamilyChange},
		{"a decider is named", FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm}, ErrInvalidFamilyChange},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ApplyFamilyChange(ctx, db, attach, tt.d, ffNow)
			require.ErrorIs(t, err, tt.want)
		})
	}
	rec, err := ApplyFamilyChange(ctx, db, attach, FamilyDecision{Hash: p.Hash, Proof: FamilyProofPasskey,
		CredentialID: "cred-1", DecidedBy: FamilyDecidedByOwner, PasskeyRequired: true}, ffNow)
	require.NoError(t, err)
	require.Equal(t, "cred-1", rec.CredentialID)

	// A pure tightening (plain to compartment) is a dispatcher's to confirm.
	role := FamilyChange{Kind: FamilyChangeRole, Family: ffCo, Project: "example-new", Own: core.IsolationConfidential}
	p, err = PreviewFamilyChange(ctx, db, role, ffNow)
	require.NoError(t, err)
	require.False(t, p.Effects.Release)
	rec, err = ApplyFamilyChange(ctx, db, role, FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm,
		DecidedBy: "account:_example_dispatch", PasskeyRequired: true}, ffNow)
	require.NoError(t, err)
	require.Equal(t, "account:_example_dispatch", rec.DecidedBy)

	// Compartment back to plain releases.
	back := FamilyChange{Kind: FamilyChangeRole, Family: ffCo, Project: "example-new", Own: core.IsolationOpen}
	p, err = PreviewFamilyChange(ctx, db, back, ffNow)
	require.NoError(t, err)
	require.True(t, p.Effects.Release)

	// So does a looser family level, and a standing flow; ending a flow and a
	// tighter level do not.
	for _, tt := range []struct {
		change  FamilyChange
		release bool
	}{
		{FamilyChange{Kind: FamilyChangeLevel, Family: ffCo, Level: core.IsolationSealed}, false},
		{FamilyChange{Kind: FamilyChangeLevel, Family: ffLab, Level: core.IsolationConfidential}, true},
		{FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffCo, Project: ffOpen2, Kinds: []string{access.FlowKindBoard}}, true},
		{FamilyChange{Kind: FamilyChangeDetach, Family: ffCo, Project: ffCoB}, true},
		{FamilyChange{Kind: FamilyChangeUnfence, Family: ffOther}, true},
	} {
		p, err := PreviewFamilyChange(ctx, db, tt.change, ffNow)
		require.NoError(t, err, "%+v", tt.change)
		require.Equal(t, tt.release, p.Effects.Release, "%+v", tt.change)
	}
	flows, err := FamilyFlows(ctx, db, ffCo)
	require.NoError(t, err)
	p, err = PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeFlowEnd, Family: ffCo, Flow: flows[0].ID}, ffNow)
	require.NoError(t, err)
	require.False(t, p.Effects.Release)
	require.Equal(t, []string{flows[0].ID}, p.Effects.EndsFlows)
}

// A project belongs to at most one fenced family: every route into a second
// is refused, and the table's key holds it even against a direct insert.
func TestFamilyChange_OneFencedFamilyPerProject(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	_, err := PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeAttach, Family: ffLab, Project: ffCoA,
		Own: core.IsolationOpen}, ffNow)
	require.ErrorIs(t, err, ErrFamilyMember)
	_, err = PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeFence, Family: "example-new",
		Level: core.IsolationConfidential, Members: []string{ffOpen, ffVault}}, ffNow)
	require.ErrorIs(t, err, ErrFamilyMember)
	_, err = db.ExecContext(ctx, `INSERT INTO fenced_family_members (project_slug, family, joined_at) VALUES (?, ?, ?)`,
		ffCoA, ffLab, core.FormatTime(ffNow))
	require.Error(t, err, "the primary key is the invariant")

	// An open family never takes a fenced member either.
	_, err = AddFamilyMembers(ctx, db, "example-misc", []string{ffOpen, ffCoA})
	require.ErrorIs(t, err, ErrFamilyMember)
	_, err = SaveProjectFamily(ctx, db, "", "example-misc", []string{ffVault})
	require.ErrorIs(t, err, ErrFamilyMember)
	families, err := ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, families)
}

// A member's isolation is its role: every other route that sets it refuses.
func TestFamilyMember_IsolationRefusesOtherRoutes(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	require.ErrorIs(t, SetProjectIsolation(ctx, db, ffCoA, core.IsolationSealed), ErrFamilyMember)
	_, err := PreviewIsolationTighten(ctx, db, ffCoA, core.IsolationSealed)
	require.ErrorIs(t, err, ErrFamilyMember)
	_, err = TightenProjectIsolation(ctx, db, ffVault, core.IsolationSealed, ffNow)
	require.ErrorIs(t, err, ErrFamilyMember)
	require.ErrorIs(t, LoosenProjectIsolation(ctx, db, ffVault, core.IsolationOpen, nil), ErrFamilyMember)
	got, err := FenceOf(ctx, db, ffVault)
	require.NoError(t, err)
	require.Equal(t, core.IsolationConfidential, got.Inner, "nothing moved")
	// A standalone project is untouched by the guard.
	require.NoError(t, SetProjectIsolation(ctx, db, ffOpen2, core.IsolationConfidential))
	require.ErrorIs(t, SetProjectIsolation(ctx, db, "never-registered", core.IsolationSealed), ErrProjectNotFound)
}

// Parent links follow units: inside one unit (plain members of one family)
// they stand; a link across a family's fence or onto a compartment is refused
// at link time and dropped by the change that makes it cross; children that a
// change would leave across a unit block it.
func TestFamilyFence_ParentLinksFollowUnits(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	require.NoError(t, SetProjectParent(ctx, db, ffCoB, ffCoA, ffNow), "inside one unit")
	for _, tt := range []struct{ child, parent string }{
		{ffVault, ffCoA}, {ffCoA, ffVault}, {ffCoA, ffOpen}, {ffOpen, ffCoA}, {ffLabA, ffCoA},
	} {
		err := SetProjectParent(ctx, db, tt.child, tt.parent, ffNow)
		require.ErrorIs(t, err, ErrIsolationStandalone, "%s -> %s", tt.child, tt.parent)
	}
	require.NoError(t, SetProjectParent(ctx, db, ffVault, "", ffNow), "a detach is always allowed")

	// Making co-web a compartment drops its parent link to co-app (both move
	// apart); making co-app one is blocked by co-web, someone else's child.
	p, err := PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeRole, Family: ffCo, Project: ffCoA,
		Own: core.IsolationConfidential}, ffNow)
	require.NoError(t, err)
	require.True(t, p.Effects.Blocked())
	require.Equal(t, []ParentLink{{Child: ffCoB, Parent: ffCoA}}, p.Effects.BlockedBy)
	_, err = ApplyFamilyChange(ctx, db, p.Effects.Change, FamilyDecision{Hash: p.Hash, Proof: FamilyProofConfirm,
		DecidedBy: FamilyDecidedByOwner}, ffNow)
	require.ErrorIs(t, err, ErrFamilyChangeBlocked)

	rec := ffApply(t, db, FamilyChange{Kind: FamilyChangeRole, Family: ffCo, Project: ffCoB, Own: core.IsolationConfidential})
	require.Equal(t, []ParentLink{{Child: ffCoB, Parent: ffCoA}}, rec.Effects.DetachesParents)
	got, ok, err := ProjectBySlug(ctx, db, ffCoB)
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, got.ParentSlug)

	// Attaching a project whose parent stays outside drops the link.
	ffRegister(t, db, map[string]core.Isolation{"example-kid": core.IsolationOpen})
	require.NoError(t, SetProjectParent(ctx, db, "example-kid", ffOpen, ffNow))
	rec = ffApply(t, db, FamilyChange{Kind: FamilyChangeAttach, Family: ffCo, Project: "example-kid", Own: core.IsolationOpen})
	require.Equal(t, []ParentLink{{Child: "example-kid", Parent: ffOpen}}, rec.Effects.DetachesParents)
}

// A detach leaves the project at the level it presented, never open; unfence
// does the same for every member and ends the family's standing flows. Live
// grants whose project changes unit end with the change.
func TestFamilyChange_DetachAndUnfenceLeaveNothingOpen(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	// A live grant from co-web, which the detach moves out of the family.
	a, err := CreateGrantRequest(ctx, db, GrantRequest{Project: ffConf, From: ffCoB, Lease: time.Hour,
		TTL: 10 * time.Minute, SessionID: "01SESSIONGRANT", ConversationClient: "claude-code", ConversationID: "conv-g"}, ffNow)
	require.NoError(t, err)
	g, err := GrantAccessApprove(ctx, db, a.ID, a.Challenge, "owner", 0, GrantAccessRead, ffNow)
	require.NoError(t, err)

	p, err := PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeDetach, Family: ffCo, Project: ffCoB}, ffNow)
	require.NoError(t, err)
	require.Equal(t, []string{g.ID}, p.Info.EndsGrants)
	rec := ffApply(t, db, FamilyChange{Kind: FamilyChangeDetach, Family: ffCo, Project: ffCoB})
	require.Equal(t, []string{g.ID}, rec.Info.EndsGrants)
	got, err := FenceOf(ctx, db, ffCoB)
	require.NoError(t, err)
	require.Equal(t, Fence{Project: ffCoB, Inner: core.IsolationConfidential, Outer: core.IsolationConfidential}, got)
	ended, err := AccessGrantByID(ctx, db, g.ID)
	require.NoError(t, err)
	require.NotNil(t, ended.RevokedAt)
	require.Equal(t, LeaseRevokedFamily, ended.RevokedReason)

	rec = ffApply(t, db, FamilyChange{Kind: FamilyChangeUnfence, Family: ffLab})
	for _, slug := range []string{ffLabA, ffLabB} {
		got, err := FenceOf(ctx, db, slug)
		require.NoError(t, err)
		require.Equal(t, Fence{Project: slug, Inner: core.IsolationSealed, Outer: core.IsolationSealed}, got)
	}
	require.Len(t, rec.Effects.EndsFlows, 1)
	_, ok, err := FencedFamilyByName(ctx, db, ffLab)
	require.NoError(t, err)
	require.False(t, ok)
	flows, err := FamilyFlows(ctx, db, ffLab)
	require.NoError(t, err)
	require.Len(t, flows, 1)
	require.NotNil(t, flows[0].EndedAt, "a flow ends and is never deleted")

	// The last member leaves by unfencing, never by a detach.
	_, err = PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeDetach, Family: ffOther, Project: ffOtherA}, ffNow)
	require.ErrorIs(t, err, ErrFamilyNoMembers)
}

// A detach reports the copies it releases: the project's items written by
// sessions homed elsewhere in the family.
func TestFamilyChange_DetachCountsCopies(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	require.NoError(t, CreateSession(ctx, db, core.Session{ID: "01SESSCOA", Name: "cc/co-app", ProjectSlug: ffCoA,
		Status: core.SessionActive, Ambient: true, CreatedAt: ffNow, UpdatedAt: ffNow}))
	ts := core.FormatTime(ffNow)
	_, err := db.ExecContext(ctx, `INSERT INTO memories_index (id, kind, name, description, project, file_path, content_hash,
		source_session, created_at, updated_at) VALUES ('m1','gotcha','m1','d',?,'memory/x/m1.md','h','01SESSCOA',?,?),
		('m2','gotcha','m2','d',?,'memory/x/m2.md','h','cc/co-app',?,?)`, ffCoB, ts, ts, ffCoB, ts, ts)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO tasks (id, project_slug, title, created_by, created_at, updated_at)
		VALUES ('t1', ?, 't', 'cc/co-app', ?, ?), ('t2', ?, 't', 'cc/elsewhere', ?, ?)`, ffCoB, ts, ts, ffCoB, ts, ts)
	require.NoError(t, err)
	p, err := PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeDetach, Family: ffCo, Project: ffCoB}, ffNow)
	require.NoError(t, err)
	require.Equal(t, 3, p.Info.Copies)
	// Live conversations are counted by home, for a change that moves them.
	p, err = PreviewFamilyChange(ctx, db, FamilyChange{Kind: FamilyChangeLevel, Family: ffCo, Level: core.IsolationSealed}, ffNow)
	require.NoError(t, err)
	require.Equal(t, []HomeCount{{Project: ffCoA, Count: 1}}, p.Info.Conversations)
}

// The record is its own audit: the stored effects are the canonical bytes
// (RFC 8785), and their SHA-256 is the stored preview hash.
func TestFamilyChange_RecordHashesItsEffects(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	changes, err := FamilyChanges(ctx, db, ffCo)
	require.NoError(t, err)
	require.Len(t, changes, 5, "the fence and its four flows")
	for _, c := range changes {
		hash, err := FamilyEffectsHash(c.Effects)
		require.NoError(t, err)
		require.Equal(t, c.Hash, hash, c.Kind)
	}
	var stored string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT effects FROM family_changes WHERE kind = ? AND family = ?`,
		FamilyChangeFence, ffCo).Scan(&stored))
	canonical, err := jcs.Canonicalize([]byte(stored))
	require.NoError(t, err)
	require.Equal(t, stored, string(canonical), "the column holds the canonical form")

	// The tree's member names are the JSON tags: decoding the canonical
	// bytes and encoding them with encoding/json agree.
	var e FamilyChangeEffects
	require.NoError(t, json.Unmarshal([]byte(stored), &e))
	viaJSON, err := json.Marshal(e)
	require.NoError(t, err)
	again, err := jcs.Canonicalize(viaJSON)
	require.NoError(t, err)
	require.Equal(t, stored, string(again))
}

func TestFamilyChange_InvalidChanges(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name   string
		change FamilyChange
		want   error
	}{
		{"unknown kind", FamilyChange{Kind: "merge", Family: ffCo}, ErrInvalidFamilyChange},
		{"bad family name", FamilyChange{Kind: FamilyChangeUnfence, Family: "a/b"}, ErrInvalidFamilyChange},
		{"a field the kind does not take", FamilyChange{Kind: FamilyChangeUnfence, Family: ffCo, Project: ffCoA}, ErrInvalidFamilyChange},
		{"a missing field", FamilyChange{Kind: FamilyChangeAttach, Family: ffCo, Project: ffOpen}, ErrInvalidFamilyChange},
		{"an open family level", FamilyChange{Kind: FamilyChangeLevel, Family: ffCo, Level: core.IsolationOpen}, ErrInvalidFamilyChange},
		{"an unknown flow kind", FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffCo, Project: ffOpen2, Kinds: []string{"memory"}}, ErrInvalidFamilyChange},
		{"a flow into the family", FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffCo, Project: ffCoA, Kinds: []string{"task"}}, ErrInvalidFamilyChange},
		{"a second open flow", FamilyChange{Kind: FamilyChangeFlowAdd, Family: ffCo, Project: ffOpen, Kinds: []string{"note"}}, ErrFamilyFlowExists},
		{"no such flow", FamilyChange{Kind: FamilyChangeFlowEnd, Family: ffCo, Flow: "01NOFLOW"}, ErrFamilyFlowNotFound},
		{"no such family", FamilyChange{Kind: FamilyChangeUnfence, Family: "example-none"}, ErrFamilyNotFound},
		{"no such project", FamilyChange{Kind: FamilyChangeAttach, Family: ffCo, Project: "example-none", Own: core.IsolationOpen}, ErrProjectNotFound},
		{"not a member", FamilyChange{Kind: FamilyChangeDetach, Family: ffCo, Project: ffLabA}, ErrInvalidFamilyChange},
		{"no change", FamilyChange{Kind: FamilyChangeRole, Family: ffCo, Project: ffCoA, Own: core.IsolationOpen}, ErrFamilyNoChange},
		{"same level", FamilyChange{Kind: FamilyChangeLevel, Family: ffCo, Level: core.IsolationConfidential}, ErrFamilyNoChange},
		{"a fence with no members", FamilyChange{Kind: FamilyChangeFence, Family: "example-new", Level: core.IsolationSealed}, ErrFamilyNoMembers},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := PreviewFamilyChange(ctx, db, tt.change, ffNow)
			require.ErrorIs(t, err, tt.want)
		})
	}
}

// The open families keep working, and a fenced member's siblings are its
// family's plain members: a compartment is nobody's sibling.
func TestSiblingProjects_FencedFamilies(t *testing.T) {
	db := ffDB(t)
	ctx := context.Background()
	for _, tt := range []struct {
		project string
		want    []string
	}{
		{ffCoA, []string{ffCoB}},
		{ffVault, []string{ffCoA, ffCoB}},
		{ffOtherA, nil},
		{ffOpen, nil},
	} {
		got, err := SiblingProjects(ctx, db, tt.project)
		require.NoError(t, err)
		require.Equal(t, tt.want, got, tt.project)
	}
	_, err := AddFamilyMembers(ctx, db, "example-misc", []string{ffOpen, ffOpen2})
	require.NoError(t, err)
	got, err := SiblingProjects(ctx, db, ffOpen)
	require.NoError(t, err)
	require.Equal(t, []string{ffOpen2}, got)
}

// Migration 064 is additive: existing open families and isolated projects
// read exactly as before, and every fence is the project's own state.
func TestMigration064_KeepsFamiliesAndIsolation(t *testing.T) {
	dbPath := t.TempDir() + "/seam.db"
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=foreign_keys(1)")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	all := migrationList()
	cut := -1
	for i, m := range all {
		if m.Version == 64 {
			cut = i
		}
	}
	require.Positive(t, cut)
	require.NoError(t, migrate(db, all[:cut]))
	ctx := context.Background()
	ffRegister(t, db, map[string]core.Isolation{"example-app": core.IsolationOpen, "example-web": core.IsolationOpen,
		"example-data": core.IsolationConfidential, "example-vault": core.IsolationSealed})
	require.NoError(t, SetProjectFamilies(ctx, db, map[string][]string{"example-co": {"example-app", "example-web"}}))

	require.NoError(t, migrate(db, all))
	families, err := ProjectFamilies(ctx, db)
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"example-co": {"example-app", "example-web"}}, families)
	for slug, want := range map[string]core.Isolation{"example-app": core.IsolationOpen,
		"example-data": core.IsolationConfidential, "example-vault": core.IsolationSealed} {
		f, err := FenceOf(ctx, db, slug)
		require.NoError(t, err)
		require.Equal(t, Fence{Project: slug, Inner: want, Outer: want}, f)
	}
	fenced, err := FencedFamilies(ctx, db)
	require.NoError(t, err)
	require.Empty(t, fenced)
	topo, err := FenceTopology(ctx, db)
	require.NoError(t, err)
	require.True(t, topo.Empty())
	sibs, err := SiblingProjects(ctx, db, "example-app")
	require.NoError(t, err)
	require.Equal(t, []string{"example-web"}, sibs)
}
