package console

// The Board screen (the message_board optional feature; plan
// family-fences-board-warrants, MB5): the owner reads the message board --
// every channel and every message, filtered by sender, channel and type --
// and the inbox, the statuses agents marked needs_owner. It is read-only: the
// owner posts nothing in this version (the owner's G1 answer M5), opens or
// closes no channel and adds no member. Its one write is the owner's own read
// mark on the inbox (Mark read, as the Mishaps screen's Mark reviewed), which
// moves only the owner's cursor row (board_cursors session ''), never a
// message.
//
// Every read goes through the request's handle (s.db): under peer_auth a
// message whose sender or recipient works in a project locked to this
// browser, and a channel homed in one, are absent from the read itself
// (store view.go).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/features"
	"github.com/arctop/seamless/internal/store"
)

const (
	boardPath = "/console/board"
	// boardInboxShown is how many inbox statuses the page draws.
	boardInboxShown = 20
	// boardPageSize is how many messages one page of the list draws.
	boardPageSize = 50
)

// bdRow is one message as the Board screen shows it.
type bdRow struct {
	ID string `json:"id"`
	// Anchor is the row's element id: the inbox and the list each draw a
	// status that asks for the owner, under their own ids.
	Anchor string    `json:"-"`
	Seq    int64     `json:"seq"`
	SentAt time.Time `json:"sent_at"`
	// From is the sender session's name, FromID its id; Account its
	// restricted account, "" for the owner's own.
	From    string `json:"from"`
	FromID  string `json:"from_id"`
	Account string `json:"account,omitempty"`
	// To is the recipient as the page names it: a session's name, or the
	// channel's name; ToID is the session's or channel's id.
	To     string `json:"to"`
	ToID   string `json:"to_id"`
	ToKind string `json:"to_kind"`
	// Project is the project the sender posted from.
	Project string `json:"project,omitempty"`
	Type    string `json:"type"`
	Schema  string `json:"schema,omitempty"`
	// Text is a text message's words; Fields a typed message's, one per
	// line as key and value.
	Text       string    `json:"text,omitempty"`
	Fields     []bdField `json:"fields,omitempty"`
	Refs       []string  `json:"refs"`
	ReplyTo    string    `json:"reply_to,omitempty"`
	NeedsOwner bool      `json:"needs_owner,omitempty"`
	Size       int       `json:"size"`
	Dropped    int       `json:"dropped,omitempty"`
	New        bool      `json:"new,omitempty"`
	Position   string    `json:"position,omitempty"`
}

// bdField is one typed field.
type bdField struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// bdOption is one choice of a filter menu.
type bdOption struct {
	Value    string `json:"value"`
	Label    string `json:"label"`
	Count    int    `json:"count"`
	Selected bool   `json:"selected,omitempty"`
}

// bdChannel is one channel as the page lists it.
type bdChannel struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Home     string   `json:"home"`
	Members  []string `json:"members"`
	Messages int      `json:"messages"`
	Closed   bool     `json:"closed,omitempty"`
	Href     string   `json:"href"`
}

// bdFilter is the page's query.
type bdFilter struct {
	Sender  string `json:"sender,omitempty"`
	Account string `json:"account,omitempty"`
	Channel string `json:"channel,omitempty"`
	// DM is a direct conversation, its two sessions' ids joined by a dot,
	// the lesser first.
	DM     string `json:"dm,omitempty"`
	Type   string `json:"type,omitempty"`
	Before int64  `json:"before,omitempty"`
}

// active reports whether any filter is set.
func (f bdFilter) active() bool {
	return f.Sender != "" || f.Account != "" || f.Channel != "" || f.DM != "" || f.Type != ""
}

// pair is DM's two sessions, empty for none.
func (f bdFilter) pair() [2]string {
	a, b, ok := strings.Cut(f.DM, ".")
	if !ok {
		return [2]string{}
	}
	return [2]string{a, b}
}

// bdPageData is the Board screen's payload, and its JSON.
type bdPageData struct {
	// Inbox is the statuses that ask for the owner, newest first;
	// InboxUnread how many of them are past the owner's read mark (the
	// sidebar's queue), InboxThrough the newest one's seq, which Mark read
	// marks the inbox read through.
	Inbox        []bdRow `json:"inbox"`
	InboxUnread  int     `json:"inbox_unread"`
	InboxThrough int64   `json:"inbox_through,omitempty"`
	// Messages is the filtered list, newest first; More says older ones lie
	// past it, at Older.
	Messages []bdRow `json:"messages"`
	More     bool    `json:"more,omitempty"`
	Older    string  `json:"older,omitempty"`
	// Total counts every message the board holds that this browser may see.
	Total    int         `json:"total"`
	Channels []bdChannel `json:"channels"`
	// Conversations are the board as chats (board_chat.go): every channel
	// and every direct pair, newest activity first; Glance says what is going
	// on. Chat is the selected conversation, oldest first, for the page.
	Conversations []bdConvo `json:"conversations"`
	Glance        bdGlance  `json:"glance"`
	Chat          bdChat    `json:"-"`
	// InboxItems are Inbox as the page draws them: each status in words.
	InboxItems []bdItem   `json:"-"`
	Filter     bdFilter   `json:"filter"`
	Filtered   bool       `json:"filtered,omitempty"`
	Senders    []bdOption `json:"-"`
	Accounts   []bdOption `json:"-"`
	Types      []bdOption `json:"-"`
	// Narrowed is a type, sender or account filter set; Clear drops those
	// and keeps the conversation picked.
	Narrowed bool   `json:"-"`
	Clear    string `json:"-"`
}

// bdTypes are the message types the type filter takes.
var bdTypes = []string{string(store.BoardText), string(store.BoardControl), string(store.BoardStatus)}

// boardFilterOf reads and checks the page's query.
func boardFilterOf(q url.Values) (bdFilter, error) {
	f := bdFilter{Sender: strings.TrimSpace(q.Get("sender")), Account: strings.TrimSpace(q.Get("account")),
		Channel: strings.TrimSpace(q.Get("channel")), DM: strings.TrimSpace(q.Get("dm")), Type: strings.TrimSpace(q.Get("type"))}
	if f.Type != "" && !slices.Contains(bdTypes, f.Type) {
		return bdFilter{}, fmt.Errorf("type must be one of %s, got %q", strings.Join(bdTypes, ", "), f.Type)
	}
	if f.DM != "" {
		a, b, ok := strings.Cut(f.DM, ".")
		if !ok || a == "" || b == "" || a == b || strings.Contains(b, ".") {
			return bdFilter{}, fmt.Errorf("dm must be two sessions' ids joined by a dot, got %q", f.DM)
		}
		if f.Channel != "" {
			return bdFilter{}, fmt.Errorf("dm and channel pick a conversation each: send one")
		}
		a, b = store.BoardDirectPair(a, b)
		f.DM = a + "." + b
	}
	if raw := strings.TrimSpace(q.Get("before")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			return bdFilter{}, fmt.Errorf("before must be a message's number, got %q", raw)
		}
		f.Before = n
	}
	return f, nil
}

// query is f as the page's URL carries it, with before set to before (0 for
// none).
func (f bdFilter) query(before int64) string {
	v := url.Values{}
	for k, val := range map[string]string{"sender": f.Sender, "account": f.Account, "channel": f.Channel, "dm": f.DM, "type": f.Type} {
		if val != "" {
			v.Set(k, val)
		}
	}
	if before > 0 {
		v.Set("before", strconv.FormatInt(before, 10))
	}
	if len(v) == 0 {
		return boardPath
	}
	return boardPath + "?" + v.Encode()
}

// bdNames resolves sessions and channels through this request's handle, each
// once.
type bdNames struct {
	ctx      context.Context
	db       *sql.DB
	sessions map[string]core.Session
	channels map[string]store.BoardChannel
}

func (n *bdNames) session(id string) core.Session {
	if sess, ok := n.sessions[id]; ok {
		return sess
	}
	sess, found, err := store.SessionByID(n.ctx, n.db, id)
	if err != nil || !found {
		sess = core.Session{ID: id}
	}
	n.sessions[id] = sess
	return sess
}

func (n *bdNames) channel(id string) store.BoardChannel {
	if ch, ok := n.channels[id]; ok {
		return ch
	}
	ch, found, err := store.BoardChannelByID(n.ctx, n.db, id)
	if err != nil || !found {
		ch = store.BoardChannel{ID: id}
	}
	n.channels[id] = ch
	return ch
}

// row renders one message.
func (n *bdNames) row(m store.BoardMessage, readThrough int64) bdRow {
	sender := n.session(m.Sender.Session)
	r := bdRow{ID: m.ID, Seq: m.Seq, SentAt: m.CreatedAt, From: sessionLabel(sender), FromID: m.Sender.Session,
		Account: m.Sender.Account, ToKind: string(m.ToKind), Project: m.Sender.Project, Type: string(m.Type),
		Schema: m.Schema, Refs: m.Refs, ReplyTo: m.ReplyTo, NeedsOwner: m.NeedsOwner, Size: m.Size,
		Position: m.Sender.Position}
	if m.ToKind == store.BoardToChannel {
		ch := n.channel(m.ToChannel)
		r.ToID, r.To = m.ToChannel, ch.Name
		if r.To == "" {
			r.To = m.ToChannel
		}
	} else {
		r.ToID, r.To = m.ToSession, sessionLabel(n.session(m.ToSession))
	}
	if m.Type == store.BoardText {
		r.Text = m.Body
	} else {
		r.Fields = boardFields(m.Body)
	}
	r.New = m.NeedsOwner && m.Seq > readThrough
	return r
}

// boardFieldOrder puts a typed message's leading fields first: the verb or
// state, then the reason; the rest follow by name.
var boardFieldOrder = []string{"verb", "state", "reason", "task", "warrant", "until", "by", "expires_at", "revision",
	"pool", "from", "ids", "needs_owner"}

// boardFields renders a typed message's canonical body as its fields, the
// schema version aside (the row shows it); a body that is not a JSON object
// is shown as one raw field.
func boardFields(body string) []bdField {
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	var fields map[string]any
	if err := dec.Decode(&fields); err != nil || fields == nil {
		return []bdField{{Key: "body", Value: body}}
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		if k != "schema" {
			keys = append(keys, k)
		}
	}
	rank := func(k string) int {
		if i := slices.Index(boardFieldOrder, k); i >= 0 {
			return i
		}
		return len(boardFieldOrder)
	}
	slices.SortFunc(keys, func(a, b string) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	out := make([]bdField, 0, len(keys))
	for _, k := range keys {
		out = append(out, bdField{Key: k, Value: boardValue(fields[k])})
	}
	return out
}

// boardValue renders one typed value on one line.
func boardValue(v any) string {
	switch x := v.(type) {
	case nil:
		return "none"
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, boardValue(e))
		}
		return strings.Join(parts, ", ")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "?"
	}
	return string(raw)
}

// boardInboxUnread counts the statuses that ask for the owner past the
// owner's read mark, through db: the sidebar's Board badge and the
// Overview's card, one read for both (console-sidebar-badges-queue-or-pulse).
func boardInboxUnread(ctx context.Context, db *sql.DB) (int, error) {
	return store.BoardInboxUnread(ctx, db)
}

// bdData reads the page through this request's handle.
func (s *Service) bdData(ctx context.Context, f bdFilter) (bdPageData, error) {
	db := s.db(ctx)
	names := &bdNames{ctx: ctx, db: db, sessions: map[string]core.Session{}, channels: map[string]store.BoardChannel{}}
	read, err := store.BoardInboxRead(ctx, db)
	if err != nil {
		return bdPageData{}, err
	}
	d := bdPageData{Inbox: []bdRow{}, Messages: []bdRow{}, Channels: []bdChannel{}, Filter: f, Filtered: f.active(),
		Narrowed: f.Sender != "" || f.Account != "" || f.Type != "", Clear: bdFilter{Channel: f.Channel, DM: f.DM}.query(0)}
	inbox, _, err := store.ListBoardMessages(ctx, db, store.BoardListQuery{NeedsOwner: true, Limit: boardInboxShown})
	if err != nil {
		return bdPageData{}, err
	}
	for _, m := range inbox {
		row := names.row(m, read)
		row.Anchor = "board-inbox-" + m.ID
		d.Inbox = append(d.Inbox, row)
	}
	if len(inbox) > 0 {
		d.InboxThrough = inbox[0].Seq
	}
	if d.InboxUnread, err = boardInboxUnread(ctx, db); err != nil {
		return bdPageData{}, err
	}
	msgs, more, err := store.ListBoardMessages(ctx, db, store.BoardListQuery{Sender: f.Sender, Account: f.Account,
		Channel: f.Channel, Pair: f.pair(), Type: store.BoardMessageType(f.Type), Before: f.Before, Limit: boardPageSize})
	if err != nil {
		return bdPageData{}, err
	}
	ids := make([]string, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	drops, err := store.BoardDropsOf(ctx, db, ids)
	if err != nil {
		return bdPageData{}, err
	}
	for _, m := range msgs {
		row := names.row(m, read)
		row.Anchor, row.Dropped = "board-"+m.ID, len(drops[m.ID])
		d.Messages = append(d.Messages, row)
	}
	if more && len(msgs) > 0 {
		d.More, d.Older = true, f.query(msgs[len(msgs)-1].Seq)
	}
	senders, err := store.BoardSenderTallies(ctx, db)
	if err != nil {
		return bdPageData{}, err
	}
	accounts := map[string]int{}
	for _, t := range senders {
		d.Total += t.Posts
		d.Senders = append(d.Senders, bdOption{Value: t.Session, Label: sessionLabel(names.session(t.Session)),
			Count: t.Posts, Selected: t.Session == f.Sender})
		key := t.Account
		if key == "" {
			key = store.BoardOwnerAccountFilter
		}
		accounts[key] += t.Posts
	}
	for _, key := range slices.Sorted(maps.Keys(accounts)) {
		label := "account " + key
		if key == store.BoardOwnerAccountFilter {
			label = "your own account"
		}
		d.Accounts = append(d.Accounts, bdOption{Value: key, Label: label, Count: accounts[key], Selected: key == f.Account})
	}
	tallies, err := store.BoardChannelTallies(ctx, db)
	if err != nil {
		return bdPageData{}, err
	}
	for _, t := range tallies {
		members := make([]string, 0, len(t.MemberIDs))
		for _, id := range t.MemberIDs {
			members = append(members, sessionLabel(names.session(id)))
		}
		d.Channels = append(d.Channels, bdChannel{ID: t.ID, Name: t.Name, Home: t.HomeProject, Members: members,
			Messages: t.Messages, Closed: t.ClosedAt != nil, Href: bdFilter{Channel: t.ID}.query(0)})
	}
	for _, typ := range bdTypes {
		d.Types = append(d.Types, bdOption{Value: typ, Label: typ, Selected: typ == f.Type})
	}
	if err := s.bdChats(ctx, db, names, &d, time.Now()); err != nil {
		return bdPageData{}, err
	}
	return d, nil
}

// bdChats fills the page's conversations, chat and glance (board_chat.go).
func (s *Service) bdChats(ctx context.Context, db *sql.DB, names *bdNames, d *bdPageData, now time.Time) error {
	tasks, err := bdTasksOf(ctx, db, d.Messages, d.Inbox)
	if err != nil {
		return err
	}
	set, err := s.bdConversations(ctx, db, names, d, tasks, now)
	if err != nil {
		return err
	}
	if d.Glance, err = s.bdGlanceOf(ctx, db, names, d, set, tasks, now); err != nil {
		return err
	}
	if d.Chat, err = s.bdChatOf(ctx, db, names, d, set, tasks, now); err != nil {
		return err
	}
	for _, r := range d.Inbox {
		key := bdConvoKey(r)
		it := bdItem{Row: r, Act: bdActOf(r, tasks, bdAddressee(r)), Face: bdFaceOf(names.session(r.FromID))}
		if it.Act != nil {
			it.Act.Asks = false // every status here asks for the owner: the section says so
		}
		it.Face.Tone = set.tone(key, r.FromID)
		if c, ok := set.get(key); ok {
			it.Where, it.WhereHref, it.WhereDirect = c.Title, c.Href, c.Kind == "direct"
		}
		d.InboxItems = append(d.InboxItems, it)
	}
	d.Conversations = set.list
	return nil
}

// boardPage is GET /console/board.
func (s *Service) boardPage(w http.ResponseWriter, r *http.Request) {
	f, err := boardFilterOf(r.URL.Query())
	if err != nil {
		s.badRequest(w, r, err.Error())
		return
	}
	d, err := s.bdData(r.Context(), f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, d)
		return
	}
	s.render(w, r, "board", pageData{Title: "Board", Active: "board", Data: d})
}

// boardInboxMarkRead is POST /console/board/inbox/read: the owner marks the
// inbox read through the newest status the page drew (through, its number),
// and the sidebar's Board badge and the Overview's card count only the
// statuses after it. The mark never moves back. It writes the owner's cursor
// row alone, and no message. Wrapped in ownerHands in Register: clearing the
// owner's queue is the owner's acknowledgement, never an agent's.
func (s *Service) boardInboxMarkRead(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	through, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("through")), 10, 64)
	if err != nil || through <= 0 {
		s.formError(w, r, http.StatusBadRequest, "through must be a status's number, as the Board page sends it")
		return
	}
	// Only a status this browser may see is marked through: a seq past the
	// newest one its handle shows is cut back to that one.
	shown, _, err := store.ListBoardMessages(ctx, s.db(ctx), store.BoardListQuery{NeedsOwner: true, Limit: 1})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(shown) == 0 {
		through = 0
	} else {
		through = min(through, shown[0].Seq)
	}
	moved, err := store.MarkBoardInboxRead(ctx, s.writeDB(), through, time.Now().UTC())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	unread, err := boardInboxUnread(ctx, s.db(ctx))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"moved": moved, "unread": unread})
		return
	}
	msg := "Marked the inbox read."
	if !moved {
		msg = "Already read through that status."
	}
	http.Redirect(w, r, withNotice(&url.URL{Path: boardPath}, msg), http.StatusSeeOther)
}

// needBoardInbox is the statuses that ask for the owner past the owner's read
// mark, while the board is on: the Overview's card, counted as the sidebar's
// Board badge counts it.
func (s *Service) needBoardInbox(ctx context.Context) []attnCard {
	if !features.Enabled(s.effectiveFeatures(ctx), features.MessageBoard) {
		return nil
	}
	n, err := boardInboxUnread(ctx, s.db(ctx))
	if err != nil {
		s.logger.Warn("console: board inbox for the needs strip", "error", err)
		return nil
	}
	if n == 0 {
		return nil
	}
	return []attnCard{{
		Kind: needBoard, Sev: "warn", Icon: "inbox", Count: n,
		Title: plural(n, "agent status asks for you", "agent statuses ask for you"),
		Sub:   "on the message board · read them, then mark them read",
		Href:  boardPath + "#board-inbox",
	}}
}

// needBoard is the Board inbox's card kind, beside needs.go's list.
const needBoard = "board-inbox"
