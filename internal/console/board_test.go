package console

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/events"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

var bdOn = config.Features{MessageBoard: true}

// bdPost posts one message straight into the store, at's minutes ago.
func bdPost(t *testing.T, db *sql.DB, m store.BoardMessage, ago int) store.BoardMessage {
	t.Helper()
	m.CreatedAt = time.Now().UTC().Add(-time.Duration(ago) * time.Minute)
	if m.Type == "" {
		m.Type = store.BoardText
	}
	if m.ToKind == "" {
		m.ToKind = store.BoardToSession
	}
	out, err := store.PostBoardMessage(context.Background(), db, m)
	require.NoError(t, err)
	return out
}

// bdStatus is a status that asks for the owner.
func bdStatus(sender store.BoardSender, to string) store.BoardMessage {
	return store.BoardMessage{Sender: sender, ToSession: to, Type: store.BoardStatus, Schema: "status/1",
		Body: `{"reason":"needs_decision","schema":"status/1","state":"blocked"}`, NeedsOwner: true}
}

// bdFixture is two senders (one a restricted account's), a reader, a
// channel, and one message of each kind.
type bdFixture struct {
	app, agent, reader string
	channel            store.BoardChannel
	direct, control    store.BoardMessage
	ask, inChannel     store.BoardMessage
}

func bdSeed(t *testing.T, db *sql.DB) bdFixture {
	t.Helper()
	ctx := context.Background()
	f := bdFixture{app: lkSeedSession(t, db, "cc/bd-app", "example-app"),
		agent: bdSeedAccountSession(t, db, "_example_agent", "cc/bd-agent", "example-ops"), reader: lkSeedSession(t, db, "cc/bd-reader", "example-app")}
	ch, err := store.OpenBoardChannel(ctx, db, store.BoardChannel{Name: "mission-42", HomeProject: "example-app",
		CreatedSession: f.app, CreatedAt: time.Now().UTC().Add(-time.Hour)})
	require.NoError(t, err)
	f.channel = ch
	_, err = store.JoinBoardChannel(ctx, db, ch.ID, f.reader, store.BoardAddedSelf, time.Now().UTC().Add(-time.Hour))
	require.NoError(t, err)
	app := store.BoardSender{Session: f.app, Project: "example-app"}
	agent := store.BoardSender{Session: f.agent, Account: "_example_agent", Project: "example-ops"}
	f.direct = bdPost(t, db, store.BoardMessage{Sender: app, ToSession: f.reader, Body: "the build is green"}, 40)
	f.control = bdPost(t, db, store.BoardMessage{Sender: agent, ToSession: f.reader, Type: store.BoardControl,
		Schema: "control/1", Body: `{"schema":"control/1","verb":"pause"}`}, 30)
	f.ask = bdPost(t, db, bdStatus(agent, f.reader), 20)
	f.inChannel = bdPost(t, db, store.BoardMessage{Sender: app, ToKind: store.BoardToChannel, ToChannel: ch.ID,
		Body: "standup in five"}, 10)
	return f
}

// bdSeedAccountSession is a restricted account's session, named as its
// sessions are: "<account>:<name>".
func bdSeedAccountSession(t *testing.T, db *sql.DB, account, name, project string) string {
	t.Helper()
	id, err := core.NewID()
	require.NoError(t, err)
	now := time.Now().UTC()
	require.NoError(t, store.CreateSession(context.Background(), db, core.Session{ID: id, Name: account + ":" + name,
		ProjectSlug: project, Account: account, Status: core.SessionActive, CreatedAt: now, UpdatedAt: now}))
	return id
}

func bdIDs(rows []bdRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// The Board page lists every message newest first and filters it by sender,
// account, channel (or direct messages only) and type; each filter is a menu
// of what the board holds, and a type it does not know is a bad request.
func TestBoardPage_ListsAndFilters(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	f := bdSeed(t, db)

	var d bdPageData
	getJSON(t, mux, "/console/board", &d)
	require.Equal(t, 4, d.Total)
	require.Equal(t, []string{f.inChannel.ID, f.ask.ID, f.control.ID, f.direct.ID}, bdIDs(d.Messages))
	require.False(t, d.Filtered)
	require.Equal(t, "mission-42", d.Messages[0].To)
	require.Equal(t, "channel", d.Messages[0].ToKind)
	require.Equal(t, "standup in five", d.Messages[0].Text)
	require.Equal(t, "_example_agent", d.Messages[2].Account)
	require.Equal(t, []bdField{{Key: "verb", Value: "pause"}}, d.Messages[2].Fields, "a typed message shows its fields")
	require.Len(t, d.Channels, 1)
	require.Equal(t, bdChannel{ID: f.channel.ID, Name: "mission-42", Home: "example-app", Members: []string{"cc/bd-app", "cc/bd-reader"},
		Messages: 1, Href: "/console/board?channel=" + f.channel.ID}, d.Channels[0])

	for _, c := range []struct {
		query string
		want  []string
	}{
		{"sender=" + f.app, []string{f.inChannel.ID, f.direct.ID}},
		{"account=_example_agent", []string{f.ask.ID, f.control.ID}},
		{"account=owner", []string{f.inChannel.ID, f.direct.ID}},
		{"channel=" + f.channel.ID, []string{f.inChannel.ID}},
		{"channel=direct", []string{f.ask.ID, f.control.ID, f.direct.ID}},
		{"type=status", []string{f.ask.ID}},
		{"type=text&sender=" + f.app + "&channel=direct", []string{f.direct.ID}},
	} {
		var got bdPageData
		getJSON(t, mux, "/console/board?"+c.query, &got)
		require.Equal(t, c.want, bdIDs(got.Messages), c.query)
		require.True(t, got.Filtered, c.query)
		require.Equal(t, 4, got.Total, "the total is the board's, whatever the filter")
	}

	html := lkGet(t, mux, "/console/board?type=control")
	require.Contains(t, html, `<form class="board-filters bd-filters" method="get" action="/console/board" data-seam-query data-seam-auto-submit>`)
	require.Contains(t, html, `<input type="radio" name="type" value="control" checked><span>Controls</span>`)
	require.Contains(t, html, `<input type="radio" name="type" value=""><span>Everything</span>`)
	require.Contains(t, html, `<option value="_example_agent">account _example_agent (2)</option>`)
	require.Contains(t, html, `id="board-`+f.control.ID+`"`, "id-keyed rows for the morph")
	require.NotContains(t, html, `id="board-`+f.direct.ID+`"`)
	require.Regexp(t, `href="/console/board" data-seam-query>(<svg[^>]*>.*?</svg>)?Clear</a>`, html)

	req := authedReq(httptest.NewRequest(http.MethodGet, "/console/board?type=chat", nil))
	req.Header.Set("Accept", "application/json")
	rr := do(mux, req)
	require.Equal(t, http.StatusBadRequest, rr.Code)
	require.Contains(t, rr.Body.String(), "type must be one of text, control, status")
}

// The page pages back through older messages, the filters kept.
func TestBoardPage_OlderMessages(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	sender := lkSeedSession(t, db, "cc/bd-many", "example-app")
	reader := lkSeedSession(t, db, "cc/bd-reader", "example-app")
	for i := range boardPageSize + 2 {
		bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: sender, Project: "example-app"},
			ToSession: reader, Body: "note"}, boardPageSize+2-i)
	}
	var d bdPageData
	getJSON(t, mux, "/console/board?type=text", &d)
	require.Len(t, d.Messages, boardPageSize)
	require.True(t, d.More)
	require.Equal(t, "/console/board?before="+itoa64(d.Messages[boardPageSize-1].Seq)+"&type=text", d.Older)
	var older bdPageData
	getJSON(t, mux, d.Older, &older)
	require.Len(t, older.Messages, 2)
	require.False(t, older.More)
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

// The page is the owner's reader: it offers no way to post, to open or close
// a channel or to add a member, and its one form, Mark read, writes the
// owner's read mark and no message.
func TestBoardPage_IsReadOnly(t *testing.T) {
	db, mux := newConsoleFeatures(t, bdOn)
	bdSeed(t, db)
	html := lkGet(t, mux, "/console/board")
	page := html[strings.Index(html, "data-board "):]
	posts := regexp.MustCompile(`<form[^>]*method="post"[^>]*>`).FindAllString(page, -1)
	require.Equal(t, []string{`<form class="kit-head-end" method="post" action="/console/board/inbox/read">`}, posts)
	for _, word := range []string{"board_post</code> as", "name=\"text\"", "Open a channel", "Add member", "Close channel"} {
		require.NotContains(t, html, word)
	}
	for _, path := range []string{"/console/board", "/console/board/post", "/console/board/channels"} {
		rr := ndPost(mux, path, url.Values{"text": {"hello"}}, false)
		require.Contains(t, []int{http.StatusMethodNotAllowed, http.StatusNotFound}, rr.Code, path)
	}
	before := blCountRows(t, db, `SELECT COUNT(*) FROM board_messages`)
	cursors := blCountRows(t, db, `SELECT COUNT(*) FROM board_cursors`)
	rr := ndPost(mux, "/console/board/inbox/read", url.Values{"through": {regexp.MustCompile(
		`name="through" value="(\d+)"`).FindStringSubmatch(html)[1]}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code, rr.Body.String())
	require.Equal(t, before, blCountRows(t, db, `SELECT COUNT(*) FROM board_messages`))
	require.Equal(t, 1, blCountRows(t, db, `SELECT COUNT(*) FROM board_cursors WHERE session_id = '' AND channel_id = ''`))
	require.Equal(t, cursors+1, blCountRows(t, db, `SELECT COUNT(*) FROM board_cursors`), "the owner's mark, and nothing else")
}

func blCountRows(t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(context.Background(), q).Scan(&n))
	return n
}

// A status that asks for the owner is a queue: the sidebar's Board badge and
// the Overview's card count the ones past the owner's read mark, the inbox
// marks them new, and Mark read clears both; a status after the mark brings
// them back, counted since it, and a stale page's mark moves nothing.
func TestBoardInbox_BadgeCardAndMarkRead(t *testing.T) {
	c := ndNew(t, "basic", bdOn)
	f := bdSeed(t, c.db)
	agent := store.BoardSender{Session: f.agent, Account: "_example_agent", Project: "example-ops"}
	second := bdPost(t, c.db, bdStatus(agent, f.reader), 5)

	card := ndCard(t, ndRead(t, c.mux).Attention, needBoard)
	require.Equal(t, 2, card.Count)
	require.Equal(t, "2 agent statuses ask for you", card.Title)
	require.Equal(t, "/console/board#board-inbox", card.Href)
	page := getHTMLBody(t, c.mux, "/console/settings")
	require.Regexp(t, `href="/console/board"[^>]*>.*?<span class="count"[^>]*>2</span>`, regexpNav(page),
		"the badge counts what the card counts")

	var d bdPageData
	getJSON(t, c.mux, "/console/board", &d)
	require.Equal(t, []string{second.ID, f.ask.ID}, bdIDs(d.Inbox))
	require.Equal(t, 2, d.InboxUnread)
	require.Equal(t, second.Seq, d.InboxThrough)
	require.True(t, d.Inbox[0].New)
	html := getHTMLBody(t, c.mux, "/console/board")
	require.Contains(t, html, `id="board-inbox-`+second.ID+`"`)
	require.Contains(t, html, `<strong>2</strong> statuses ask for you`)

	rr := ndPost(c.mux, "/console/board/inbox/read", url.Values{"through": {itoa64(d.InboxThrough)}}, true)
	require.Equal(t, http.StatusNoContent, rr.Code, rr.Body.String())
	require.Equal(t, "/console/board?notice="+url.QueryEscape("Marked the inbox read."), rr.Header().Get("X-Seam-Location"))
	require.NotContains(t, ndKinds(ndRead(t, c.mux).Attention), needBoard)
	require.NotRegexp(t, `href="/console/board"[^>]*>.*?<span class="count"`, regexpNav(getHTMLBody(t, c.mux, "/console/settings")))
	require.Contains(t, getHTMLBody(t, c.mux, "/console/board"), "Read through the newest status: nothing new since.")

	// A new status brings the card and the badge back, counted since the mark.
	third := bdPost(t, c.db, bdStatus(agent, f.reader), 0)
	require.Equal(t, 1, ndCard(t, ndRead(t, c.mux).Attention, needBoard).Count)
	d = bdPageData{}
	getJSON(t, c.mux, "/console/board", &d)
	require.True(t, d.Inbox[0].New)
	require.Equal(t, third.ID, d.Inbox[0].ID)
	require.False(t, d.Inbox[1].New, "read before the mark")

	// A stale page's mark moves nothing; a through past the newest status is
	// cut back to it; a through the page could not send is refused.
	rr = ndPost(c.mux, "/console/board/inbox/read", url.Values{"through": {itoa64(second.Seq)}}, false)
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), url.QueryEscape("Already read through that status."))
	require.Equal(t, 1, ndCard(t, ndRead(t, c.mux).Attention, needBoard).Count)
	require.Equal(t, http.StatusBadRequest, ndPost(c.mux, "/console/board/inbox/read", url.Values{"through": {"all"}}, false).Code)
	req := authedReq(httptest.NewRequest(http.MethodPost, "/console/board/inbox/read",
		strings.NewReader(url.Values{"through": {"999999"}}.Encode())))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	rr = do(c.mux, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	var out struct {
		Moved  bool
		Unread int
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &out))
	require.True(t, out.Moved)
	require.Zero(t, out.Unread)
	fourth := bdPost(t, c.db, bdStatus(agent, f.reader), 0)
	d = bdPageData{}
	getJSON(t, c.mux, "/console/board", &d)
	require.Equal(t, fourth.ID, d.Inbox[0].ID)
	require.Equal(t, 1, d.InboxUnread, "the mark stopped at the newest status there was")
}

// Marking the inbox read is the owner's acknowledgement: an agent's process
// and a paired device are refused, and the mark does not move.
func TestBoardInbox_MarkReadIsTheOwnersHands(t *testing.T) {
	c := ndNew(t, "advanced", bdOn)
	f := bdSeed(t, c.db)
	for _, caller := range uohCallers(t) {
		if caller.owner {
			continue
		}
		rr := uohPost(t, c.mux, caller, "/console/board/inbox/read", "through="+itoa64(f.ask.Seq))
		uohRequireRefused(t, rr, caller, caller.name)
		read, err := store.BoardInboxRead(context.Background(), c.db)
		require.NoError(t, err)
		require.Zero(t, read, caller.name)
	}
}

// Under peer_auth a message whose sender works in a project locked to this
// browser, and a channel homed in one, are absent from the page, the inbox,
// the filters and the badge alike.
func TestBoardPage_LockedProjectIsAbsent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seam.db")
	db, err := storetest.OpenFresh(t, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	for _, slug := range []string{"example-finance", "example-app"} {
		_, err := store.EnsureProject(ctx, db, slug, slug)
		require.NoError(t, err)
	}
	app := lkSeedSession(t, db, "cc/bd-app", "example-app")
	fin := lkSeedSession(t, db, "cc/bd-fin", "example-finance")
	reader := lkSeedSession(t, db, "cc/bd-reader", "example-app")
	shown := bdPost(t, db, store.BoardMessage{Sender: store.BoardSender{Session: app, Project: "example-app"},
		ToSession: reader, Body: "visible"}, 5)
	bdPost(t, db, bdStatus(store.BoardSender{Session: fin, Project: "example-finance"}, reader), 4)
	_, err = store.OpenBoardChannel(ctx, db, store.BoardChannel{Name: "ledger", HomeProject: "example-finance",
		CreatedSession: fin, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)

	view, err := store.OpenView(path, []string{"example-finance"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = view.Close() })
	svc, err := New(Config{DB: view, WriteDB: db, Events: events.NewRecorder(db), APIKey: testKey,
		Retrieve: retrieve.New(view, nil, config.Defaults().Budgets, nil), Level: "advanced", Features: bdOn})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)

	var d bdPageData
	getJSON(t, mux, "/console/board", &d)
	require.Equal(t, []string{shown.ID}, bdIDs(d.Messages))
	require.Equal(t, 1, d.Total)
	require.Empty(t, d.Inbox)
	require.Zero(t, d.InboxUnread)
	require.Empty(t, d.Channels)
	html := lkGet(t, mux, "/console/board")
	for _, word := range []string{"cc/bd-fin", fin, "example-finance", "ledger"} {
		require.NotContains(t, html, word)
	}
	require.NotRegexp(t, `href="/console/board"[^>]*>.*?<span class="count"`, regexpNav(lkGet(t, mux, "/console/settings")))
}

// The Board screen is a Basic screen of the Work group, after Locks, whose
// queue badge counts the inbox.
func TestBoardScreen_InTheSidebarWithItsBadge(t *testing.T) {
	sc, ok := screenByID("board")
	require.True(t, ok)
	require.Equal(t, groupWork, sc.Group)
	require.Equal(t, levelBasic, sc.Min)
	require.Equal(t, features.MessageBoard, sc.Feature)
	require.Equal(t, badgeQueue, sc.BadgeKind)
	n, found := navCounts{Board: 3}.count("board")
	require.True(t, found)
	require.Equal(t, 3, n)
}

// With the feature off -- the default -- the screen is gone from the sidebar,
// its routes answer the switched-off page (403 for a JSON caller), the mark
// does not move and the Overview has no card; turning it on restores them.
func TestBoardPage_FollowsTheFeature(t *testing.T) {
	c := ndNew(t, "advanced", config.Features{})
	f := bdSeed(t, c.db)
	require.NotContains(t, regexpNav(getHTMLBody(t, c.mux, "/console/settings")), `href="/console/board"`)
	require.Contains(t, getPeek(t, c.mux, "/console/board").Body.String(), `data-feature-off="`+string(features.MessageBoard)+`"`)
	req := authedReq(httptest.NewRequest(http.MethodGet, "/console/board", nil))
	req.Header.Set("Accept", "application/json")
	require.Equal(t, http.StatusForbidden, do(c.mux, req).Code)
	require.Equal(t, http.StatusForbidden, lkPost(c.mux, "/console/board/inbox/read?through="+itoa64(f.ask.Seq), true).Code)
	ndPost(c.mux, "/console/board/inbox/read", url.Values{"through": {itoa64(f.ask.Seq)}}, false)
	read, err := store.BoardInboxRead(context.Background(), c.db)
	require.NoError(t, err)
	require.Zero(t, read)
	require.NotContains(t, ndKinds(ndRead(t, c.mux).Attention), needBoard)

	require.NoError(t, store.SetFeaturesConfig(context.Background(), c.db, bdOn))
	require.Equal(t, 1, ndCard(t, ndRead(t, c.mux).Attention, needBoard).Count)
	require.Contains(t, regexpNav(getHTMLBody(t, c.mux, "/console/settings")), `href="/console/board"`)
}
