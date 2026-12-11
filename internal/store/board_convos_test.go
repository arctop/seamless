package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The board reads as conversations: a channel is one, and so are the direct
// messages between two sessions, whichever way each went. Each lists its
// senders in the order they first spoke (the order the console colors them
// in), one session under two accounts being one sender, and the newest
// conversation comes first.
func TestBoardConversations_GroupsChannelsAndPairs(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	ch, err := OpenBoardChannel(ctx, db, BoardChannel{Name: "mission-42", HomeProject: "example-ops",
		CreatedSession: "s-c", CreatedAt: bdClock})
	require.NoError(t, err)
	_, err = JoinBoardChannel(ctx, db, ch.ID, "s-a", BoardAddedSelf, bdClock)
	require.NoError(t, err)

	at := func(m int) time.Time { return bdClock.Add(time.Duration(m) * time.Minute) }
	bdText(t, db, "s-b", BoardToSession, "s-a", "b to a", at(1))
	bdText(t, db, "s-c", BoardToChannel, ch.ID, "c in the channel", at(2))
	bdText(t, db, "s-a", BoardToSession, "s-b", "a to b", at(3))
	bdText(t, db, "s-a", BoardToChannel, ch.ID, "a in the channel", at(4))
	_, err = PostBoardMessage(ctx, db, BoardMessage{CreatedAt: at(5), Sender: BoardSender{Session: "s-c", Account: "_example_agent"},
		ToKind: BoardToChannel, ToChannel: ch.ID, Type: BoardText, Body: "c again, under an account"})
	require.NoError(t, err)
	last := bdText(t, db, "s-b", BoardToSession, "s-a", "b to a again", at(6))

	convos, err := BoardConversations(ctx, db)
	require.NoError(t, err)
	require.Len(t, convos, 2)

	pair := convos[0]
	require.Equal(t, "d:s-a.s-b", pair.Key(), "the lesser id first, whoever wrote")
	require.Equal(t, 3, pair.Messages)
	require.Equal(t, last.Seq, pair.LastSeq)
	require.True(t, pair.LastAt.Equal(at(6)))
	require.Equal(t, []string{"s-b", "s-a"}, convoSenders(pair), "in the order they first spoke")
	require.Equal(t, 2, pair.Senders[0].Posts)

	channel := convos[1]
	require.Equal(t, "c:"+ch.ID, channel.Key())
	require.Equal(t, 3, channel.Messages)
	require.Equal(t, []string{"s-c", "s-a"}, convoSenders(channel), "one session under two accounts is one sender")
	require.Equal(t, 2, channel.Senders[0].Posts)

	a, b := BoardDirectPair("s-b", "s-a")
	require.Equal(t, [2]string{"s-a", "s-b"}, [2]string{a, b})
	pairMsgs, more, err := ListBoardMessages(ctx, db, BoardListQuery{Pair: [2]string{"s-b", "s-a"}})
	require.NoError(t, err)
	require.False(t, more)
	require.Equal(t, []string{"b to a again", "a to b", "b to a"}, bdBodies(pairMsgs), "both ways, either order asked")
	one, _, err := ListBoardMessages(ctx, db, BoardListQuery{Pair: [2]string{"s-a", "s-b"}, Sender: "s-a"})
	require.NoError(t, err)
	require.Equal(t, []string{"a to b"}, bdBodies(one), "the pair narrows with the other filters")
}

// The glance's reads: each sender's newest status, the messages since a time,
// and messages by seq and by id.
func TestBoardGlanceReads(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	at := func(m int) time.Time { return bdClock.Add(time.Duration(m) * time.Minute) }
	status := func(sender, state string, m int) BoardMessage {
		got, err := PostBoardMessage(ctx, db, BoardMessage{CreatedAt: at(m), Sender: BoardSender{Session: sender},
			ToKind: BoardToSession, ToSession: "s-r", Type: BoardStatus, Schema: "status/1",
			Body: `{"reason":"none","schema":"status/1","state":"` + state + `"}`})
		require.NoError(t, err)
		return got
	}
	status("s-a", "started", 1)
	bWorking := status("s-b", "working", 2)
	text := bdText(t, db, "s-a", BoardToSession, "s-r", "words are no status", at(3))
	aDone := status("s-a", "done", 4)
	bdText(t, db, "s-a", BoardToSession, "s-r", "after the status", at(5))

	latest, err := BoardLatestStatuses(ctx, db, 10)
	require.NoError(t, err)
	require.Equal(t, []string{aDone.ID, bWorking.ID}, boardIDs(latest), "each sender's newest status, newest first")
	capped, err := BoardLatestStatuses(ctx, db, 1)
	require.NoError(t, err)
	require.Equal(t, []string{aDone.ID}, boardIDs(capped))

	since, more, err := BoardSince(ctx, db, at(3), 10)
	require.NoError(t, err)
	require.False(t, more)
	require.Len(t, since, 3, "from the time on")
	since, more, err = BoardSince(ctx, db, at(3), 2)
	require.NoError(t, err)
	require.True(t, more)
	require.Len(t, since, 2)

	bySeq, err := BoardMessagesBySeq(ctx, db, []int64{text.Seq, aDone.Seq, 999})
	require.NoError(t, err)
	require.Len(t, bySeq, 2)
	require.Equal(t, "words are no status", bySeq[text.Seq].Body)
	byID, err := BoardMessagesByID(ctx, db, []string{bWorking.ID, "01NOSUCHMESSAGE0000000000"})
	require.NoError(t, err)
	require.Len(t, byID, 1)
	require.Equal(t, bWorking.Seq, byID[bWorking.ID].Seq)
}

func convoSenders(c BoardConvo) []string {
	out := make([]string, 0, len(c.Senders))
	for _, s := range c.Senders {
		out = append(out, s.Session)
	}
	return out
}

func boardIDs(msgs []BoardMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.ID)
	}
	return out
}
