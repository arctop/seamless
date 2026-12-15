package store

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
)

// A restricted entry's converse list (migration 078) in the store: the reach
// a request records, the conditions judged against the row whichever path
// opens it -- at most two hours, no release, a session of the owner's own
// account on the other side -- the events filed in the conversation's project
// alone, and the confinement its requester's deliveries record. Generic names
// only, over the fences fixture (ffDB).

// bcConverse files requester's converse request to talk into project.
func bcConverse(t *testing.T, db *sql.DB, requester core.Session, project, duration string) BoardConversation {
	t.Helper()
	c, filed, err := RequestBoardConversation(context.Background(), db, BoardConversationRequest{Project: project,
		Reason: "ask how the release notes read", Duration: duration,
		Requester: BoardConversationParty{Session: requester.ID, Account: requester.Account, Home: requester.ProjectSlug},
		TTL:       15 * time.Minute, Reach: BoardConversationReachConverse}, ffNow)
	require.NoError(t, err)
	require.True(t, filed)
	return c
}

// bcAccountSession records an active session of a restricted account.
func bcAccountSession(t *testing.T, db *sql.DB, name, home, account string) core.Session {
	t.Helper()
	s := core.Session{ID: crID(t), Name: name, ProjectSlug: home, Status: core.SessionActive, Host: "laptop",
		Account: account, CreatedAt: ffNow, UpdatedAt: ffNow}
	require.NoError(t, CreateSession(context.Background(), db, s))
	return s
}

// The row keeps the reach the request was asked with; a converse request
// asks for two hours at most, and an unknown reach is refused.
func TestBoardConversation_ConverseRequestRecordsItsReach(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcAccountSession(t, db, "agent:cc/da-1", ffCoA, "agent")

	for _, d := range []string{"4h", "3h"} {
		_, _, err := RequestBoardConversation(ctx, db, BoardConversationRequest{Project: ffSafe, Duration: d,
			Requester: BoardConversationParty{Session: req.ID, Account: "agent", Home: ffCoA}, TTL: time.Minute,
			Reach: BoardConversationReachConverse}, ffNow)
		require.ErrorIs(t, err, ErrBoardConversationInvalid, d)
	}
	_, _, err := RequestBoardConversation(ctx, db, BoardConversationRequest{Project: ffSafe, Duration: "1h",
		Requester: BoardConversationParty{Session: req.ID, Account: "agent", Home: ffCoA}, TTL: time.Minute,
		Reach: "everything"}, ffNow)
	require.ErrorIs(t, err, ErrBoardConversationInvalid)

	c := bcConverse(t, db, req, ffSafe, "2h")
	require.True(t, c.Converse())
	got, err := BoardConversationByID(ctx, db, c.ID)
	require.NoError(t, err)
	require.Equal(t, BoardConversationReachConverse, got.Reach, "the row keeps it")
	require.Equal(t, ffSafe, got.EventProject(), "its events are filed in its project")

	plain := bcRequest(t, db, bcSession(t, db, "cc/hub-a", ffCoA), ffSafe)
	require.False(t, plain.Converse())
	require.Equal(t, ffCoA, plain.EventProject(), "every other conversation's in the requester's home")

	// The owner's open hash covers the reach: a proof over one is never a
	// proof over the other.
	party := BoardConversationParty{Session: crID(t), Home: ffSafe}
	withReach, err := BoardConversationOpenHash(got, party, "1h", false, bcLimits)
	require.NoError(t, err)
	got.Reach = ""
	without, err := BoardConversationOpenHash(got, party, "1h", false, bcLimits)
	require.NoError(t, err)
	require.NotEqual(t, withReach, without)
}

// Whichever path decides, the store opens a converse conversation only with
// a session of the owner's own account, for at most two hours, and with no
// release; the owner picks from the owner's sessions alone.
func TestBoardConversation_ConverseOpensOnlyOnItsConditions(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcAccountSession(t, db, "agent:cc/da-1", ffCoA, "agent")
	owners := bcSession(t, db, "cc/safe-a", ffSafe)
	agents := bcAccountSession(t, db, "agent:cc/safe-b", ffSafe, "agent")
	other := bcAccountSession(t, db, "helper:cc/safe-c", ffSafe, "helper")
	c := bcConverse(t, db, req, ffSafe, "session")

	cands, err := BoardConversationCandidates(ctx, db, c)
	require.NoError(t, err)
	require.Len(t, cands, 1, "the owner's own sessions alone")
	require.Equal(t, owners.ID, cands[0].ID)
	for _, s := range []core.Session{agents, other} {
		_, err := BoardConversationCounterpart(ctx, db, c, s.ID)
		require.ErrorIs(t, err, ErrBoardConversationInvalid, "a restricted account's session (%s)", s.Account)
	}

	party, err := BoardConversationCounterpart(ctx, db, c, owners.ID)
	require.NoError(t, err)
	decide := func(duration string, length time.Duration, release bool) error {
		hash, err := BoardConversationOpenHash(c, party, duration, release, bcLimits)
		require.NoError(t, err)
		_, err = OpenBoardConversation(ctx, db, c.ID, BoardConversationDecision{Counterpart: owners.ID,
			Duration: duration, Length: length, Release: release, Limits: bcLimits, Proof: "daemon",
			By: "daemon-account", Hash: hash}, ffNow)
		return err
	}
	require.ErrorIs(t, decide("1h", time.Hour, true), ErrBoardConversationInvalid, "no release")
	require.ErrorIs(t, decide("4h", 4*time.Hour, false), ErrBoardConversationInvalid, "not past two hours")
	require.ErrorIs(t, decide("session", 3*time.Hour, false), ErrBoardConversationInvalid,
		"a session's length is cut to two hours before it gets here")
	require.NoError(t, decide("session", 2*time.Hour, false))

	open, err := BoardConversationByID(ctx, db, c.ID)
	require.NoError(t, err)
	require.Equal(t, BoardConversationOpen, open.StateAt(ffNow))
	require.Equal(t, ffNow.Add(2*time.Hour), open.ExpiresAt)
	e := BoardConversationEvent(core.EventBoardConversationOpened, open)
	require.Equal(t, ffSafe, e.ProjectSlug, "filed in its project, never the requester's home")
	require.Equal(t, BoardConversationReachConverse, e.Payload["reach"])
	require.Equal(t, req.ID, e.SessionID)
}

// What a converse conversation's requester hears confines its tab to that
// project (access.Grants.ConverseHeard); its counterpart, which works there
// already, is confined to nothing, and an ordinary conversation's requester
// is held to its label alone.
func TestSessionClearance_ConverseHeardByItsRequesterAlone(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcAccountSession(t, db, "agent:cc/da-1", ffCoA, "agent")
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	c := bcConverse(t, db, req, ffSafe, "1h")
	c = bcOpenConverse(t, db, c, safe)
	at := ffNow.Add(time.Minute)

	before, err := SessionClearance(ctx, db, req.ID, at)
	require.NoError(t, err)
	require.Empty(t, before.ConverseHeard())
	require.False(t, before.ConverseConfines(""))

	for _, s := range []core.Session{req, safe} {
		h, err := HolderOfSession(s.ID)
		require.NoError(t, err)
		require.NoError(t, RecordHeldDelivery(ctx, db, HeldDelivery{Holders: []Holder{h}, Entries: []string{ffSafe},
			Via: HeldViaConversation, Ref: c.ID, SessionID: s.ID}, at))
	}
	g, err := SessionClearance(ctx, db, req.ID, at)
	require.NoError(t, err)
	require.Equal(t, []string{ffSafe}, g.ConverseHeard())
	require.False(t, g.ConverseConfines(ffSafe), "the conversation's own project")
	for _, p := range []string{"", ffCoA, ffCoB, ffOpen} {
		require.True(t, g.ConverseConfines(p), "anything else: %q", p)
	}
	cp, err := SessionClearance(ctx, db, safe.ID, at)
	require.NoError(t, err)
	require.Empty(t, cp.ConverseHeard(), "the counterpart works there already")

	// An ordinary conversation's requester hears the same project and is
	// held to its label, never to converse's confinement.
	hub := bcSession(t, db, "cc/hub-a", ffCoA)
	plain := bcOpen(t, db, bcRequest(t, db, hub, ffSafe), bcSession(t, db, "cc/safe-b", ffSafe), false, bcLimits,
		time.Hour)
	h, err := HolderOfSession(hub.ID)
	require.NoError(t, err)
	require.NoError(t, RecordHeldDelivery(ctx, db, HeldDelivery{Holders: []Holder{h}, Entries: []string{ffSafe},
		Via: HeldViaConversation, Ref: plain.ID, SessionID: hub.ID}, at))
	ordinary, err := SessionClearance(ctx, db, hub.ID, at)
	require.NoError(t, err)
	require.Empty(t, ordinary.ConverseHeard())
	require.Contains(t, ordinary.Label(), ffSafe)
}

// bcOpenConverse opens converse conversation c with counterpart for an hour.
func bcOpenConverse(t *testing.T, db *sql.DB, c BoardConversation, counterpart core.Session) BoardConversation {
	t.Helper()
	ctx := context.Background()
	party, err := BoardConversationCounterpart(ctx, db, c, counterpart.ID)
	require.NoError(t, err)
	hash, err := BoardConversationOpenHash(c, party, c.Duration, false, bcLimits)
	require.NoError(t, err)
	open, err := OpenBoardConversation(ctx, db, c.ID, BoardConversationDecision{Counterpart: counterpart.ID,
		Duration: c.Duration, Length: time.Hour, Limits: bcLimits, Proof: "daemon", By: "daemon-account",
		Hash: hash}, ffNow)
	require.NoError(t, err)
	return open
}

// access.reach_changed: one event per account and list that differs, the
// first record marked as the baseline, nothing for lists that only moved
// order, and the record round-trips normalized.
func TestReachChanges_OnePerChangedList(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)

	_, had, err := RecordedReachLists(ctx, db)
	require.NoError(t, err)
	require.False(t, had)

	first := ReachLists{"agent": {"control": {ffCoB, ffCoA}, "converse": {ffSafe}, "open": {ffOpen}}}
	baseline := ReachChanges(ReachLists{}, first, true)
	require.Len(t, baseline, 2, "control and converse; open is not audited")
	for _, e := range baseline {
		require.Equal(t, core.EventAccessReachChanged, e.Kind)
		require.Equal(t, "agent", e.Payload["entry_account"])
		require.Equal(t, true, e.Payload["baseline"])
		require.Equal(t, []string{}, e.Payload["old"])
	}
	require.Equal(t, "control", baseline[0].Payload["list"])
	require.Equal(t, []string{ffCoA, ffCoB}, baseline[0].Payload["new"], "sorted")
	require.NoError(t, SetRecordedReachLists(ctx, db, first))

	prev, had, err := RecordedReachLists(ctx, db)
	require.NoError(t, err)
	require.True(t, had)
	require.Equal(t, NormalizeReachLists(first), prev)
	require.Empty(t, ReachChanges(prev, ReachLists{"agent": {"control": {ffCoA, ffCoB, ffCoA}, "converse": {ffSafe}}},
		false), "the same slugs in another order")

	next := ReachLists{
		"agent":        {"control": {ffCoA, ffCoB}, "grantable": {ffVault}},
		"helper@relay": {"converse": {ffSafe}},
	}
	changes := ReachChanges(prev, next, false)
	require.Len(t, changes, 3)
	byList := map[string]core.Event{}
	for _, e := range changes {
		_, isBaseline := e.Payload["baseline"]
		require.False(t, isBaseline)
		byList[e.Payload["entry_account"].(string)+"/"+e.Payload["list"].(string)] = e
	}
	require.Equal(t, []string{ffSafe}, byList["agent/converse"].Payload["old"])
	require.Equal(t, []string{}, byList["agent/converse"].Payload["new"])
	require.Equal(t, []string{ffVault}, byList["agent/grantable"].Payload["new"])
	require.Equal(t, []string{ffSafe}, byList["helper@relay/converse"].Payload["new"])
}

// A tab that heard a converse conversation sends nothing on the board to any
// project but that conversation's: not to its own home's unit, an open
// project or another family, inside a conversation's leg or out of one; the
// conversation's own leg still carries its text both ways.
func TestBoardEdge_ConverseHeardSendsOnlyIntoItsProject(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcAccountSession(t, db, "agent:cc/da-1", ffCoA, "agent")
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	c := bcOpenConverse(t, db, bcConverse(t, db, req, ffSafe, "1h"), safe)
	at := ffNow.Add(time.Minute)
	h, err := HolderOfSession(req.ID)
	require.NoError(t, err)
	require.NoError(t, RecordHeldDelivery(ctx, db, HeldDelivery{Holders: []Holder{h}, Entries: []string{ffSafe},
		Via: HeldViaConversation, Ref: c.ID, SessionID: req.ID}, at))
	g, err := SessionClearance(ctx, db, req.ID, at)
	require.NoError(t, err)

	for _, to := range []string{ffCoA, ffCoB, ffOpen, ffSeal, ffVault} {
		e, err := BoardEdge(ctx, db, ffCoA, to, BoardLeg{}, g)
		require.NoError(t, err)
		require.Equal(t, BoardClassNone, e.Class, "into %s", to)
		require.Equal(t, BoardWhyConverse, e.Why, "into %s", to)
	}
	// Another conversation's leg changes nothing: the confinement is judged
	// before any leg.
	other := bcOpen(t, db, bcRequest(t, db, bcSession(t, db, "cc/hub-b", ffCoB), ffSafe),
		bcSession(t, db, "cc/safe-b", ffSafe), false, bcLimits, time.Hour)
	e, err := BoardEdge(ctx, db, ffCoA, ffCoB, BoardLeg{Conversation: other.ID, From: req.ID, To: safe.ID, At: at}, g)
	require.NoError(t, err)
	require.Equal(t, BoardWhyConverse, e.Why)

	e, err = BoardEdge(ctx, db, ffCoA, ffSafe, BoardLeg{Conversation: c.ID, From: req.ID, To: safe.ID, At: at}, g)
	require.NoError(t, err)
	require.Equal(t, BoardClassFree, e.Class, "its own conversation's leg")
	e, err = BoardEdge(ctx, db, ffCoA, ffCoB, BoardLeg{})
	require.NoError(t, err)
	require.Equal(t, BoardClassFree, e.Class, "the same edge for a tab that heard nothing")
}
