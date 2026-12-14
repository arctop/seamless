package mcp_test

// DA-T7a review (task 01M9V3MQ3R4QMTH87XGJSQRQM9) of board_direct (DA-T5): each
// test FAILS on the reviewed tree and proves one finding of the note "DA-T7a
// review". Probes, not fixes. Generic names only.

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// bdxMove moves a session's home, as a session that re-binds to another
// project does.
func bdxMove(t *testing.T, r *bdxRig, s core.Session, project string) {
	t.Helper()
	cur, found, err := store.SessionByID(r.ctx, r.db, s.ID)
	require.NoError(t, err)
	require.True(t, found)
	cur.ProjectSlug, cur.UpdatedAt = project, time.Now().UTC()
	require.NoError(t, store.UpdateSession(r.ctx, r.db, cur))
}

// REVIEW-D: once the hub has named another account's session in the unit,
// reply_to on the hub's OWN direct message (the "correction" path,
// boardReplyRecipient) keeps reaching that session wherever it goes -- with
// no unit check. Naming it answers "missing" once it is in a compartment or
// outside the family, but the reply path answers differently, telling the hub
// it is live and where it stands to the fence, and carries control messages
// into another account's compartment session.
func TestBoardDirectReview_ReplyToOwnDirectMessageEscapesTheUnit(t *testing.T) {
	r := newBDXRig(t, true, true)
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	owner := r.agent("owner", "owner-b", bdxWeb, core.SessionActive)

	first := r.ok(hub, "board_post", bdxText(owner.sess.Name, "hello"))
	require.Equal(t, "posted", first["status"])
	firstID, _ := first["id"].(string)

	// The owner's session moves into the family's compartment.
	bdxMove(t, r, owner.sess, bdxVault)
	missing := r.asMissing(hub, bdxText(owner.sess.Name, "x"), owner.sess.Name)
	require.Equal(t, missing, r.refused(hub, bdxText(owner.sess.Name, "x")),
		"by name: a compartment session answers as missing (documented)")

	viaReply := r.refused(hub, map[string]any{"reply_to": firstID, "text": "still there?"})
	t.Logf("compartment, reply_to text refusal: %s", viaReply)
	ctl := map[string]any{"reply_to": firstID, "type": "control",
		"fields": map[string]any{"verb": "pause", "reason": "budget"}}
	ctlOut, ctlRefused := bdCall(t, hub.cli, "board_post", ctl)
	t.Logf("compartment, reply_to control: refused=%v %s", ctlRefused, ctlOut)

	// ... and then outside the family.
	bdxMove(t, r, owner.sess, bdxTracker)
	outside := r.refused(hub, map[string]any{"reply_to": firstID, "text": "still there?"})
	t.Logf("outside the family, reply_to text refusal: %s", outside)

	// The documented promise: nothing about a compartment's sessions, or a
	// session outside the family, is revealed; such a session answers as a
	// missing one, and nothing of the hub's reaches it by name.
	require.False(t, !ctlRefused, "a control message from the hub reached another account's compartment session")
	require.NotContains(t, viaReply, "takes only typed control messages",
		"reply_to tells the hub the session is live and now inside a compartment")
	require.NotContains(t, outside, "opposite sides of a fence",
		"reply_to tells the hub the session is live and now outside the family")
}

// REVIEW-B: the unit is judged with the SENDER's reach only
// (access.Visible(ctx, home) in boardDirectRecipient). A recipient whose
// account excludes the sender's home is still addressable: a session working
// in a project the hub's entry excludes names the hub's session, and its text
// is delivered into the hub's context, while the hub cannot name that session
// back (asymmetric unit).
func TestBoardDirectReview_RecipientAccountExcludesSenderHome(t *testing.T) {
	r := newBDXRig(t, true, true)
	pol, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: bdxHub, Family: bdxFamily, Compartments: []string{bdxVault}, Exclude: []string{bdxWeb}, BoardDirect: true},
		{Account: bdxMember, Family: bdxFamily},
	}}, func(name string) (access.Account, error) {
		if uid, ok := bdxUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	r.pol = pol

	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	member := r.agent(bdxMember, "member-w", bdxWeb, core.SessionActive)

	// The hub may not name the member's session in web, which its entry
	// excludes: missing, as documented.
	require.Equal(t, r.asMissing(hub, bdxText(member.sess.Name, "x"), member.sess.Name),
		r.refused(hub, bdxText(member.sess.Name, "x")))

	// The other way round, a session in the excluded project names the hub's.
	out, refused := bdCall(t, member.cli, "board_post", bdxText(hub.sess.Name, "web's numbers: 42"))
	t.Logf("member(web) -> hub(app): refused=%v %s", refused, out)
	if !refused {
		got := bdMessages(t, r.ok(hub, "board_read", map[string]any{}))
		t.Logf("hub reads: %v", got)
	}
	require.True(t, refused, "a session in a project the hub's entry excludes pushed text into the hub's context by name")
}

// REVIEW-B (third account): an account that never set board_direct, whose
// family-shaped entry excludes the hub's home, is still addressed by the hub
// by name, and is shown text posted from the project its entry excludes.
func TestBoardDirectReview_ThirdAccountExcludesHubHome(t *testing.T) {
	r := newBDXRig(t, true, true)
	pol, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: []config.RestrictedAccount{
		{Account: bdxHub, Family: bdxFamily, Compartments: []string{bdxVault}, BoardDirect: true},
		{Account: bdxMember, Family: bdxFamily, Exclude: []string{bdxApp}},
	}}, func(name string) (access.Account, error) {
		if uid, ok := bdxUIDs[name]; ok {
			return access.Account{UID: uid, Name: name}, nil
		}
		return access.Account{}, fmt.Errorf("unknown account %q", name)
	})
	require.NoError(t, err)
	r.pol = pol
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	member := r.agent(bdxMember, "member-w", bdxWeb, core.SessionActive)

	out, refused := bdCall(t, hub.cli, "board_post", bdxText(member.sess.Name, "app's numbers: 42"))
	t.Logf("hub(app) -> member(web, excludes app): refused=%v %s", refused, out)
	if !refused {
		t.Logf("member reads: %v", bdMessages(t, r.ok(member, "board_read", map[string]any{})))
	}
	require.True(t, refused, "the hub pushed text from a project the member's entry excludes into the member's context")
}
