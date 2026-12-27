package console

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// The rail lists every conversation, newest first: the channel, and each
// pair of sessions that wrote to each other, whichever way. A direct
// conversation's link names the pair with the lesser id first. A status
// that asked for the owner marks nothing in the rail: the board asks nothing
// of the owner.
func TestBoardConversations_TheRail(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	f := bdSeed(t, db)
	var d bdPageData
	getJSON(t, mux, "/console/board", &d)
	require.Len(t, d.Conversations, 3)

	channel, pair, direct := d.Conversations[0], d.Conversations[1], d.Conversations[2]
	require.Equal(t, "channel", channel.Kind)
	require.Equal(t, "mission-42", channel.Title)
	require.Equal(t, "/console/board?channel="+f.channel.ID, channel.Href)
	require.Equal(t, 1, channel.Messages)
	require.Equal(t, "standup in five", channel.Last)

	a, b := store.BoardDirectPair(f.agent, f.reader)
	require.Equal(t, "direct", pair.Kind)
	require.Equal(t, "/console/board?dm="+a+"."+b, pair.Href)
	require.Equal(t, 2, pair.Messages)
	require.Equal(t, []string{"cc/bd-agent"}, bdHandles(pair.People), "the account prefix is shown on its own")
	require.Equal(t, "_example_agent", pair.People[0].Account)
	require.Len(t, pair.Pair, 2)

	require.Equal(t, "direct", direct.Kind)
	require.Equal(t, "the build is green", direct.Last)
	require.Equal(t, "cc/bd-app and cc/bd-reader", direct.Title)

	html := lkGet(t, mux, "/console/board")
	require.Contains(t, html, `href="/console/board" data-seam-query aria-current="page">`, "every conversation is the default")
	require.Contains(t, html, `href="/console/board?dm=`+a+`.`+b+`" data-seam-query data-bd-convo="d:`+a+`.`+b+`">`)
	require.NotContains(t, html, `for you</span>`)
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
		ToKind: store.BoardToChannel, ToChannel: ch.ID, Body: "and once more", ReplyTo: posted[0].ID}, 25)

	html := lkGet(t, mux, "/console/board?channel="+ch.ID)
	at := -1
	for i, m := range append(posted, again) {
		next := strings.Index(html, `id="board-`+m.ID+`"`)
		require.Greater(t, next, at, "message %d comes after the one before it", i)
		at = next
	}
	// Six agents, six identities: the first five each in a color of its
	// own, the sixth in a second pattern.
	worn := map[string]bool{}
	var last string
	for i, m := range posted {
		got := regexp.MustCompile(`<li class="bd-msg (bd-i[1-5] bd-k[0-3]) is-lead" id="board-` + m.ID + `"`).FindStringSubmatch(html)
		require.Len(t, got, 2, "sender %d leads its run in an identity", i)
		require.False(t, worn[got[1]], "sender %d wears an identity of its own", i)
		worn[got[1]] = true
		want := "bd-k0"
		if i == 5 {
			want = "bd-k1"
		}
		require.True(t, strings.HasSuffix(got[1], want), "sender %d: %s", i, got[1])
		last = got[1]
	}
	require.Contains(t, html, `<li class="bd-msg `+last+`" id="board-`+again.ID+`"`, "the run's second message has no name, and the same identity")
	require.Contains(t, html, `<a class="bd-quote" href="#board-`+posted[0].ID+`">`, "a reply quotes what it answers")
	// One divider a day. The messages are half an hour old at most, so in the
	// first minutes of a day they are yesterday's, or on both sides of
	// midnight.
	var days []string
	for _, m := range append(posted, again) {
		day := "Yesterday"
		if m.CreatedAt.Local().Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
			day = "Today"
		}
		if !slices.Contains(days, day) {
			days = append(days, day)
		}
	}
	for _, day := range days {
		require.Contains(t, html, `<li class="bd-day"><span>`+day+`</span></li>`)
	}
	require.Equal(t, len(days), strings.Count(html, `class="bd-day"`), "one day, one divider")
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
	require.Contains(t, item, `<summary aria-label="The message's control/1 fields" title="The message's control/1 fields"><svg`, "the fields open from a mark that says what it holds")
	require.NotContains(t, item, `>fields</summary>`)

	item = bdItemHTML(t, html, working.ID)
	require.Contains(t, item, `<li class="bd-act tone-flow `)
	require.Contains(t, item, `is working on</span> <a class="bd-target" href="/console/tasks/`+task.ID+`">`)

	// The status that asked for the owner says what became of it, in place
	// and without alarm: its agent has posted a newer status since, and no
	// task holds it, so there is nowhere to go.
	item = bdItemHTML(t, html, f.ask.ID)
	require.Contains(t, item, `is blocked</span> <span class="bd-reason">needs a decision</span>`)
	require.Contains(t, item, `<span class="agent-ask is-moved">Needed you &middot; it has posted a newer status since</span></p>`)
	require.NotContains(t, item, "badge warn")
}

// A status that asked for the owner is drawn with what became of it and
// where the owner acts: the gate on its task (still open, answered, or the
// task closed), a newer status from its agent, or nothing that holds it.
func TestBdAskOf_WhatBecameOfIt(t *testing.T) {
	sent := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	cleared := sent.Add(time.Hour)
	const id = "01M9CCCCCCCCCCCCCCCCCCCCCC"
	ask := bdRow{Seq: 10, SentAt: sent, FromID: "01M9SESSION0000000000000000", NeedsOwner: true,
		Fields: []bdField{{Key: "state", Value: "blocked"}, {Key: "task", Value: id}}}
	task := func(mut func(*core.Task)) map[string]core.Task {
		tk := core.Task{ID: id, Status: core.TaskInProgress}
		mut(&tk)
		return map[string]core.Task{id: tk}
	}
	gate := func(who string) func(*core.Task) {
		return func(tk *core.Task) { tk.Gate = core.TaskGate{Who: who, What: "pick the change window"} }
	}
	for _, c := range []struct {
		name   string
		row    bdRow
		tasks  map[string]core.Task
		newest int64
		want   bdAsk
	}{
		{"open, on the owner", ask, task(gate("owner")), 10,
			bdAsk{State: "open", Who: "owner", What: "pick the change window", Href: "/console/tasks/" + id, Link: "Answer on the task"}},
		{"open, on someone else", ask, task(gate("human:legal")), 10,
			bdAsk{State: "open", Who: "human:legal", What: "pick the change window", Href: "/console/tasks/" + id, Link: "Open the task"}},
		{"answered after it asked", ask, task(func(tk *core.Task) {
			tk.Gate = core.TaskGate{Who: "owner", What: "pick", ClearedAt: &cleared, ClearedBy: "owner", Note: "Tuesday night"}
		}), 10, bdAsk{State: "answered", Note: "Tuesday night", At: &cleared, Href: "/console/tasks/" + id, Link: "Open the task"}},
		{"its task closed", ask, task(func(tk *core.Task) { tk.Status = core.TaskDone }), 10,
			bdAsk{State: "settled", What: "done", Href: "/console/tasks/" + id, Link: "Open the task"}},
		{"moved on, its task ungated", ask, task(func(*core.Task) {}), 12,
			bdAsk{State: "moved", Href: "/console/tasks/" + id, Link: "Open the task"}},
		{"held by nothing", ask, task(func(*core.Task) {}), 10,
			bdAsk{State: "loose", Href: "/console/sessions/01M9SESSION0000000000000000", Link: "Open its session"}},
		{"no task, moved on", bdRow{Seq: 10, SentAt: sent, FromID: "s", NeedsOwner: true}, nil, 11, bdAsk{State: "moved"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := bdAskOf(c.row, c.tasks, c.newest)
			require.NotNil(t, got)
			require.Equal(t, c.want, *got)
		})
	}
	require.Nil(t, bdAskOf(bdRow{Seq: 1}, nil, 0), "a status that asked nothing")
	earlier := sent.Add(-time.Hour)
	got := bdAskOf(ask, task(func(tk *core.Task) {
		tk.Gate = core.TaskGate{Who: "owner", What: "an older question", ClearedAt: &earlier}
	}), 10)
	require.Equal(t, "loose", got.State, "a gate cleared before the status asked did not answer it")
}

// Every sender wears one identity on the page. The agents active this week
// are placed first, in the order of their first post: up to twenty never
// share one, the first five differ in color, and an agent that joins later
// moves no one. A quiet agent is placed after them.
func TestBdIdentities_OnePerAgent(t *testing.T) {
	var senders []store.BoardConvoSender
	for i := range 22 {
		senders = append(senders, store.BoardConvoSender{Session: fmt.Sprintf("s%02d", i), FirstSeq: int64(100 + i), LastSeq: int64(200 + i)})
	}
	quiet := store.BoardConvoSender{Session: "quiet", FirstSeq: 1, LastSeq: 2}
	convos := []store.BoardConvo{{Senders: append([]store.BoardConvoSender{quiet}, senders[:11]...)}, {Senders: senders[11:20]}}
	got := bdIdentities(convos, 150)
	require.Len(t, got, 21)
	worn := map[string]string{}
	for _, s := range senders[:20] {
		id := got[s.Session]
		require.Regexp(t, `^bd-i[1-5] bd-k[0-3]$`, id)
		require.Empty(t, worn[id], "%s shares %s with %s", s.Session, id, worn[id])
		worn[id] = s.Session
	}
	colors := map[string]bool{}
	for _, s := range senders[:5] {
		require.True(t, strings.HasSuffix(got[s.Session], " bd-k0"))
		colors[got[s.Session]] = true
	}
	require.Len(t, colors, 5, "the first five each in a color of its own")
	require.Regexp(t, `^bd-i[1-5] bd-k[0-3]$`, got["quiet"], "a quiet agent past twenty shares one")

	// One more agent, posting later, moves no one placed before it.
	more := bdIdentities(append(convos, store.BoardConvo{Senders: senders[20:21]}), 150)
	for _, s := range senders[:20] {
		require.Equal(t, got[s.Session], more[s.Session], s.Session)
	}
	// With no one active, the first post decides: the quiet agent is first.
	require.True(t, strings.HasSuffix(bdIdentities(convos, 0)["quiet"], " bd-k0"))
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

// The head says what is going on in one line: how busy the board is and what
// the agents last said. Who is live and what each is doing is Now's, a link
// away, and is not drawn here a second time; the JSON still names them. A
// status that asked for the owner says, in the conversation, what became of
// it. The board asks nothing of the owner itself.
func TestBoardGlance_SaysWhatIsGoingOn(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	bdSeed(t, db)
	var d bdPageData
	getJSON(t, mux, "/console/board", &d)
	g := d.Glance
	require.Equal(t, 4, g.LastHour)
	require.Equal(t, 3, g.LiveConvos)
	require.Equal(t, 1, g.Blocked, "the agent's newest status says it is blocked")
	require.Zero(t, g.Working)
	require.Len(t, g.Agents, 1)
	require.Equal(t, "blocked", g.Agents[0].State)
	require.Equal(t, d.Messages[0].Seq, g.Newest)

	html := lkGet(t, mux, "/console/board")
	// The figure says of how many: the sidebar counts every live agent, and
	// not each of them posts a status here.
	require.GreaterOrEqual(t, g.Live, 1, "the agent that posted is live")
	require.Contains(t, html, `<p class="bd-story"><strong>4 messages</strong> in the last hour, across 3 conversations`+
		`. <strong>1 of `+plural(g.Live, "live agent", "live agents")+`</strong> blocked or failed, by their last statuses.</p>`)
	require.Contains(t, html, `data-board-newest="`+fmt.Sprint(g.Newest)+`"`, "the page names its newest message for board.js")
	require.Contains(t, html, `<header class="mv2-bar bd-bar">`)
	require.Contains(t, html, `<a class="bd-now" href="/console/now">Live agents on Now`)
	for _, gone := range []string{"bd-glance", "bd-tile", "bd-roster", "agent-said", "agent-row"} {
		require.NotContains(t, html, gone, "the agents are Now's: the Board draws no second roster and no tiles")
	}
	require.Equal(t, 1, strings.Count(html, "blocked or failed"), "said once")
	require.Equal(t, "loose", g.Agents[0].Act.Ask.State, "its newest status, on no task")
	require.Contains(t, html, `Needed you &middot; no gate on a task holds it <a href="/console/sessions/`)
	require.NotContains(t, html, "waiting on you")

	// A quiet board says when it last spoke.
	now := time.Now()
	require.Equal(t, []bdBit{{Text: "Quiet: the last message was " + agoAt(now.Add(-3*time.Hour), now) + ". "},
		{Text: "No live agent has said what it is doing in the last day. "}},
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

// The head's first figure about agents says of how many: "4 of 16 live agents
// working" beside a sidebar that counts 16, and the figures after it are bare.
// A count the live sessions do not cover says only itself.
func TestBoardStory_SaysOfHowManyLiveAgents(t *testing.T) {
	now := time.Now()
	words := func(g bdGlance) string {
		g.LastAt, g.LastHour, g.LiveConvos = now, 2, 1
		var b strings.Builder
		for _, bit := range bdStory(g, now) {
			b.WriteString(bit.Strong + bit.Text)
		}
		return b.String()
	}
	require.Contains(t, words(bdGlance{Live: 16, Working: 4}), "4 of 16 live agents working, by their last statuses.")
	require.Contains(t, words(bdGlance{Live: 16, Working: 4, Waiting: 1, Blocked: 2}),
		"4 of 16 live agents working, 1 waiting and 2 blocked or failed, by their last statuses.")
	require.Contains(t, words(bdGlance{Live: 1, Working: 1}), "1 of 1 live agent working")
	require.Contains(t, words(bdGlance{Live: 0, Waiting: 2}), "2 live agents waiting")
	require.NotContains(t, words(bdGlance{Live: 0, Waiting: 2}), " of ")
	require.Contains(t, words(bdGlance{Live: 5}), "No live agent has said what it is doing in the last day.")
}
