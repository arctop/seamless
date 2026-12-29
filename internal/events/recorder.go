// Package events is the append-only event log: the single write path for the
// record of everything (session lifecycle, memory write/read/supersede,
// injection, task transition, gardener action). Telemetry, retrieval stats, and
// the console feed all derive from this log. SSE fan-out is added in a later phase.
package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// truncationMarker is appended to a captured field that Truncate had to trim.
const truncationMarker = "\n… [truncated]"

// Truncate caps s to maxRunes runes, appending truncationMarker when it trims.
// A non-positive maxRunes disables truncation (returns s unchanged) -- the
// default for captured Interactions content, where retention pruning rather than
// truncation is the growth control. Rune-safe: never splits a multibyte rune.
func Truncate(s string, maxRunes int) string {
	if maxRunes <= 0 || len(s) <= maxRunes {
		// len (bytes) >= rune count, so a byte-length under the cap is safe.
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + truncationMarker
}

// kindArgs builds the "?,?,?" placeholder list and the matching []any args for
// an IN/NOT IN clause over kinds. It returns ("", nil) for an empty slice.
func kindArgs(kinds []core.EventKind) (string, []any) {
	if len(kinds) == 0 {
		return "", nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(kinds)), ",")
	args := make([]any, len(kinds))
	for i, k := range kinds {
		args[i] = string(k)
	}
	return ph, args
}

// subBuffer is the per-subscriber channel depth. A subscriber that falls behind
// simply drops events (the console's live feed is best-effort; the DB remains the
// source of truth), so a stalled SSE client never blocks the write path.
const subBuffer = 32

// Recorder appends events to the log, reads them back, and fans successfully
// recorded events out to live subscribers (the console SSE feed).
type Recorder struct {
	db *sql.DB
	// reader, when set, serves every read (ByID, ByKinds, ...) instead of db:
	// the console's peer_auth-filtered handle (ReadingFrom). Writes and the live
	// fan-out always stay on db and the shared hub.
	reader *sql.DB
	*hub
}

// hub is the state every Recorder sharing one event log shares: the live
// subscribers and the milestone layer's arming. ReadingFrom copies a Recorder
// but never its hub, so an event recorded through either reaches both's
// subscribers.
type hub struct {
	mu     sync.Mutex
	subs   map[int]chan core.Event
	wakes  map[int]wake // Wake's, by the same ids
	nextID int

	// milestonesArmed is whether ArmMilestones has run. Until then the
	// recorder appends events and nothing more -- no milestone checks -- so
	// unwired recorders (tests, benchmarks, one-shot tools) keep their
	// behavior and cost.
	milestonesArmed bool
}

// NewRecorder returns a Recorder backed by db.
func NewRecorder(db *sql.DB) *Recorder { return &Recorder{db: db, hub: &hub{}} }

// ReadingFrom returns a Recorder that answers every read from db -- a filtered
// handle (store.OpenView) on the same database -- while recording, milestones
// and the live fan-out stay this Recorder's. The console reads the event log
// through one, so an event about a locked project never reaches its pages
// without a lease.
func (r *Recorder) ReadingFrom(db *sql.DB) *Recorder {
	return &Recorder{db: r.db, reader: db, hub: r.hub}
}

// rdb is the handle reads go to.
func (r *Recorder) rdb() *sql.DB {
	if r.reader != nil {
		return r.reader
	}
	return r.db
}

// The milestone layer mints through RecordOnce (store.OnceRecorder).
var _ store.OnceRecorder = (*Recorder)(nil)

// ArmMilestones arms the milestone layer: from then on every successfully
// recorded event runs store.CheckMilestones. Call it once at wiring time,
// before serving.
func (r *Recorder) ArmMilestones() {
	r.mu.Lock()
	r.milestonesArmed = true
	r.mu.Unlock()
}

// mintMilestones runs the store milestone checks against an event that just
// landed. Best-effort by design: the event is already durably recorded, so a
// milestone failure is logged and never surfaces to the recording caller. The
// re-entrant call this makes through RecordOnce terminates immediately:
// milestone.reached is not a kind CheckMilestones watches.
func (r *Recorder) mintMilestones(ctx context.Context, e core.Event) {
	r.mu.Lock()
	armed := r.milestonesArmed
	r.mu.Unlock()
	if !armed {
		return
	}
	if err := store.CheckMilestones(ctx, r.db, r, e); err != nil {
		slog.Warn("events: milestone check", "kind", string(e.Kind), "error", err)
	}
}

// Subscribe registers a live-event channel and returns it with an unsubscribe
// func the caller must invoke when done (idempotent). Events are delivered
// best-effort: a full channel drops rather than blocks.
func (r *Recorder) Subscribe() (<-chan core.Event, func()) {
	ch := make(chan core.Event, subBuffer)
	r.mu.Lock()
	if r.subs == nil {
		r.subs = make(map[int]chan core.Event)
	}
	id := r.nextID
	r.nextID++
	r.subs[id] = ch
	r.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			r.mu.Lock()
			if c, ok := r.subs[id]; ok {
				delete(r.subs, id)
				close(c)
			}
			r.mu.Unlock()
		})
	}
}

// publish fans an event out to current subscribers, dropping to any that are
// full. It holds the lock so it cannot race an unsubscribe's close.
func (r *Recorder) publish(e core.Event) {
	r.mu.Lock()
	for _, ch := range r.subs {
		select {
		case ch <- e:
		default:
		}
	}
	for _, w := range r.wakes {
		w.set(e.Kind)
	}
	r.mu.Unlock()
}

// PayloadAccount is the payload key naming the restricted local account
// (peer_auth.restricted) whose request recorded an event. Record and RecordOnce
// set it (stampAccount), on every surface and for every kind, so the metadata
// feed (internal/feed) can name the account on a frame's actor whether or not a
// session was bound. No other payload uses the key.
const PayloadAccount = "account"

// stampAccount returns payload with PayloadAccount set to the restricted
// account the request in ctx speaks for (access.AccountOf). For every other
// caller -- the owner, background work with no View, peer_auth off -- and for
// a payload that already names one (a refusal recorded where ctx no longer
// holds the View), it returns payload itself, so those events are exactly what
// they were. It never writes into the caller's map: the caller may still hold
// it.
func stampAccount(ctx context.Context, payload map[string]any) map[string]any {
	acct := access.AccountOf(ctx)
	if acct == "" {
		return payload
	}
	if named, _ := payload[PayloadAccount].(string); named != "" {
		return payload
	}
	out := maps.Clone(payload)
	if out == nil {
		out = make(map[string]any, 1)
	}
	out[PayloadAccount] = acct
	return out
}

// Record appends an event, stamping a ULID id and UTC timestamp when absent and
// serializing Payload to JSON. A restricted account's request names the account
// in the payload (stampAccount). It returns the stored event's id. A non-fatal
// logging call site may ignore the id but should not ignore the error.
func (r *Recorder) Record(ctx context.Context, e core.Event) (string, error) {
	if e.Kind == "" {
		return "", fmt.Errorf("events.Record: empty kind")
	}
	if e.ID == "" {
		id, err := core.NewID()
		if err != nil {
			return "", fmt.Errorf("events.Record: %w", err)
		}
		e.ID = id
	}
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}

	e.Payload = stampAccount(ctx, e.Payload)
	payload := "{}"
	if len(e.Payload) > 0 {
		b, err := json.Marshal(e.Payload)
		if err != nil {
			return "", fmt.Errorf("events.Record: marshal payload: %w", err)
		}
		payload = string(b)
	}

	_, err := r.db.ExecContext(ctx,
		`INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		e.ID, core.FormatTime(e.TS), string(e.Kind),
		e.SessionID, e.ProjectSlug, e.ItemID, payload,
	)
	if err != nil {
		return "", fmt.Errorf("events.Record: insert: %w", err)
	}
	r.publish(e)
	r.mintMilestones(ctx, e)
	return e.ID, nil
}

// RecordOnce appends an event only if no event of its kind exists for its item
// -- the once-per-item latch behind moments like the momentum first-reuse
// mark. The guard and the insert are a single statement, so two concurrent
// recorders cannot both mint the moment; recorded is false when the latch had
// already been set, and subscribers see the event only when it actually
// landed. Like Record, it names a restricted account (stampAccount).
func (r *Recorder) RecordOnce(ctx context.Context, e core.Event) (id string, recorded bool, err error) {
	if e.Kind == "" {
		return "", false, fmt.Errorf("events.RecordOnce: empty kind")
	}
	if e.ItemID == "" {
		return "", false, fmt.Errorf("events.RecordOnce: empty item id (the latch is per item)")
	}
	if e.ID == "" {
		nid, err := core.NewID()
		if err != nil {
			return "", false, fmt.Errorf("events.RecordOnce: %w", err)
		}
		e.ID = nid
	}
	if e.TS.IsZero() {
		e.TS = time.Now().UTC()
	}
	e.Payload = stampAccount(ctx, e.Payload)
	payload := "{}"
	if len(e.Payload) > 0 {
		b, err := json.Marshal(e.Payload)
		if err != nil {
			return "", false, fmt.Errorf("events.RecordOnce: marshal payload: %w", err)
		}
		payload = string(b)
	}
	res, err := r.db.ExecContext(ctx,
		`INSERT INTO events (id, ts, kind, session_id, project_slug, item_id, payload)
		 SELECT ?, ?, ?, ?, ?, ?, ?
		 WHERE NOT EXISTS (SELECT 1 FROM events WHERE kind = ? AND item_id = ?)`,
		e.ID, core.FormatTime(e.TS), string(e.Kind),
		e.SessionID, e.ProjectSlug, e.ItemID, payload,
		string(e.Kind), e.ItemID,
	)
	if err != nil {
		return "", false, fmt.Errorf("events.RecordOnce: insert: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return "", false, fmt.Errorf("events.RecordOnce: rows affected: %w", err)
	}
	if n == 0 {
		return "", false, nil
	}
	r.publish(e)
	r.mintMilestones(ctx, e)
	return e.ID, true, nil
}

// ByID returns a single event by its id. ok is false (with a nil error) when no
// event has that id.
func (r *Recorder) ByID(ctx context.Context, id string) (core.Event, bool, error) {
	if id == "" {
		return core.Event{}, false, nil
	}
	rows, err := r.rdb().QueryContext(ctx,
		`SELECT id, ts, kind, session_id, project_slug, item_id, payload
		 FROM events WHERE id = ? LIMIT 1`, id)
	if err != nil {
		return core.Event{}, false, fmt.Errorf("events.ByID: %w", err)
	}
	evs, err := scanEvents(rows)
	if err != nil {
		return core.Event{}, false, err
	}
	if len(evs) == 0 {
		return core.Event{}, false, nil
	}
	return evs[0], true, nil
}

// BySession returns a session's events in chronological order (oldest first), so
// a caller can render the session's timeline. A non-positive limit defaults to
// 500.
func (r *Recorder) BySession(ctx context.Context, sessionID string, limit int) ([]core.Event, error) {
	if sessionID == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 500
	}
	rows, err := r.rdb().QueryContext(ctx,
		`SELECT id, ts, kind, session_id, project_slug, item_id, payload
		 FROM events WHERE session_id = ? ORDER BY ts ASC, id ASC LIMIT ?`, sessionID, limit)
	if err != nil {
		return nil, fmt.Errorf("events.BySession: %w", err)
	}
	return scanEvents(rows)
}

// LatestBySession returns a session's most recent events of the given kinds,
// newest first, capped at limit (default 50). Unlike BySession -- whose limit
// truncates from the oldest side, for timelines -- this reads from the newest
// side, for "what did this agent just do" trails. An empty kinds slice spans
// all kinds.
func (r *Recorder) LatestBySession(ctx context.Context, sessionID string, kinds []core.EventKind, limit int) ([]core.Event, error) {
	if sessionID == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	q := `SELECT id, ts, kind, session_id, project_slug, item_id, payload
	      FROM events WHERE session_id = ?`
	args := []any{sessionID}
	if ph, kArgs := kindArgs(kinds); ph != "" {
		q += ` AND kind IN (` + ph + `)`
		args = append(args, kArgs...)
	}
	q += ` ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.rdb().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("events.LatestBySession: %w", err)
	}
	return scanEvents(rows)
}

// byKindSQL reads the events of several kinds in time order as the kind index
// holds them: the first limit rows of each kind, merged. One IN list over the
// kinds sorts every row they have before it takes the first page, which on a
// long log is most of the log (2026-12-27: 1.5 s for the newest 200). cols are
// the columns read, id and ts among them; bound holds the further conditions,
// each opening with AND, their arguments in args; newest first unless oldest.
func byKindSQL(cols string, kinds []core.EventKind, bound string, args []any, oldest bool, limit int) (string, []any) {
	order := ` ORDER BY ts DESC, id DESC LIMIT ?`
	if oldest {
		order = ` ORDER BY ts ASC, id ASC LIMIT ?`
	}
	var (
		parts []string
		all   []any
	)
	for _, k := range kinds {
		parts = append(parts, `SELECT * FROM (SELECT `+cols+` FROM events WHERE kind = ?`+bound+order+`)`)
		all = append(append(append(all, string(k)), args...), limit)
	}
	if len(parts) == 1 {
		return parts[0], all
	}
	return `SELECT * FROM (` + strings.Join(parts, ` UNION ALL `) + `)` + order, append(all, limit)
}

// eventCols are the columns scanEvents reads, in its order.
const eventCols = `id, ts, kind, session_id, project_slug, item_id, payload`

// ByKinds returns events of any of the given kinds, newest first, strictly older
// than the compound (beforeTS, beforeID) cursor when it is set -- so a caller can
// page backwards through the Interactions feed without missing or repeating rows
// across a ts tie (ids are ULIDs, lexically ordered like ts). An empty kinds
// slice returns nil; a non-positive limit defaults to 200.
func (r *Recorder) ByKinds(ctx context.Context, kinds []core.EventKind, beforeTS, beforeID string, limit int) ([]core.Event, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	bound, args := "", []any(nil)
	if beforeTS != "" {
		bound, args = ` AND ts <= ? AND (ts < ? OR id < ?)`, []any{beforeTS, beforeTS, beforeID}
	}
	q, args := byKindSQL(eventCols, kinds, bound, args, false, limit)
	rows, err := r.rdb().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("events.ByKinds: %w", err)
	}
	return scanEvents(rows)
}

// ByKindsAfter returns events of any of the given kinds at or after afterTS,
// newest first. The optional compound (beforeTS, beforeID) cursor pages farther
// back without crossing the lower bound. It is the bounded-history query behind
// the Interactions screen's explicit "add recent" action; keeping the bound in
// SQL avoids reading an unbounded tail only to discard it in the console layer.
// An empty kinds slice returns nil; a non-positive limit defaults to 200.
func (r *Recorder) ByKindsAfter(ctx context.Context, kinds []core.EventKind, afterTS, beforeTS, beforeID string, limit int) ([]core.Event, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	bound, args := "", []any(nil)
	if afterTS != "" {
		bound, args = ` AND ts >= ?`, []any{afterTS}
	}
	if beforeTS != "" {
		bound += ` AND ts <= ? AND (ts < ? OR id < ?)`
		args = append(args, beforeTS, beforeTS, beforeID)
	}
	q, args := byKindSQL(eventCols, kinds, bound, args, false, limit)
	rows, err := r.rdb().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("events.ByKindsAfter: %w", err)
	}
	return scanEvents(rows)
}

// ByKindsSince returns events of any of the given kinds strictly newer than the
// (sinceTS, sinceID) cursor, oldest first -- the gap-fill query an SSE client
// runs after a reconnect to recover rows it missed. An empty kinds slice returns
// nil; a non-positive limit defaults to 200.
func (r *Recorder) ByKindsSince(ctx context.Context, kinds []core.EventKind, sinceTS, sinceID string, limit int) ([]core.Event, error) {
	if len(kinds) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 200
	}
	bound, args := "", []any(nil)
	if sinceTS != "" {
		bound, args = ` AND ts >= ? AND (ts > ? OR id > ?)`, []any{sinceTS, sinceTS, sinceID}
	}
	q, args := byKindSQL(eventCols, kinds, bound, args, true, limit)
	rows, err := r.rdb().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("events.ByKindsSince: %w", err)
	}
	return scanEvents(rows)
}

// Logged is an event with its row in the log: the insertion order, which a
// durable tail follows. Timestamps cannot stand in for it -- a caller may
// stamp an event's time, and a clock may step back -- and ULIDs minted in the
// same millisecond do not sort in the order they were made.
type Logged struct {
	Row int64
	core.Event
}

// Tail returns the events inserted after row afterRow, in insertion order,
// capped at limit (default 500). It is the durable tail a subscriber reads
// behind the best-effort live fan-out (Subscribe drops events for a full
// channel; the log never does). The rows about what waits on the owner are
// not in it (needKinds).
func (r *Recorder) Tail(ctx context.Context, afterRow int64, limit int) ([]Logged, error) {
	if limit <= 0 {
		limit = 500
	}
	ph, args := kindArgs(needKinds)
	args = append(append([]any{afterRow}, args...), limit)
	rows, err := r.rdb().QueryContext(ctx,
		`SELECT rowid, id, ts, kind, session_id, project_slug, item_id, payload
		 FROM events WHERE rowid > ? AND kind NOT IN (`+ph+`) ORDER BY rowid ASC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("events.Tail: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Logged
	for rows.Next() {
		var (
			l                 Logged
			ts, kind, payload string
		)
		if err := rows.Scan(&l.Row, &l.ID, &ts, &kind, &l.SessionID, &l.ProjectSlug, &l.ItemID, &payload); err != nil {
			return nil, fmt.Errorf("events.Tail: scan: %w", err)
		}
		t, err := core.ParseTime(ts)
		if err != nil {
			return nil, fmt.Errorf("events.Tail: parse ts: %w", err)
		}
		l.TS, l.Kind = t, core.EventKind(kind)
		if payload != "" && payload != "{}" {
			if err := json.Unmarshal([]byte(payload), &l.Payload); err != nil {
				return nil, fmt.Errorf("events.Tail: unmarshal payload: %w", err)
			}
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("events.Tail: rows: %w", err)
	}
	return out, nil
}

// NewestRow returns the newest event's row and id, or (0, "") for an empty
// log.
func (r *Recorder) NewestRow(ctx context.Context) (int64, string, error) {
	var row int64
	var id string
	err := r.rdb().QueryRowContext(ctx, `SELECT rowid, id FROM events ORDER BY rowid DESC LIMIT 1`).Scan(&row, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", fmt.Errorf("events.NewestRow: %w", err)
	}
	return row, id, nil
}

// RowOf returns the row of the event with this id. found is false when no
// event has it (pruned, or the log was replaced).
func (r *Recorder) RowOf(ctx context.Context, id string) (row int64, found bool, err error) {
	err = r.rdb().QueryRowContext(ctx, `SELECT rowid FROM events WHERE id = ?`, id).Scan(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("events.RowOf: %w", err)
	}
	return row, true, nil
}

// IDAt returns the id of the event at row, or "" when there is none.
func (r *Recorder) IDAt(ctx context.Context, row int64) (string, error) {
	var id string
	err := r.rdb().QueryRowContext(ctx, `SELECT id FROM events WHERE rowid = ?`, row).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("events.IDAt: %w", err)
	}
	return id, nil
}

// KindTick is one event's id, timestamp, and kind -- the minimal projection the
// console buckets into the interaction-volume histogram. ID lets an interactive
// bucket identify its newest represented row without fetching wide event
// payloads for the chart.
type KindTick struct {
	ID   string
	TS   time.Time
	Kind string
}

// KindTimeline returns the (id, ts, kind) of every event of the given kinds at
// or after sinceTS, newest first and capped at limit. project scopes to one
// project slug when non-empty. Only three narrow columns are read, so a wide
// window stays cheap.
// An empty sinceTS spans all history (bounded by limit); an empty kinds slice or
// non-positive limit returns nil.
func (r *Recorder) KindTimeline(ctx context.Context, kinds []core.EventKind, project, sinceTS string, limit int) ([]KindTick, error) {
	if len(kinds) == 0 || limit <= 0 {
		return nil, nil
	}
	bound, args := "", []any(nil)
	if project != "" {
		bound, args = ` AND project_slug = ?`, []any{project}
	}
	if sinceTS != "" {
		bound += ` AND ts >= ?`
		args = append(args, sinceTS)
	}
	q, args := byKindSQL(`id, ts, kind`, kinds, bound, args, false, limit)
	rows, err := r.rdb().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("events.KindTimeline: %w", err)
	}
	defer rows.Close()
	var out []KindTick
	for rows.Next() {
		var id, tsStr, kind string
		if err := rows.Scan(&id, &tsStr, &kind); err != nil {
			return nil, fmt.Errorf("events.KindTimeline scan: %w", err)
		}
		ts, err := core.ParseTime(tsStr)
		if err != nil {
			return nil, fmt.Errorf("events.KindTimeline time: %w", err)
		}
		out = append(out, KindTick{ID: id, TS: ts, Kind: kind})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("events.KindTimeline: %w", err)
	}
	return out, nil
}

// CountSince counts the events of one kind at or after sinceTS, from the
// kind's index alone.
func (r *Recorder) CountSince(ctx context.Context, kind core.EventKind, sinceTS string) (int, error) {
	var n int
	if err := r.rdb().QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE kind = ? AND ts >= ?`, string(kind), sinceTS).Scan(&n); err != nil {
		return 0, fmt.Errorf("events.CountSince: %w", err)
	}
	return n, nil
}

// SessionTick is one event's moment and the session it belongs to ("" for one
// no session caused): the minimal projection behind Now's pulse and each
// agent's activity strip.
type SessionTick struct {
	TS        time.Time
	SessionID string
}

// TicksSince returns the moment and the session of every event at or after
// since, oldest first, capped at limit (default 2000) -- the minimal
// projection behind the Now screen's activity pulse, which buckets them
// client-blind into a per-interval histogram, for the fleet and again for
// each agent on duty. Every kind an agent or the owner caused counts: the
// pulse measures how hard the fleet is running, and a tool call is exactly
// that; the daemon's own rows about what waits (needKinds) are not.
func (r *Recorder) TicksSince(ctx context.Context, since time.Time, limit int) ([]SessionTick, error) {
	if limit <= 0 {
		limit = 2000
	}
	ph, args := kindArgs(needKinds)
	args = append(append([]any{core.FormatTime(since)}, args...), limit)
	rows, err := r.rdb().QueryContext(ctx,
		`SELECT ts, session_id FROM events WHERE ts >= ? AND kind NOT IN (`+ph+`) ORDER BY ts ASC, id ASC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("events.TicksSince: %w", err)
	}
	defer rows.Close()
	var out []SessionTick
	for rows.Next() {
		var tsStr string
		var session sql.NullString
		if err := rows.Scan(&tsStr, &session); err != nil {
			return nil, fmt.Errorf("events.TicksSince scan: %w", err)
		}
		ts, err := core.ParseTime(tsStr)
		if err != nil {
			return nil, fmt.Errorf("events.TicksSince time: %w", err)
		}
		out = append(out, SessionTick{TS: ts, SessionID: session.String})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("events.TicksSince: %w", err)
	}
	return out, nil
}

// RecentExcluding returns the most recent events, newest first, omitting the
// given kinds -- the overview's business-level feed, which hides transport-level
// tool.call / hook.prompt noise -- and always the rows about what waits on the
// owner (needKinds). A non-positive limit defaults to 50.
func (r *Recorder) RecentExcluding(ctx context.Context, limit int, exclude ...core.EventKind) ([]core.Event, error) {
	if limit <= 0 {
		limit = 50
	}
	ph, args := kindArgs(slices.Concat(exclude, needKinds))
	q := `SELECT id, ts, kind, session_id, project_slug, item_id, payload FROM events
	      WHERE kind NOT IN (` + ph + `) ORDER BY ts DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.rdb().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("events.RecentExcluding: %w", err)
	}
	return scanEvents(rows)
}

// pruneBatch is how many events a prune deletes at a time. A busy install
// has thousands due each hour, and one statement for them all kept the store's
// one writer connection for seconds: longer than a hook waits for its answer.
// Between batches, whoever waits for the connection goes first.
const pruneBatch = 200

// PruneKinds deletes events of the given kinds recorded strictly before cutoff,
// returning the number removed. It is the retention path for transport-level
// Interactions events (tool.call, hook.prompt); domain events are never passed
// in. An empty kinds slice or zero cutoff deletes nothing.
func (r *Recorder) PruneKinds(ctx context.Context, kinds []core.EventKind, before time.Time) (int64, error) {
	ph, args := kindArgs(kinds)
	if ph == "" || before.IsZero() {
		return 0, nil
	}
	args = append(args, core.FormatTime(before), pruneBatch)
	var total int64
	for {
		n, err := r.deleteEvents(ctx, `rowid IN (SELECT rowid FROM events WHERE kind IN (`+ph+`) AND ts < ? LIMIT ?)`, args...)
		if err != nil {
			return total, fmt.Errorf("events.PruneKinds: %w", err)
		}
		total += n
		if n < pruneBatch {
			return total, nil
		}
	}
}

// deleteEvents deletes the events where matches and returns how many.
func (r *Recorder) deleteEvents(ctx context.Context, where string, args ...any) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM events WHERE `+where, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected: %w", err)
	}
	return n, nil
}

// PruneLockRenewals deletes the repo lock events recorded strictly before cutoff
// that say only that a holder renewed its lease, and returns how many. Who took a
// lock, who waited and who let it go stays, as every domain event does; a lease
// that was renewed says nothing once it has ended, and there are three renewals
// to every hold. Finding them reads every lock event that stays, more of them each
// week, so that is not done on the writer's connection
// (store.LockRenewalsBefore).
func (r *Recorder) PruneLockRenewals(ctx context.Context, before time.Time) (int64, error) {
	if before.IsZero() {
		return 0, nil
	}
	due, err := store.LockRenewalsBefore(ctx, r.db, before)
	if err != nil {
		return 0, fmt.Errorf("events.PruneLockRenewals: %w", err)
	}
	var total int64
	for batch := range slices.Chunk(due, pruneBatch) {
		ids, err := json.Marshal(batch)
		if err != nil {
			return total, fmt.Errorf("events.PruneLockRenewals: %w", err)
		}
		n, err := r.deleteEvents(ctx, `id IN (SELECT value FROM json_each(?))`, string(ids))
		if err != nil {
			return total, fmt.Errorf("events.PruneLockRenewals: %w", err)
		}
		total += n
	}
	return total, nil
}

// scanEvents drains an events query into core.Event values.
func scanEvents(rows *sql.Rows) ([]core.Event, error) {
	defer func() { _ = rows.Close() }()
	var out []core.Event
	for rows.Next() {
		var (
			e                 core.Event
			ts, kind, payload string
		)
		if err := rows.Scan(&e.ID, &ts, &kind, &e.SessionID, &e.ProjectSlug, &e.ItemID, &payload); err != nil {
			return nil, fmt.Errorf("events: scan: %w", err)
		}
		t, err := core.ParseTime(ts)
		if err != nil {
			return nil, fmt.Errorf("events: parse ts: %w", err)
		}
		e.TS = t
		e.Kind = core.EventKind(kind)
		if payload != "" && payload != "{}" {
			if err := json.Unmarshal([]byte(payload), &e.Payload); err != nil {
				return nil, fmt.Errorf("events: unmarshal payload: %w", err)
			}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("events: rows: %w", err)
	}
	return out, nil
}
