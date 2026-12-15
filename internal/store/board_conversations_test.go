package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

// Board conversations (plan dispatcher-hub, DA-T4) in the store: a request,
// the owner's opening bound to the hash of exactly its choices, the edge leg
// that is the pair's alone, the ends and their one-time records, the limits
// judged in the post's own transaction, and the label a delivery grows.
// Generic names only, over the fences fixture (ffDB).

var bcLimits = BoardConversationLimits{MaxMessages: 200, MaxBytes: 262144, MaxTextBytes: 4096}

// bcSession records an active session working in home.
func bcSession(t *testing.T, db *sql.DB, name, home string) core.Session {
	t.Helper()
	s := core.Session{ID: crID(t), Name: name, ProjectSlug: home, Status: core.SessionActive, Host: "laptop",
		CreatedAt: ffNow, UpdatedAt: ffNow}
	require.NoError(t, CreateSession(context.Background(), db, s))
	return s
}

// bcRequest files requester's request to talk into project.
func bcRequest(t *testing.T, db *sql.DB, requester core.Session, project string) BoardConversation {
	t.Helper()
	c, filed, err := RequestBoardConversation(context.Background(), db, BoardConversationRequest{Project: project,
		Reason: "compare the two release notes", Duration: "1h",
		Requester: BoardConversationParty{Session: requester.ID, Home: requester.ProjectSlug}, TTL: 15 * time.Minute}, ffNow)
	require.NoError(t, err)
	require.True(t, filed)
	return c
}

// bcOpen opens c with counterpart for length, as the owner chose, under limits.
func bcOpen(t *testing.T, db *sql.DB, c BoardConversation, counterpart core.Session, release bool,
	limits BoardConversationLimits, length time.Duration) BoardConversation {
	t.Helper()
	ctx := context.Background()
	party, err := BoardConversationCounterpart(ctx, db, c, counterpart.ID)
	require.NoError(t, err)
	hash, err := BoardConversationOpenHash(c, party, "1h", release, limits)
	require.NoError(t, err)
	open, err := OpenBoardConversation(ctx, db, c.ID, BoardConversationDecision{Counterpart: counterpart.ID,
		Duration: "1h", Length: length, Release: release, Limits: limits, Proof: "daemon", By: "daemon-account",
		Hash: hash}, ffNow)
	require.NoError(t, err)
	return open
}

// bcPost posts body from one session to another inside conversation c.
func bcPost(ctx context.Context, db *sql.DB, c BoardConversation, from, to, body string, at time.Time) error {
	_, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: at, Sender: BoardSender{Session: from},
		ToKind: BoardToSession, ToSession: to, Type: BoardText, Body: body, Conversation: c.ID})
	return err
}

// One waiting request per session and project; the owner opens it once, and
// only with the hash of exactly the choices made: another counterpart,
// duration, release or limits is a hash that moved, and a second approval of
// the same id is refused, as is a denial after the opening.
func TestBoardConversation_OpensOnceWithTheHashOfItsChoices(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcSession(t, db, "cc/hub-a", ffCoA)
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	web := bcSession(t, db, "cc/web-a", ffCoB)

	c := bcRequest(t, db, req, ffSafe)
	require.Equal(t, BoardConversationRequested, c.StateAt(ffNow))
	again, filed, err := RequestBoardConversation(ctx, db, BoardConversationRequest{Project: ffSafe, Duration: "1h",
		Requester: BoardConversationParty{Session: req.ID, Home: ffCoA}, TTL: time.Minute}, ffNow)
	require.NoError(t, err)
	require.False(t, filed, "the waiting one is returned")
	require.Equal(t, c.ID, again.ID)
	_, _, err = RequestBoardConversation(ctx, db, BoardConversationRequest{Project: ffCoA, Duration: "1h",
		Requester: BoardConversationParty{Session: req.ID, Home: ffCoA}, TTL: time.Minute}, ffNow)
	require.ErrorIs(t, err, ErrBoardConversationInvalid, "not into its own home")

	for _, who := range []string{req.ID, web.ID, "01NOSUCHSESSION"} {
		_, err := BoardConversationCounterpart(ctx, db, c, who)
		require.ErrorIs(t, err, ErrBoardConversationInvalid, "%s works nowhere in %s", who, ffSafe)
	}
	cands, err := BoardConversationCandidates(ctx, db, c)
	require.NoError(t, err)
	require.Len(t, cands, 1)
	require.Equal(t, safe.ID, cands[0].ID)

	party, err := BoardConversationCounterpart(ctx, db, c, safe.ID)
	require.NoError(t, err)
	hash, err := BoardConversationOpenHash(c, party, "1h", false, bcLimits)
	require.NoError(t, err)
	for name, d := range map[string]BoardConversationDecision{
		"release":  {Counterpart: safe.ID, Duration: "1h", Release: true},
		"duration": {Counterpart: safe.ID, Duration: "4h"},
		"limits":   {Counterpart: safe.ID, Duration: "1h", Limits: BoardConversationLimits{MaxMessages: 1}},
	} {
		if d.Limits == (BoardConversationLimits{}) {
			d.Limits = bcLimits
		}
		d.Length, d.Proof, d.By, d.Hash = time.Hour, "daemon", "daemon-account", hash
		_, err := OpenBoardConversation(ctx, db, c.ID, d, ffNow)
		require.ErrorIs(t, err, ErrBoardConversationChanged, name)
	}

	open := bcOpen(t, db, c, safe, false, bcLimits, time.Hour)
	require.Equal(t, BoardConversationOpen, open.StateAt(ffNow))
	require.Equal(t, safe.ID, open.Counterpart.Session)
	require.Equal(t, ffSafe, open.Counterpart.Home)
	require.Equal(t, ffNow.Add(time.Hour), open.ExpiresAt)
	require.Equal(t, bcLimits, open.Limits)

	_, err = OpenBoardConversation(ctx, db, c.ID, BoardConversationDecision{Counterpart: safe.ID, Duration: "1h",
		Length: time.Hour, Limits: bcLimits, Proof: "daemon", By: "daemon-account", Hash: hash}, ffNow)
	require.ErrorIs(t, err, ErrBoardConversationNotPending, "no second approval, so no extension")
	_, err = DenyBoardConversation(ctx, db, c.ID, "console", ffNow)
	require.ErrorIs(t, err, ErrBoardConversationNotPending)
}

// The leg is the pair's alone: free text both ways between its two sessions
// while it is live, each in the home it was opened for; nothing for a third
// session, a moved session or a closed or expired conversation; and the zero
// leg -- every other edge of either session -- is the matrix's, unchanged.
func TestBoardConversation_EdgeLegIsThePairsAlone(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcSession(t, db, "cc/hub-a", ffCoA)
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	third := bcSession(t, db, "cc/safe-b", ffSafe)

	before, err := BoardEdge(ctx, db, ffCoA, ffSafe, BoardLeg{})
	require.NoError(t, err)
	backBefore, err := BoardEdge(ctx, db, ffSafe, ffCoA, BoardLeg{})
	require.NoError(t, err)
	require.NotEqual(t, BoardClassFree, before.Class, "the matrix carries no free text into a sealed compartment")

	c := bcOpen(t, db, bcRequest(t, db, req, ffSafe), safe, false, bcLimits, time.Hour)
	at := ffNow.Add(time.Minute)
	leg := func(from, to string) BoardLeg { return BoardLeg{Conversation: c.ID, From: from, To: to, At: at} }

	for _, tc := range []struct {
		name     string
		from, to string
		leg      BoardLeg
		want     BoardClass
	}{
		{"requester to counterpart", ffCoA, ffSafe, leg(req.ID, safe.ID), BoardClassFree},
		{"counterpart to requester", ffSafe, ffCoA, leg(safe.ID, req.ID), BoardClassFree},
		{"a third session", ffCoA, ffSafe, leg(req.ID, third.ID), BoardClassNone},
		{"a third session sending", ffSafe, ffCoA, leg(third.ID, req.ID), BoardClassNone},
		{"another home", ffCoB, ffSafe, leg(req.ID, safe.ID), BoardClassNone},
	} {
		e, err := BoardEdge(ctx, db, tc.from, tc.to, tc.leg)
		require.NoError(t, err)
		require.Equal(t, tc.want, e.Class, tc.name)
		if tc.want == BoardClassNone {
			require.Equal(t, BoardWhyConversationEnded, e.Why, tc.name)
		}
	}
	after, err := BoardEdge(ctx, db, ffCoA, ffSafe, BoardLeg{})
	require.NoError(t, err)
	require.Equal(t, before, after, "every other edge is unchanged while it is open")
	backAfter, err := BoardEdge(ctx, db, ffSafe, ffCoA, BoardLeg{})
	require.NoError(t, err)
	require.Equal(t, backBefore, backAfter)

	late := leg(req.ID, safe.ID)
	late.At = ffNow.Add(time.Hour)
	e, err := BoardEdge(ctx, db, ffCoA, ffSafe, late)
	require.NoError(t, err)
	require.Equal(t, BoardWhyConversationEnded, e.Why, "at its end it carries nothing")

	_, err = CloseBoardConversation(ctx, db, c.ID, BoardConversationEndClosed, safe.ID, at)
	require.NoError(t, err)
	e, err = BoardEdge(ctx, db, ffCoA, ffSafe, leg(req.ID, safe.ID))
	require.NoError(t, err)
	require.Equal(t, BoardWhyConversationEnded, e.Why, "closed carries nothing")
}

// Every end is recorded once: an expiry, a session's end (which also lapses
// its waiting requests), a request past its wait; the second settle takes
// nothing, and the events name the end and carry no text.
func TestBoardConversation_SettleRecordsEachEndOnce(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	a := bcSession(t, db, "cc/hub-a", ffCoA)
	b := bcSession(t, db, "cc/hub-b", ffCoB)
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	vault := bcSession(t, db, "cc/vault-a", ffVault)

	expiring := bcOpen(t, db, bcRequest(t, db, a, ffSafe), safe, false, bcLimits, time.Hour)
	ending := bcOpen(t, db, bcRequest(t, db, b, ffVault), vault, false, bcLimits, 4*time.Hour)
	waiting := bcRequest(t, db, a, ffVault)
	lapsing := bcRequest(t, db, b, ffSafe)

	_, _, err := EndBoardSession(ctx, db, b.ID, ffNow.Add(time.Minute))
	require.NoError(t, err)
	got, err := BoardConversationByID(ctx, db, ending.ID)
	require.NoError(t, err)
	require.Equal(t, BoardConversationEnded, got.State)
	require.Equal(t, BoardConversationEndSessionEnded, got.EndReason)
	got, err = BoardConversationByID(ctx, db, lapsing.ID)
	require.NoError(t, err)
	require.Equal(t, BoardConversationLapsed, got.State, "its requester's end lapses what it asked for")

	ended, err := SettleBoardConversations(ctx, db, ffNow.Add(2*time.Hour))
	require.NoError(t, err)
	reasons := map[string]string{}
	for _, c := range ended {
		reasons[c.ID] = c.EndReason
		require.True(t, c.EndRecorded)
	}
	require.Equal(t, map[string]string{expiring.ID: BoardConversationEndExpired, ending.ID: BoardConversationEndSessionEnded,
		waiting.ID: BoardConversationEndLapsed, lapsing.ID: BoardConversationEndLapsed}, reasons)
	again, err := SettleBoardConversations(ctx, db, ffNow.Add(3*time.Hour))
	require.NoError(t, err)
	require.Empty(t, again, "each end is taken once")

	for _, c := range ended {
		e := BoardConversationEndEvent(c)
		want := core.EventBoardConversationClosed
		if c.ID == expiring.ID {
			want = core.EventBoardConversationExpired
		}
		require.Equal(t, want, e.Kind)
		require.Equal(t, c.ID, e.Payload["conversation"])
		raw, err := json.Marshal(e.Payload)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "release notes", "never the requester's words")
		require.NotContains(t, e.Payload, "reason")
	}
}

// A conversation's limits are judged in the post's own transaction, each a
// conversation_limit refusal that writes nothing; a post into one that does
// not carry it -- closed, or to a third session -- is ErrBoardConversationEnded.
func TestBoardConversation_LimitsCountInThePostsTransaction(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcSession(t, db, "cc/hub-a", ffCoA)
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	third := bcSession(t, db, "cc/safe-b", ffSafe)
	c := bcOpen(t, db, bcRequest(t, db, req, ffSafe), safe, false,
		BoardConversationLimits{MaxMessages: 3, MaxBytes: 14, MaxTextBytes: 8}, time.Hour)
	at := ffNow.Add(time.Minute)
	limit := func(err error) string {
		t.Helper()
		var le *BoardLimitError
		require.True(t, errors.As(err, &le), "%v", err)
		require.Equal(t, BoardLimitConversation, le.Reason)
		return le.Scope
	}

	require.NoError(t, bcPost(ctx, db, c, req.ID, safe.ID, "hello", at))
	require.Equal(t, "text", limit(bcPost(ctx, db, c, safe.ID, req.ID, "123456789", at)), "per message")
	require.NoError(t, bcPost(ctx, db, c, safe.ID, req.ID, "abcdefgh", at))
	require.Equal(t, "bytes", limit(bcPost(ctx, db, c, req.ID, safe.ID, "xy", at)), "13 + 2 > 14")
	require.NoError(t, bcPost(ctx, db, c, req.ID, safe.ID, "x", at))
	require.Equal(t, "messages", limit(bcPost(ctx, db, c, req.ID, safe.ID, "z", at)), "a fourth message")
	got, err := BoardConversationByID(ctx, db, c.ID)
	require.NoError(t, err)
	require.Equal(t, 3, got.Messages)
	require.Equal(t, 14, got.Bytes)

	open := bcOpen(t, db, bcRequest(t, db, req, ffVault), bcSession(t, db, "cc/vault-a", ffVault), false, bcLimits,
		time.Hour)
	require.ErrorIs(t, bcPost(ctx, db, open, req.ID, third.ID, "hi", at), ErrBoardConversationEnded, "not its pair")
	_, err = CloseBoardConversation(ctx, db, open.ID, BoardConversationEndClosed, req.ID, at)
	require.NoError(t, err)
	require.ErrorIs(t, bcPost(ctx, db, open, req.ID, open.Counterpart.Session, "hi", at), ErrBoardConversationEnded)
}

// What a delivery adds is the recipient's: the entries the sender's label
// held (fenced ones; an open project clears everything and adds nothing),
// read by its clearance, so its writes then go only where that content may;
// with the release, a flow from each entry into each project of the
// requester's home's unit clears them there, stamped with the conversation.
// The sender's label never grows by posting.
func TestHeldDelivery_GrowsTheRecipientsLabelAndReleaseFlows(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcSession(t, db, "cc/hub-a", ffCoA)
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	c := bcOpen(t, db, bcRequest(t, db, req, ffSafe), safe, false, bcLimits, time.Hour)
	at := ffNow.Add(time.Minute)

	judged := func(id string) context.Context {
		g, err := SessionClearance(ctx, db, id, at)
		require.NoError(t, err)
		return access.WithGrants(ctx, g)
	}
	sender, err := SessionClearance(ctx, db, safe.ID, at)
	require.NoError(t, err)
	require.True(t, crCanWrite(t, judged(req.ID), db, ffCoA, ffCoA), "before it hears anything")
	require.True(t, crCanWrite(t, judged(req.ID), db, ffCoA, ffCoB))

	h, err := HolderOfSession(req.ID)
	require.NoError(t, err)
	d := HeldDelivery{Holders: []Holder{h}, Entries: []string{ffSafe, ffOpen}, Via: HeldViaConversation, Ref: c.ID,
		SessionID: req.ID}
	require.NoError(t, RecordHeldDelivery(ctx, db, d, at))
	require.NoError(t, RecordHeldDelivery(ctx, db, d, at), "hearing it again is the same row")

	g, err := SessionClearance(ctx, db, req.ID, at)
	require.NoError(t, err)
	require.Contains(t, g.Label(), ffSafe)
	require.NotContains(t, g.Label(), ffOpen, "an open project's content goes anywhere")
	for _, dest := range []string{ffCoA, ffCoB, ffOpen} {
		require.False(t, crCanWrite(t, judged(req.ID), db, ffCoA, dest), "after hearing %s: not into %s", ffSafe, dest)
	}
	after, err := SessionClearance(ctx, db, safe.ID, at)
	require.NoError(t, err)
	require.Equal(t, sender.Label(), after.Label(), "the sender's label is unchanged")

	// With the release: from the conversation's project alone -- another
	// fenced entry its counterpart held still confines -- into the
	// requester's home's unit, and nowhere else.
	unit, err := FenceUnitProjects(ctx, db, ffCoA)
	require.NoError(t, err)
	require.Equal(t, []string{ffCoA, ffCoB}, unit)
	released := c
	released.Release = true
	from, to, err := BoardConversationRelease(ctx, db, released)
	require.NoError(t, err)
	require.Equal(t, unit, to)
	require.Equal(t, []string{ffSafe, access.FamilyLabel(ffCo)}, from, "a compartment's own label entries")
	none, noneTo, err := BoardConversationRelease(ctx, db, c)
	require.NoError(t, err)
	require.Empty(t, none, "no release, nothing cleared")
	require.Empty(t, noneTo)
	d.ReleaseFrom, d.ReleaseTo = from, to
	widened := d
	widened.Entries = append(slices.Clone(d.Entries), ffSeal)
	require.NoError(t, RecordHeldDelivery(ctx, db, widened, at))
	for _, dest := range []string{ffCoA, ffCoB} {
		require.False(t, crCanWrite(t, judged(req.ID), db, ffCoA, dest),
			"the release never clears %s, which the counterpart held besides %s: not into %s", ffSeal, ffSafe, dest)
	}
	// The same release to a requester whose counterpart held nothing else.
	req = bcSession(t, db, "cc/hub-b", ffCoA)
	h, err = HolderOfSession(req.ID)
	require.NoError(t, err)
	d.Holders, d.SessionID = []Holder{h}, req.ID
	require.NoError(t, RecordHeldDelivery(ctx, db, d, at))
	for dest, want := range map[string]bool{ffCoA: true, ffCoB: true, ffOpen: false, ffVault: false} {
		require.Equal(t, want, crCanWrite(t, judged(req.ID), db, ffCoA, dest), dest)
	}
	g, err = SessionClearance(ctx, db, req.ID, at)
	require.NoError(t, err)
	stamps := g.Stamps(ffCoA)
	require.Equal(t, []access.Stamp{{Project: ffSafe, Via: core.StampViaConversation, Ref: c.ID}}, stamps)
	require.Equal(t, ffSafe+" (conversation "+c.Short()+")",
		core.Stamp{Project: stamps[0].Project, Via: stamps[0].Via, Ref: stamps[0].Ref}.Label())

	unitOfSafe, err := FenceUnitProjects(ctx, db, ffSafe)
	require.NoError(t, err)
	require.Equal(t, []string{ffSafe}, unitOfSafe, "a compartment is a unit of its own")
}

// A taker that may not take a conversation's messages (DA-T7b C2: another
// process acting as its party) leaves them waiting, and every later message
// of the inbox with them, while it still takes the inbox before them and its
// channels' posts; the party's take, or an unjudged one, takes them all, in
// order.
func TestTakeBoardMessagesAs_HoldsAConversationForItsParty(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcSession(t, db, "cc/hub-a", ffCoA)
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	web := bcSession(t, db, "cc/web-a", ffCoA)
	c := bcOpen(t, db, bcRequest(t, db, req, ffSafe), safe, false, bcLimits, time.Hour)
	at := ffNow.Add(time.Minute)
	post := func(from string, body string) {
		t.Helper()
		_, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: at, Sender: BoardSender{Session: from},
			ToKind: BoardToSession, ToSession: req.ID, Type: BoardText, Body: body})
		require.NoError(t, err)
	}
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "notes", HomeProject: ffCoA, CreatedSession: web.ID,
		CreatedAt: at})
	require.NoError(t, err)
	_, err = JoinBoardChannel(ctx, db, ch.ID, req.ID, BoardAddedSelf, at)
	require.NoError(t, err)
	channelPost := func(body string) {
		t.Helper()
		_, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: at, Sender: BoardSender{Session: web.ID},
			ToKind: BoardToChannel, ToChannel: ch.ID, Type: BoardText, Body: body})
		require.NoError(t, err)
	}
	post(web.ID, "before")
	require.NoError(t, bcPost(ctx, db, c, safe.ID, req.ID, "the reply", at))
	post(web.ID, "after")
	channelPost("in the channel")

	other := BoardTaker{Judged: true}
	got, left, err := TakeBoardMessagesAs(ctx, db, req.ID, 10, other, at)
	require.NoError(t, err)
	require.Equal(t, []string{"before", "in the channel"}, bodies(got))
	require.Equal(t, 2, left, "the reply and what came after it in the inbox wait")
	got, left, err = TakeBoardMessagesAs(ctx, db, req.ID, 10, other, at)
	require.NoError(t, err)
	require.Empty(t, got)
	require.Equal(t, 2, left)

	party := BoardTaker{Judged: true, Conversations: []string{c.ID}}
	got, left, err = TakeBoardMessagesAs(ctx, db, req.ID, 1, party, at)
	require.NoError(t, err)
	require.Equal(t, []string{"the reply"}, bodies(got), "the party takes it, the limit counting what it took")
	require.Equal(t, 1, left)
	got, _, err = TakeBoardMessages(ctx, db, req.ID, 10, at)
	require.NoError(t, err)
	require.Equal(t, []string{"after"}, bodies(got))
}

func bodies(msgs []BoardMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Body)
	}
	return out
}

// A release's flows are read only while its conversation is live (DA-T7b
// C5): its end -- a close, its time, a session's end -- leaves the label it
// delivered and clears nothing more.
func TestHolderHeldFlows_EndWithTheConversation(t *testing.T) {
	ctx := context.Background()
	for _, end := range []string{"closed", "expired", "session_ended"} {
		t.Run(end, func(t *testing.T) {
			db := ffDB(t)
			req := bcSession(t, db, "cc/hub-a", ffCoA)
			safe := bcSession(t, db, "cc/safe-a", ffSafe)
			c := bcOpen(t, db, bcRequest(t, db, req, ffSafe), safe, true, bcLimits, time.Hour)
			at := ffNow.Add(time.Minute)
			h, err := HolderOfSession(req.ID)
			require.NoError(t, err)
			from, to, err := BoardConversationRelease(ctx, db, c)
			require.NoError(t, err)
			require.NoError(t, RecordHeldDelivery(ctx, db, HeldDelivery{Holders: []Holder{h}, Entries: []string{ffSafe},
				ReleaseFrom: from, ReleaseTo: to, Via: HeldViaConversation, Ref: c.ID, SessionID: req.ID}, at))
			flows, err := HolderHeldFlows(ctx, db, []Holder{h}, at)
			require.NoError(t, err)
			require.NotEmpty(t, flows)
			judged := func(now time.Time) context.Context {
				g, err := SessionClearance(ctx, db, req.ID, now)
				require.NoError(t, err)
				return access.WithGrants(ctx, g)
			}
			require.True(t, crCanWrite(t, judged(at), db, ffCoA, ffCoA))

			later := at
			switch end {
			case "closed":
				_, err = CloseBoardConversation(ctx, db, c.ID, BoardConversationEndClosed, req.ID, at)
				require.NoError(t, err)
			case "expired":
				later = c.ExpiresAt // not yet settled: the row still reads open
			case "session_ended":
				_, _, err = EndBoardSession(ctx, db, safe.ID, at)
				require.NoError(t, err)
			}
			flows, err = HolderHeldFlows(ctx, db, []Holder{h}, later)
			require.NoError(t, err)
			require.Empty(t, flows, "the release ended with its conversation")
			labels, err := HolderHeldLabels(ctx, db, []Holder{h})
			require.NoError(t, err)
			require.Len(t, labels, 1, "what it heard stays")
			require.False(t, crCanWrite(t, judged(later), db, ffCoA, ffCoA))
		})
	}
}

// A conversation's end is recorded exactly once (DA-T7b C7): a record that
// fails gives the end back, and the next settle takes it again -- whichever
// path took it first, a settle, a close or a denial -- while one that
// succeeds is never taken again.
func TestRecordBoardConversationEnd_GivesAFailedRecordBack(t *testing.T) {
	ctx := context.Background()
	db := ffDB(t)
	req := bcSession(t, db, "cc/hub-a", ffCoA)
	safe := bcSession(t, db, "cc/safe-a", ffSafe)
	at := ffNow.Add(time.Minute)
	failing := errors.New("the event log is unavailable")
	var recorded []core.Event
	fail := func(core.Event) error { return failing }
	keep := func(e core.Event) error { recorded = append(recorded, e); return nil }

	expired := bcOpen(t, db, bcRequest(t, db, req, ffSafe), safe, false, bcLimits, time.Minute)
	closed := bcOpen(t, db, bcRequest(t, db, bcSession(t, db, "cc/hub-b", ffCoA), ffSafe), safe, false, bcLimits,
		time.Hour)
	denied := bcRequest(t, db, bcSession(t, db, "cc/hub-c", ffCoA), ffSafe)

	later := ffNow.Add(2 * time.Minute)
	ended, err := SettleBoardConversations(ctx, db, later)
	require.NoError(t, err)
	require.Len(t, ended, 1)
	require.Equal(t, expired.ID, ended[0].ID)
	err = RecordBoardConversationEnd(ctx, db, ended[0], fail)
	require.ErrorIs(t, err, failing)

	c, err := CloseBoardConversation(ctx, db, closed.ID, BoardConversationEndClosed, req.ID, at)
	require.NoError(t, err)
	require.ErrorIs(t, RecordBoardConversationEnd(ctx, db, c, fail), failing)
	c, err = DenyBoardConversation(ctx, db, denied.ID, "owner", at)
	require.NoError(t, err)
	require.ErrorIs(t, RecordBoardConversationEnd(ctx, db, c, fail), failing)

	again, err := SettleBoardConversations(ctx, db, later)
	require.NoError(t, err)
	var ids []string
	for _, c := range again {
		ids = append(ids, c.ID)
		require.NoError(t, RecordBoardConversationEnd(ctx, db, c, keep))
	}
	require.ElementsMatch(t, []string{expired.ID, closed.ID, denied.ID}, ids, "each failed record is taken again")
	require.Len(t, recorded, 3)
	for _, e := range recorded {
		require.Equal(t, core.EventBoardConversationExpired == e.Kind, e.ItemID == expired.ID, e.ItemID)
	}

	never, err := SettleBoardConversations(ctx, db, later.Add(time.Hour))
	require.NoError(t, err)
	require.Empty(t, never, "a recorded end is never taken again")
}
