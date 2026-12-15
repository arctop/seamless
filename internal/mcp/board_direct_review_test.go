package mcp_test

// board_direct's DA-T7a fixes (task 01M9VE76NFX90JTM7RVDA2G14R, note "DA-T7a
// review", findings B1 and B2). The three TestBoardDirectReview_ tests came
// from the review's branch, where each failed on the reviewed tree; the rest
// pin what the fixes keep. Generic names only.
//
//   - B1: a thread board_direct began is marked (store.BoardMessage.Direct),
//     and a reply or correction in it, and its delivery, judge the unit
//     again: once either session has left it, the thread reaches nothing and
//     answers as a session that is no longer live.
//   - B2: the unit is judged by both accounts' own rules: each must reach both
//     homes, so neither side's entry is widened by the other's board_direct.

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

// bdxPolicy replaces the rig's policy with one holding entries.
func bdxPolicy(t *testing.T, r *bdxRig, entries ...config.RestrictedAccount) {
	t.Helper()
	pol, err := access.New(config.PeerAuth{Enabled: true, Owner: "owner", Restricted: entries},
		func(name string) (access.Account, error) {
			if uid, ok := bdxUIDs[name]; ok {
				return access.Account{UID: uid, Name: name}, nil
			}
			return access.Account{}, fmt.Errorf("unknown account %q", name)
		})
	require.NoError(t, err)
	r.pol = pol
}

// bdxGone is the answer to a reply whose other end is no longer live: the
// one a reply in a board_direct thread gets once the unit is gone.
func bdxGone(id string) string {
	return fmt.Sprintf("board_post: the session at the other end of message %s is not live: the board reaches only a "+
		"live session", id)
}

// bdxDirect reports the stored mark of message id.
func bdxDirect(t *testing.T, r *bdxRig, id any) bool {
	t.Helper()
	s, _ := id.(string)
	m, found, err := store.BoardMessageByID(r.ctx, r.db, s)
	require.NoError(t, err)
	require.True(t, found, "message %s", s)
	return m.Direct
}

// B1: once the hub has named another account's session in the unit, reply_to
// on the hub's OWN direct message (the correction path) no longer reaches
// that session once it leaves the unit, and answers as a session that is no
// longer live: neither "takes only typed control messages" (it is in a
// compartment) nor "opposite sides of a fence" (it left the family). Nothing
// is posted.
func TestBoardDirectReview_ReplyToOwnDirectMessageEscapesTheUnit(t *testing.T) {
	r := newBDXRig(t, true, true)
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	owner := r.agent("owner", "owner-b", bdxWeb, core.SessionActive)

	first := r.ok(hub, "board_post", bdxText(owner.sess.Name, "hello"))
	require.Equal(t, "posted", first["status"])
	firstID, _ := first["id"].(string)
	require.True(t, bdxDirect(t, r, firstID), "a post board_direct addressed carries the mark")

	// The owner's session moves into the family's compartment.
	bdxMove(t, r, owner.sess, bdxVault)
	missing := r.asMissing(hub, bdxText(owner.sess.Name, "x"), owner.sess.Name)
	require.Equal(t, missing, r.refused(hub, bdxText(owner.sess.Name, "x")),
		"by name: a compartment session answers as missing (documented)")

	viaReply := r.refused(hub, map[string]any{"reply_to": firstID, "text": "still there?"})
	ctl := map[string]any{"reply_to": firstID, "type": "control",
		"fields": map[string]any{"verb": "pause", "reason": "budget"}}
	ctlOut, ctlRefused := bdCall(t, hub.cli, "board_post", ctl)

	// ... and then outside the family.
	bdxMove(t, r, owner.sess, bdxTracker)
	outside := r.refused(hub, map[string]any{"reply_to": firstID, "text": "still there?"})

	// The documented promise: nothing about a compartment's sessions, or a
	// session outside the family, is revealed; such a session answers as a
	// missing one, and nothing of the hub's reaches it by name.
	require.True(t, ctlRefused, "a control message from the hub reached another account's compartment session: %s", ctlOut)
	require.NotContains(t, viaReply, "takes only typed control messages",
		"reply_to tells the hub the session is live and now inside a compartment")
	require.NotContains(t, outside, "opposite sides of a fence",
		"reply_to tells the hub the session is live and now outside the family")
	for _, got := range []string{viaReply, ctlOut, outside} {
		require.Equal(t, bdxGone(firstID), got)
	}
	require.Equal(t, 1, bdxCount(t, r.db), "nothing but the first message was posted")
	require.Empty(t, eventsOf(t, r.db, core.EventBoardRefused), "a session that is gone is recorded as nothing")
}

// B2: a session working in a project the hub's entry excludes does not name
// the hub's session: the hub's own rule does not reach that project, so its
// text would come from where the hub may not read. Both directions answer as
// a missing session.
func TestBoardDirectReview_RecipientAccountExcludesSenderHome(t *testing.T) {
	r := newBDXRig(t, true, true)
	bdxPolicy(t, r,
		config.RestrictedAccount{Account: bdxHub, Family: bdxFamily, Compartments: []string{bdxVault},
			Exclude: []string{bdxWeb}, BoardDirect: true},
		config.RestrictedAccount{Account: bdxMember, Family: bdxFamily})

	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	member := r.agent(bdxMember, "member-w", bdxWeb, core.SessionActive)

	// The hub may not name the member's session in web, which its entry
	// excludes: missing, as documented.
	require.Equal(t, r.asMissing(hub, bdxText(member.sess.Name, "x"), member.sess.Name),
		r.refused(hub, bdxText(member.sess.Name, "x")))

	// The other way round, a session in the excluded project names the hub's
	// no more than a missing one.
	out, refused := bdCall(t, member.cli, "board_post", bdxText(hub.sess.Name, "web's numbers: 42"))
	require.True(t, refused, "a session in a project the hub's entry excludes pushed text into the hub's context by name")
	require.Equal(t, r.asMissing(member, bdxText(hub.sess.Name, "x"), hub.sess.Name), out)
	require.Equal(t, 0, bdxCount(t, r.db))
}

// B2 (third account): an account that never set board_direct, whose
// family-shaped entry excludes the hub's home, is not addressed by the hub:
// the hub's text would come from a project the member's entry excludes. Its
// sessions in the other plain members still are, and so is a third account
// that excludes nothing.
func TestBoardDirectReview_ThirdAccountExcludesHubHome(t *testing.T) {
	r := newBDXRig(t, true, true)
	bdxPolicy(t, r,
		config.RestrictedAccount{Account: bdxHub, Family: bdxFamily, Compartments: []string{bdxVault}, BoardDirect: true},
		config.RestrictedAccount{Account: bdxMember, Family: bdxFamily, Exclude: []string{bdxApp}})
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	hubWeb := r.agent(bdxHub, "hub-w", bdxWeb, core.SessionActive)
	member := r.agent(bdxMember, "member-w", bdxWeb, core.SessionActive)

	out, refused := bdCall(t, hub.cli, "board_post", bdxText(member.sess.Name, "app's numbers: 42"))
	require.True(t, refused, "the hub pushed text from a project the member's entry excludes into the member's context")
	require.Equal(t, r.asMissing(hub, bdxText(member.sess.Name, "x"), member.sess.Name), out)
	// Nor does the member name the hub's session there.
	require.Equal(t, r.asMissing(member, bdxText(hub.sess.Name, "x"), hub.sess.Name),
		r.refused(member, bdxText(hub.sess.Name, "x")))
	require.Equal(t, 0, bdxCount(t, r.db))

	// The hub's session in web, which both entries reach, names the member's
	// and is named back.
	require.Equal(t, "posted", r.ok(hubWeb, "board_post", bdxText(member.sess.Name, "web's numbers"))["status"])
	require.Equal(t, "posted", r.ok(member, "board_post", bdxText(hubWeb.sess.Name, "noted"))["status"])
}

// A reply in a board_direct thread is marked as the thread is, from either
// end, at any depth, and is delivered while the two share the unit; once the
// one that began it moves into a compartment, the other's reply answers as a
// session that is gone. A thread a channel began is not marked, and replies
// in it go exactly as before.
func TestBoardDirect_ThreadKeepsTheMarkAndTheUnit(t *testing.T) {
	r := newBDXRig(t, true, true)
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	owner := r.agent("owner", "owner-b", bdxWeb, core.SessionActive)

	first := r.ok(hub, "board_post", bdxText(owner.sess.Name, "the window opens at 18:00"))
	reply := r.ok(owner, "board_post", map[string]any{"reply_to": first["id"], "text": "noted"})
	again := r.ok(hub, "board_post", map[string]any{"reply_to": reply["id"], "text": "thanks"})
	for _, out := range []map[string]any{first, reply, again} {
		require.Equal(t, "posted", out["status"])
		require.True(t, bdxDirect(t, r, out["id"]), "%v", out["id"])
	}
	// The first came with the owner's reply call (the notice path); the
	// hub's answer waits.
	got := bdMessages(t, r.ok(owner, "board_read", map[string]any{}))
	require.Len(t, got, 1)
	require.Equal(t, "thanks", got[0]["text"])

	// The hub's session moves into its own compartment: the owner's reply in
	// the thread answers as a session that is gone, not as a compartment's.
	bdxMove(t, r, hub.sess, bdxVault)
	againID, _ := again["id"].(string)
	require.Equal(t, bdxGone(againID), r.refused(owner, map[string]any{"reply_to": againID, "text": "and now?"}))
	require.Equal(t, bdxGone(againID), r.refused(owner, map[string]any{"reply_to": againID, "type": "status",
		"fields": map[string]any{"state": "working", "reason": "none"}}))
	bdxMove(t, r, hub.sess, bdxApp)

	// A channel's thread: the owner opens a channel in web, the hub joins it,
	// the owner posts, and the hub's reply goes to the owner's session as any
	// reply does, unmarked.
	r.ok(owner, "board_channel", map[string]any{"action": "open", "name": "ops"})
	r.ok(hub, "board_channel", map[string]any{"action": "join", "name": "ops"})
	post := r.ok(owner, "board_post", map[string]any{"to": "channel:ops", "text": "status, please"})
	answer := r.ok(hub, "board_post", map[string]any{"reply_to": post["id"], "text": "on it"})
	require.Equal(t, "session", answer["to_kind"])
	require.False(t, bdxDirect(t, r, post["id"]))
	require.False(t, bdxDirect(t, r, answer["id"]))
}

// A board_direct message waiting for a session that has since moved into a
// compartment is not shown to it, though the edge alone would let a control
// message in: the thread holds only inside the unit. The delivery records it
// as refused (edge_changed), as an edge that changed is.
func TestBoardDirect_DeliveryJudgesTheUnitAgain(t *testing.T) {
	r := newBDXRig(t, true, true)
	hub := r.agent(bdxHub, "hub-a", bdxApp, core.SessionActive)
	owner := r.agent("owner", "owner-b", bdxWeb, core.SessionActive)

	posted := r.ok(hub, "board_post", bdxControl(owner.sess.Name))
	require.Equal(t, "posted", posted["status"])
	bdxMove(t, r, owner.sess, bdxVault)

	read := r.ok(owner, "board_read", map[string]any{})
	require.Empty(t, bdMessages(t, read), "a board_direct message reached a session outside the unit")
	refusals := eventsOf(t, r.db, core.EventBoardRefused)
	require.Len(t, refusals, 1)
	require.Equal(t, "edge_changed", refusals[0]["reason"])
	require.Equal(t, posted["id"], refusals[0]["message"])

	// The hub's own session in the compartment is addressed as its own
	// account's always was: unmarked, and the control message goes.
	hubVault := r.agent(bdxHub, "hub-vault", bdxVault, core.SessionActive)
	own := r.ok(hub, "board_post", bdxControl(hubVault.sess.Name))
	require.False(t, bdxDirect(t, r, own["id"]))
	require.Len(t, bdMessages(t, r.ok(hubVault, "board_read", map[string]any{})), 1)
}
