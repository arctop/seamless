package console

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The rail lists every conversation, newest first: the channel, and each
// pair of sessions that wrote to each other, whichever way. A direct
// conversation's link names the pair with the lesser id first, and a
// conversation counts its statuses that ask for the owner.
func TestBoardConversations_TheRail(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	f := bdSeed(t, db)
	var d bdPageData
	getJSON(t, mux, "/console/board", &d)
	require.Len(t, d.Conversations, 3)

	channel, asks, direct := d.Conversations[0], d.Conversations[1], d.Conversations[2]
	require.Equal(t, "channel", channel.Kind)
	require.Equal(t, "mission-42", channel.Title)
	require.Equal(t, "/console/board?channel="+f.channel.ID, channel.Href)
	require.Equal(t, 1, channel.Messages)
	require.Equal(t, "standup in five", channel.Last)

	a, b := store.BoardDirectPair(f.agent, f.reader)
	require.Equal(t, "direct", asks.Kind)
	require.Equal(t, "/console/board?dm="+a+"."+b, asks.Href)
	require.Equal(t, 2, asks.Messages)
	require.Equal(t, 1, asks.Asks, "its status that asks for the owner, unread")
	require.Equal(t, []string{"cc/bd-agent"}, bdHandles(asks.People), "the account prefix is shown on its own")
	require.Equal(t, "_example_agent", asks.People[0].Account)
	require.Len(t, asks.Pair, 2)

	require.Equal(t, "direct", direct.Kind)
	require.Equal(t, "the build is green", direct.Last)
	require.Equal(t, "cc/bd-app and cc/bd-reader", direct.Title)

	html := lkGet(t, mux, "/console/board")
	require.Contains(t, html, `href="/console/board" data-seam-query aria-current="page">`, "every conversation is the default")
	require.Contains(t, html, `href="/console/board?dm=`+a+`.`+b+`" data-seam-query data-bd-convo="d:`+a+`.`+b+`">`)
	require.Contains(t, html, `<span class="badge warn compact">1 for you</span>`)
}

// dm picks one direct conversation, both ways round, and the page draws it
// as that conversation; a malformed pair, or one beside a channel, is
// refused in words.
func TestBoardDM_PicksAConversation(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	f := bdSeed(t, db)
	back := bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: f.reader, Project: "example-app"},
		ToSession: f.app, Body: "thanks, merging"}, 5)
	a, b := store.BoardDirectPair(f.app, f.reader)

	var d bdPageData
	getJSON(t, mux, "/console/board?dm="+b+"."+a, &d)
	require.Equal(t, a+"."+b, d.Filter.DM, "the pair in either order is the same conversation")
	require.True(t, d.Filtered)
	require.Equal(t, []string{back.ID, f.direct.ID}, bdIDs(d.Messages))

	html := lkGet(t, mux, "/console/board?dm="+a+"."+b)
	require.Contains(t, html, `data-bd-chat="direct"`)
	require.Contains(t, html, `<input type="hidden" name="dm" value="`+a+`.`+b+`">`, "the filters keep the conversation")
	require.Contains(t, html, `data-bd-convo="d:`+a+`.`+b+`" aria-current="page">`)
	require.NotContains(t, html, `id="board-`+f.control.ID+`"`, "another pair's message is not in it")

	for q, want := range map[string]string{
		"dm=" + a:           "dm must be two sessions' ids joined by a dot",
		"dm=" + a + "." + a: "dm must be two sessions' ids joined by a dot",
		"dm=" + a + "." + b + "&channel=" + f.channel.ID: "dm and channel pick a conversation each",
	} {
		req := authedReq(httptest.NewRequest(http.MethodGet, "/console/board?"+q, nil))
		req.Header.Set("Accept", "application/json")
		rr := do(mux, req)
		require.Equal(t, http.StatusBadRequest, rr.Code, q)
		require.Contains(t, rr.Body.String(), want, q)
	}
}

// The chat reads oldest at the top. Each sender of a conversation keeps the
// color it first spoke in, the first five each their own, everyone after the
// neutral; a run of one sender's messages carries the avatar and the name
// once.
func TestBoardChat_OrderColorsAndRuns(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	ctx := context.Background()
	opener := lkSeedSession(t, db, "cc/bd-open", "example-app")
	ch, err := store.OpenBoardChannel(ctx, db, store.BoardChannel{Name: "crowd", HomeProject: "example-app",
		CreatedSession: opener, CreatedAt: time.Now().UTC().Add(-time.Hour)})
	require.NoError(t, err)
	senders := []string{opener}
	for i := range 5 {
		id := lkSeedSession(t, db, fmt.Sprintf("cc/bd-crowd-%d", i), "example-app")
		_, err := store.JoinBoardChannel(ctx, db, ch.ID, id, store.BoardAddedSelf, time.Now().UTC().Add(-time.Hour))
		require.NoError(t, err)
		senders = append(senders, id)
	}
	var posted []store.BoardMessage
	for i, s := range senders {
		posted = append(posted, bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: s, Project: "example-app"},
			ToKind: store.BoardToChannel, ToChannel: ch.ID, Body: fmt.Sprintf("hello from %d", i)}, 30-i))
	}
	again := bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: senders[5], Project: "example-app"},
		ToKind: store.BoardToChannel, ToChannel: ch.ID, Body: "and once more", ReplyTo: posted[0].ID}, 20)

	html := lkGet(t, mux, "/console/board?channel="+ch.ID)
	at := -1
	for i, m := range append(posted, again) {
		next := strings.Index(html, `id="board-`+m.ID+`"`)
		require.Greater(t, next, at, "message %d comes after the one before it", i)
		at = next
	}
	for i, m := range posted {
		tone := "bd-px"
		if i < bdTones {
			tone = fmt.Sprintf("bd-p%d", i+1)
		}
		require.Contains(t, html, `<li class="bd-msg `+tone+` is-lead" id="board-`+m.ID+`"`, "sender %d", i)
	}
	require.Contains(t, html, `<li class="bd-msg bd-px" id="board-`+again.ID+`"`, "the run's second message has no name")
	require.Contains(t, html, `<a class="bd-quote" href="#board-`+posted[0].ID+`">`, "a reply quotes what it answers")
	require.Contains(t, html, `<li class="bd-day"><span>Today</span></li>`)
	require.Equal(t, 1, strings.Count(html, `class="bd-day"`), "one day, one divider")
	require.Contains(t, html, `<h2 id="bd-chat-title"><span class="bd-hash">#</span>crowd</h2>`)
}

// A control or status message is an action in words: who did what to whom,
// about which task (linked), and why; the fields stay one click away.
func TestBoardChat_ActionsInWords(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	ctx := context.Background()
	f := bdSeed(t, db)
	task := core.Task{ID: "01M9AAAAAAAAAAAAAAAAAAAAAA", ProjectSlug: "example-ops", Title: "Rotate the backup key",
		Status: core.TaskInProgress, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	require.NoError(t, store.CreateTask(ctx, db, task))
	agent := store.BoardSender{Session: f.agent, Account: "_example_agent", Project: "example-ops"}
	pause := bdPost(t, db, store.BoardMessage{Sender: agent, ToSession: f.reader, Type: store.BoardControl, Schema: "control/1",
		Body: `{"reason":"maintenance","schema":"control/1","task":"` + task.ID + `","verb":"pause"}`}, 4)
	working := bdPost(t, db, store.BoardMessage{Sender: agent, ToSession: f.reader, Type: store.BoardStatus, Schema: "status/1",
		Body: `{"reason":"none","schema":"status/1","state":"working","task":"` + task.ID + `"}`}, 3)

	html := lkGet(t, mux, "/console/board")
	item := bdItemHTML(t, html, pause.ID)
	require.Contains(t, item, `<li class="bd-act tone-warn `)
	require.Contains(t, item, `asked <strong class="bd-to">cc/bd-reader</strong> to pause`)
	require.Contains(t, item, `<a class="bd-target" href="/console/tasks/`+task.ID+`">Rotate the backup key</a>`)
	require.Contains(t, item, `<span class="bd-reason">maintenance</span>`)
	require.Contains(t, item, `control/1 fields">fields</summary>`)

	item = bdItemHTML(t, html, working.ID)
	require.Contains(t, item, `<li class="bd-act tone-flow `)
	require.Contains(t, item, `is working on</span> <a class="bd-target" href="/console/tasks/`+task.ID+`">`)

	item = bdItemHTML(t, html, f.ask.ID)
	require.Contains(t, item, ` is-asks"`)
	require.Contains(t, item, `is blocked</span> <span class="bd-reason">needs a decision</span> <span class="badge warn compact">asks for you</span>`)
	inbox := regexp.MustCompile(`(?s)<li class="bd-ask[^"]*" id="board-inbox-` + f.ask.ID + `".*?</li>`).FindString(html)
	require.Contains(t, inbox, `is blocked</span> <span class="bd-reason">needs a decision</span></p>`, "the inbox needs no badge to say it asks")
}

// Picking a conversation is no filter to clear: Clear drops the type, sender
// and account and keeps the conversation; and the rail names the task of a
// conversation's last message even when that message is off the page.
func TestBoardChat_ClearKeepsTheConversation(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	ctx := context.Background()
	f := bdSeed(t, db)
	task := core.Task{ID: "01M9BBBBBBBBBBBBBBBBBBBBBB", ProjectSlug: "example-ops", Title: "Prune the old snapshots",
		Status: core.TaskOpen, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	require.NoError(t, store.CreateTask(ctx, db, task))
	bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: f.agent, Account: "_example_agent", Project: "example-ops"},
		ToSession: f.reader, Type: store.BoardControl, Schema: "control/1",
		Body: `{"schema":"control/1","task":"` + task.ID + `","verb":"resume"}`}, 1)

	html := lkGet(t, mux, "/console/board?channel="+f.channel.ID)
	require.NotContains(t, html, `board-clear`, "a conversation alone has nothing to clear")
	require.Contains(t, html, "asked cc/bd-reader to resume Prune the old snapshots", "the rail's snippet names the task")
	html = lkGet(t, mux, "/console/board?channel="+f.channel.ID+"&type=status")
	require.Contains(t, html, `<a class="btn small board-clear" href="/console/board?channel=`+f.channel.ID+`" data-seam-query>`)
	require.Contains(t, html, `<a href="/console/board?channel=`+f.channel.ID+`" data-seam-query>Clear the filters</a>`)
}

// The glance says what is going on in words and figures: how busy the board
// is, what the agents last said, and what asks for the owner; the roster
// shows each agent's newest status.
func TestBoardGlance_SaysWhatIsGoingOn(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	bdSeed(t, db)
	var d bdPageData
	getJSON(t, mux, "/console/board", &d)
	g := d.Glance
	require.Equal(t, 4, g.LastHour)
	require.Equal(t, 3, g.LiveConvos)
	require.Equal(t, 1, g.Asks)
	require.Equal(t, 1, g.Blocked, "the agent's newest status says it is blocked")
	require.Zero(t, g.Working)
	require.Len(t, g.Agents, 1)
	require.Equal(t, "blocked", g.Agents[0].State)
	require.Equal(t, d.Messages[0].Seq, g.Newest)

	html := lkGet(t, mux, "/console/board")
	require.Contains(t, html, `<p class="bd-story"><strong>4 messages</strong> in the last hour, across 3 conversations`+
		`. <strong>1</strong> blocked or failed, by their last statuses. <strong>1 status asks</strong> for you.</p>`)
	require.Contains(t, html, `data-board-newest="`+fmt.Sprint(g.Newest)+`"`, "the page names its newest message for board.js")
	require.Contains(t, html, `<li class="bd-agent tone-danger" data-state="blocked">`)

	// Read, the inbox asks nothing; a quiet board says when it last spoke.
	rr := ndPost(mux, "/console/board/inbox/read", map[string][]string{"through": {fmt.Sprint(d.InboxThrough)}}, true)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	require.Contains(t, lkGet(t, mux, "/console/board"), "Nothing asks for you.")
	now := time.Now()
	require.Equal(t, []bdBit{{Text: "Quiet: the last message was " + agoAt(now.Add(-3*time.Hour), now) + ". "},
		{Text: "No agent has said it is working in the last day. "}, {Text: "Nothing asks for you."}},
		bdStory(bdGlance{LastAt: now.Add(-3 * time.Hour)}, now))
}

// board.js keeps no state the morph would strip, writes nothing to the
// server, and redraws its marks after every live refresh.
func TestBoardScript_LocalAndRedrawnOnRefresh(t *testing.T) {
	js := string(boardJS)
	require.Contains(t, js, "addEventListener('seam:content-updated'")
	require.Contains(t, js, "localStorage")
	for _, write := range []string{"fetch(", "XMLHttpRequest", "method: 'POST'", "sendBeacon"} {
		require.NotContains(t, js, write, "the Board's script never writes to the server")
	}
	html := lkGet(t, newBoardMux(t), "/console/board")
	require.Contains(t, html, `<script src="`+staticLink(t, "board.js")+`"></script>`)
}

func newBoardMux(t *testing.T) *http.ServeMux {
	t.Helper()
	db, mux := newConsoleFeatures(t, bdOn)
	bdSeed(t, db)
	return mux
}

// bdItemHTML is one chat item's markup, by message id.
func bdItemHTML(t *testing.T, html, id string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<li class="bd-(?:msg|act)[^"]*" id="board-` + id + `".*?</li>`).FindString(html)
	require.NotEmpty(t, m, "message %s in the chat", id)
	return m
}

func bdHandles(faces []bdFace) []string {
	out := make([]string, 0, len(faces))
	for _, f := range faces {
		out = append(out, f.Handle)
	}
	return out
}
