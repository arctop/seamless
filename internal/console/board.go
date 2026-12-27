package console

// The Board screen (the message_board optional feature; plan
// family-fences-board-warrants, MB5): the owner reads the message board --
// every channel and every message, filtered by sender, channel and type. It
// is read-only: the owner posts nothing in this version (the owner's G1
// answer M5), opens or closes no channel and adds no member.
//
// The board is the agents' channel, not the owner's inbox (task
// 01M9HSP7CMP8YCYXSN7GZ1B23G): the screen asks for no attention -- no badge,
// no item on Home, no read mark. What waits on the owner waits as a gate on
// a task, where the owner can act (the task's page, Home), and the
// agent says so in its own session; a status that asked for the owner
// (needs_owner) is drawn where it was posted, with what became of it
// (bdAskOf).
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
	"github.com/arctop/seamless/internal/store"
)

const (
	boardPath = "/console/board"
	// boardPageSize is how many messages one page of the list draws.
	boardPageSize = 50
)

// bdRow is one message as the Board screen shows it.
type bdRow struct {
	ID     string    `json:"id"`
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
	// Href is the page with this choice made and every other filter kept:
	// a choice of the sender or the account menu is a link.
	Href string `json:"-"`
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
	Conversations []bdConvo  `json:"conversations"`
	Glance        bdGlance   `json:"glance"`
	Chat          bdChat     `json:"-"`
	Filter        bdFilter   `json:"filter"`
	Filtered      bool       `json:"filtered,omitempty"`
	Senders       []bdOption `json:"-"`
	Accounts      []bdOption `json:"-"`
	Types         []bdOption `json:"-"`
	// AnySender and AnyAccount are the page with that one filter dropped;
	// SenderLabel and AccountLabel name the choice in force on its menu.
	AnySender, AnyAccount     string `json:"-"`
	SenderLabel, AccountLabel string `json:"-"`
	// Narrowed is a type, sender or account filter set; Clear drops those
	// and keeps the conversation picked.
	Narrowed bool   `json:"-"`
	Clear    string `json:"-"`
	// Fences are the board conversations across a fence the owner opened or
	// was asked to (board_conversations.go), newest first; nil without
	// peer_auth.
	Fences []bdFence `json:"fences,omitempty"`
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

// bdFilterWith is the page under f with one of its sender or account filters
// set to value ("" drops it), from the newest message again.
func bdFilterWith(f bdFilter, field, value string) string {
	switch field {
	case "sender":
		f.Sender = value
	case "account":
		f.Account = value
	}
	return f.query(0)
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
func (n *bdNames) row(m store.BoardMessage) bdRow {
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

// bdData reads the page through this request's handle.
func (s *Service) bdData(ctx context.Context, f bdFilter) (bdPageData, error) {
	db := s.db(ctx)
	names := &bdNames{ctx: ctx, db: db, sessions: map[string]core.Session{}, channels: map[string]store.BoardChannel{}}
	d := bdPageData{Messages: []bdRow{}, Channels: []bdChannel{}, Filter: f, Filtered: f.active(),
		Narrowed: f.Sender != "" || f.Account != "" || f.Type != "", Clear: bdFilter{Channel: f.Channel, DM: f.DM}.query(0)}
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
		row := names.row(m)
		row.Dropped = len(drops[m.ID])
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
			Count: t.Posts, Selected: t.Session == f.Sender, Href: bdFilterWith(f, "sender", t.Session)})
		if t.Session == f.Sender {
			d.SenderLabel = agentHandle(d.Senders[len(d.Senders)-1].Label)
		}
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
		d.Accounts = append(d.Accounts, bdOption{Value: key, Label: label, Count: accounts[key], Selected: key == f.Account,
			Href: bdFilterWith(f, "account", key)})
		if key == f.Account {
			d.AccountLabel = label
		}
	}
	d.AnySender, d.AnyAccount = bdFilterWith(f, "sender", ""), bdFilterWith(f, "account", "")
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
	if d.Fences, err = s.bdFencesOf(ctx, names, time.Now()); err != nil {
		return bdPageData{}, err
	}
	return d, nil
}

// bdChats fills the page's conversations, chat and glance (board_chat.go).
func (s *Service) bdChats(ctx context.Context, db *sql.DB, names *bdNames, d *bdPageData, now time.Time) error {
	tasks, err := bdTasksOf(ctx, db, d.Messages)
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
