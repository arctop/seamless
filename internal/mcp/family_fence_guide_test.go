package mcp_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// The family fences guide (docs-src/guides/family-fences.md, "Plain members
// and compartments") tells the owner in a table what each side may write, and
// under it the two ways a compartment's work reaches a plain member. Nothing
// generates that table, and it once promised a write grant no request could
// ask for (Seamless task 01M9E344WAHZMD65KBEDERCYPJ). These tests hold the
// two rows about writing outward to the code: a change to what the fences let
// through, or to what a request may ask for, fails here until the guide says
// the same (edit the page in the same change and run make docs).

const (
	fgCompartmentRow = "| a confidential compartment | a plain member | yes | no, and no request opens it (two ways that work are below) |"
	fgOutsideRow     = "| only through a [standing flow](#standing-flows) from a plain member, or, into a confidential project, " +
		"a write grant you approve, never when the family or the compartment is sealed |"
)

// fgStates requires the guide to state each phrase, every run of white space
// read as one space (its prose is wrapped at 80 columns).
func fgStates(t *testing.T, phrases ...string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs-src", "guides", "family-fences.md"))
	require.NoError(t, err)
	page := strings.Join(strings.Fields(string(raw)), " ")
	for _, p := range phrases {
		require.Contains(t, page, p, "the family fences guide states it")
	}
}

// fgRig is the read grants' daemon with the fixture's family fenced, and one
// conversation homed in home.
func fgRig(t *testing.T, home string) (*grantRig, *mcpclient.Client) {
	t.Helper()
	r := newGrantRig(t, true)
	ctx := context.Background()
	ffFence(t, ctx, r.db)
	seedAgentAmbient(t, ctx, r.db, "cc/guide-agent", home, "/work/"+home, "6262.1")
	return r, dialAgent(t, ctx, r.url, "6262.1")
}

func fgMemory(project string) map[string]any {
	return map[string]any{"name": "probe", "kind": "reference", "description": "d", "body": "b\n", "project": project}
}

// role changes a member's role as the owner confirms it, on the rig's clock:
// a live grant is one that is live then, so the change must read the same one.
func (r *grantRig) role(project string, own core.Isolation) store.FamilyChangePreview {
	r.t.Helper()
	ctx := context.Background()
	c := store.FamilyChange{Kind: store.FamilyChangeRole, Family: ffCo, Project: project, Own: own}
	p, err := store.PreviewFamilyChange(ctx, r.db, c, r.clock())
	require.NoError(r.t, err)
	_, err = store.ApplyFamilyChange(ctx, r.db, c, store.FamilyDecision{Hash: p.Hash, Proof: store.FamilyProofConfirm,
		DecidedBy: store.FamilyDecidedByOwner}, r.clock())
	require.NoError(r.t, err)
	return p
}

// approveWrite approves the request a refusal names as read and write.
func (r *grantRig) approveWrite(refusal string) {
	r.t.Helper()
	ctx := context.Background()
	short := gShort.FindString(refusal)
	require.NotEmpty(r.t, short, refusal)
	a, err := r.grants.Resolve(ctx, short)
	require.NoError(r.t, err)
	require.Equal(r.t, store.AccessKindGrant, a.Kind)
	require.Equal(r.t, store.GrantAccessWrite, a.RequestedAccess)
	facts, err := r.grants.Facts(ctx, a.ID)
	require.NoError(r.t, err)
	_, err = r.grants.Approve(ctx, approval.Decision{ID: a.ID, Duration: approval.For1h, Digest: facts.Digest,
		Proof: approval.Proof{Kind: approval.ProofKey}, Access: "read-write"})
	require.NoError(r.t, err)
}

func (r *grantRig) requests() int { return r.count(`SELECT COUNT(*) FROM access_approvals`) }

// The table's row: a confidential compartment writes nothing into a plain
// member of its family, and no request opens it. The refused write files
// nothing and offers nothing, and the explicit ask is told there is nothing to
// ask for, whichever way it asks.
func TestFamilyFenceGuide_ACompartmentWritesIntoNoPlainMember(t *testing.T) {
	fgStates(t, fgCompartmentRow, "is answered that there is nothing to request")
	r, cli := fgRig(t, ffVault)
	require.Equal(t, "memory_write: this session holds content from "+ffVault+", family:"+ffCo+", so it writes only into "+
		ffVault+": a write into project "+ffApp+" is refused", r.refused(cli, "memory_write", fgMemory(ffApp)))
	for _, ask := range []map[string]any{{"project": ffApp, "write": true}, {"project": ffApp}} {
		require.Equal(t, "access_request: that project is neither confidential nor sealed: nothing to request",
			r.refused(cli, "access_request", ask), "%v", ask)
	}
	require.Zero(t, r.requests(), "nothing was filed")
	require.Zero(t, r.count(`SELECT COUNT(*) FROM memories_index WHERE project = ?`, ffApp))

	// Without access requests the fence refuses alone, and offers no grant.
	ctx := context.Background()
	url, db := newServer(t)
	ffFence(t, ctx, db)
	isErr, text := callErr(t, ctx, bindClient(t, ctx, db, url, ffVault), "memory_write", fgMemory(ffApp))
	require.True(t, isErr)
	require.Equal(t, "memory_write: this session is bound to confidential project "+ffVault+", a compartment of family "+
		ffCo+": writes outside it are disabled", text)
}

// The first way under the table: a conversation working in the plain member
// asks for a read grant of the compartment, and once it is approved writes
// what it read there into its own home, and into no other plain member.
func TestFamilyFenceGuide_ThePlainMemberReadsTheCompartmentAndWritesAtHome(t *testing.T) {
	fgStates(t, "**Ask from the plain member.** A conversation working in `example-app` asks for a read grant of "+
		"`example-vault`. Once you approve it, that conversation may write what it read there into `example-app`, and into "+
		"no other plain member.")
	r, cli := fgRig(t, ffApp)
	_, note, _ := ffItems(t, context.Background(), r.bind(ffVault, "cc/vault"), ffVault, "vault content")

	r.approveKey(gShort.FindString(r.refused(cli, "notes_read", map[string]any{"id": note})), approval.For1h)
	items, isErr := r.call(cli, "notes_read", map[string]any{"id": note})
	require.False(t, isErr, "%v", items)
	require.Contains(t, items[0], "vault content")

	copied := map[string]any{"title": "copied out", "body": "vault content"}
	require.Equal(t, ffApp, r.ok(cli, "notes_create", copied)["project"])
	copied["project"] = ffWeb
	require.Equal(t, "notes_create: this session holds content from "+ffVault+", family:"+ffCo+", so it writes only into "+
		ffApp+", "+ffVault+": a write into project "+ffWeb+" is refused", r.refused(cli, "notes_create", copied))
}

// The second way: while the plain member is a compartment, the first
// compartment's conversation asks for a write grant of it as for any other,
// and making it plain again is a release that ends the grant. The refusal of
// the next write is the fence's own, since the approval still clears the
// content: it names no grant to ask for, because there is none.
func TestFamilyFenceGuide_FencingThePlainMemberForAWhile(t *testing.T) {
	fgStates(t, "**Fence the plain member for a while.** Make `example-app` a confidential compartment, which is a "+
		"tightening. Now the conversation in `example-vault` can ask for a write grant of it.",
		"make `example-app` plain again: that is a **release**", "and it ends the grant.")
	r, cli := fgRig(t, ffVault)

	require.False(t, r.role(ffApp, core.IsolationConfidential).Effects.Release, "a tightening")
	r.approveWrite(r.refused(cli, "memory_write", fgMemory(ffApp)))
	items, isErr := r.call(cli, "memory_write", fgMemory(ffApp))
	require.False(t, isErr, "%v", items)

	require.True(t, r.role(ffApp, core.IsolationOpen).Effects.Release, "a release")
	filed := r.requests()
	require.Equal(t, "memory_write: this conversation works in confidential project "+ffVault+", a compartment of family "+
		ffCo+": no grant opens its writes into project "+ffApp+" -- write in "+ffVault+"; a conversation working in "+ffApp+
		" can ask the owner for a read grant of "+ffVault+" and write there itself",
		r.refused(cli, "memory_write", fgMemory(ffApp)))
	require.Equal(t, "access_request: that project is neither confidential nor sealed: nothing to request",
		r.refused(cli, "access_request", map[string]any{"project": ffApp, "write": true}))
	require.Equal(t, filed, r.requests(), "nothing more was filed")
}

// The table's last row: out of the family, a plain member writes into an open
// project only through a standing flow, a compartment not even then, and
// either into a confidential one by a write grant; nothing asks for a grant
// from a sealed family or a sealed compartment.
func TestFamilyFenceGuide_AMemberWritesOutsideItsFamily(t *testing.T) {
	const labA, labVault = "example-lab-a", "example-lab-vault"
	fgStates(t, fgOutsideRow)
	for _, home := range []string{ffApp, ffVault} {
		t.Run(home, func(t *testing.T) {
			r, cli := fgRig(t, home)
			ask := map[string]any{"project": ffOut, "write": true}
			require.Contains(t, r.refused(cli, "memory_write", fgMemory(ffOut)), "a write into project "+ffOut+" is refused")
			require.Equal(t, "access_request: that project is neither confidential nor sealed: nothing to request",
				r.refused(cli, "access_request", ask))
			require.Zero(t, r.requests(), "no request opens an open project")

			storetest.FamilyChange(t, r.db, store.FamilyChange{Kind: store.FamilyChangeFlowAdd, Family: ffCo, Project: ffOut,
				Kinds: []string{core.ItemKindTask}})
			items, isErr := r.call(cli, "tasks_add", map[string]any{"title": "filed outside", "project": ffOut})
			require.Equal(t, home == ffVault, isErr, "a standing flow carries a plain member's task alone: %v", items)

			r.approveWrite(r.refused(cli, "memory_write", fgMemory(gLegal)))
			items, isErr = r.call(cli, "memory_write", fgMemory(gLegal))
			require.False(t, isErr, "a write grant opens a confidential project: %v", items)
		})
	}
	for _, home := range []string{ffSafe, labA, labVault} {
		t.Run(home, func(t *testing.T) {
			r := newGrantRig(t, true)
			ctx := context.Background()
			ffFence(t, ctx, r.db)
			storetest.FenceFamily(t, r.db, "example-lab", core.IsolationSealed, map[string]core.Isolation{
				labA: core.IsolationOpen, labVault: core.IsolationConfidential})
			seedAgentAmbient(t, ctx, r.db, "cc/guide-agent", home, "/work/"+home, "6363.1")
			cli := dialAgent(t, ctx, r.url, "6363.1")
			require.Contains(t, r.refused(cli, "memory_write", fgMemory(gLegal)), "a write into project "+gLegal+" is refused")
			require.Equal(t, "access_request: a sealed project's session asks for no other project: nothing to request",
				r.refused(cli, "access_request", map[string]any{"project": gLegal, "write": true}))
			require.Zero(t, r.requests())
		})
	}
}
