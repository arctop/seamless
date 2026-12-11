package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// mishapPayload is the slice of an agent.mishap event payload this package
// reads: the ids of memories the mishap's text named, matched once at
// ingestion (internal/mcp's session_end handler) and durable in the event log
// ever since -- nothing re-matches here.
type mishapPayload struct {
	ItemIDs []string `json:"item_ids"`
}

// RecentMishapItemIDs returns the ids of memories referenced by a project's
// agent.mishap events recorded within window of now, each mapped to the
// timestamp of its most recent referencing mishap. It feeds the briefing's
// mishap promotion -- an ordering signal like favorites -- and deliberately
// NOT the utility score: RebuildRetrievalStats keeps its query-gated classes
// (read/recall/prompt) per the closed-loop-utility-signal-contract. Mishaps
// whose payload names no memory contribute nothing; no references yields an
// empty map, not an error.
func RecentMishapItemIDs(ctx context.Context, db *sql.DB, project string, window time.Duration) (map[string]time.Time, error) {
	return recentMishapItemIDs(ctx, db, project, window, time.Now().UTC())
}

// recentMishapsSQL reads a project's mishaps in the window. The unary + keeps
// the planner off idx_events_project, which it otherwise picks with no
// statistics to go on: that walks every event of the project in the window
// (the briefings' payloads included, kilobytes each) to find the few mishaps,
// 30 ms to 1 s a briefing at 95,000 events. On idx_events_kind it reads the
// mishaps alone.
const recentMishapsSQL = `
		SELECT ts, payload FROM events
		WHERE kind = ? AND +project_slug = ? AND ts >= ?
		ORDER BY ts ASC, id ASC`

// recentMishapItemIDs is RecentMishapItemIDs with an injectable clock, so tests
// pin the window edge instead of sleeping. The cutoff comparison is a string
// >= on the fixed-width core.TimeFormat, which matches chronological order.
func recentMishapItemIDs(ctx context.Context, db *sql.DB, project string, window time.Duration, now time.Time) (map[string]time.Time, error) {
	rows, err := readHandle(db).QueryContext(ctx, recentMishapsSQL,
		string(core.EventAgentMishap), project, core.FormatTime(now.Add(-window)))
	if err != nil {
		return nil, fmt.Errorf("store.RecentMishapItemIDs: query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]time.Time{}
	for rows.Next() {
		var tsStr, payload string
		if err := rows.Scan(&tsStr, &payload); err != nil {
			return nil, fmt.Errorf("store.RecentMishapItemIDs: scan: %w", err)
		}
		if payload == "" || payload == "{}" {
			continue
		}
		var p mishapPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			// Best-effort, the injectedItemIDs precedent: one unreadable payload
			// drops that event's linkage, never the whole query.
			continue
		}
		if len(p.ItemIDs) == 0 {
			continue
		}
		ts, err := core.ParseTime(tsStr)
		if err != nil {
			return nil, fmt.Errorf("store.RecentMishapItemIDs: parse ts: %w", err)
		}
		// Rows arrive oldest-first, so the last write per id is its most recent.
		for _, id := range p.ItemIDs {
			if id != "" {
				out[id] = ts
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.RecentMishapItemIDs: rows: %w", err)
	}
	return out, nil
}

// mishapListLimit is ListMishaps' default cap.
const mishapListLimit = 200

// MishapFilter selects agent.mishap events for the mishap listing (the
// console's Mishaps screen and seam mishaps).
type MishapFilter struct {
	// Type keeps one kind of report: a core.MishapTypes slug, core.MishapUntyped
	// for the reports that name no type, or "" for every report.
	Type string
	// Project, with ByProject set, keeps one scope's reports: a project slug,
	// or "" for the global scope's.
	Project   string
	ByProject bool
	// Hazard keeps the reports of one hazard: a core.MishapHazards level (the
	// reports of the types it rates), core.MishapUnrated for the reports no
	// level rates (other and untyped), or "" for every report. With Type it
	// narrows Type's reports further.
	Hazard string
	// Impact keeps the reports of one impact: a core.MishapImpacts level (the
	// reports an agent rated so), core.MishapNotRated for the reports no agent
	// has rated, or "" for every report.
	Impact string
	// Cause keeps the reports a rating grouped under one recurring cause (a
	// slug), "" for every report.
	Cause string
	// Query keeps the reports whose text holds it, case-insensitively for
	// ASCII letters (LIKE); "" for every report.
	Query string
	// Since keeps the reports recorded at or after it; zero is all time.
	Since time.Time
	// Until keeps the reports recorded before it; zero is no upper bound. A
	// prior window's comparison is Since and Until together.
	Until time.Time
	// Limit caps the rows ListMishaps returns (default 200). The tally ignores it.
	Limit int
	// Offset skips that many of the rows f selects before ListMishaps returns
	// any: a page of the list. Zero is the first page.
	Offset int
}

// MishapReport is one agent.mishap event as the listing reads it.
type MishapReport struct {
	ID        string
	At        time.Time
	SessionID string
	Project   string
	// Type is the report's recorded type, "" for one that names none: every
	// report written before types existed. A payload type outside
	// core.MishapTypes reads as none too, here and in every filter.
	Type core.MishapType
	// Attribution is who the report is about, as its type prefix named it in
	// parentheses (a report relayed for a subagent), recorded beside the type
	// at ingestion; "" for none. It belongs to the prefix: a report read as
	// untyped reads none, its text keeping the parenthetical as written. No
	// report recorded before attributions existed carries one: nothing is
	// re-read from its text.
	Attribution string
	// Description is the report as the agent wrote it, type prefix and all.
	Description string
	// ItemIDs are the memories the report named, matched once at ingestion.
	ItemIDs []string
	// Rating is what an agent judged the report cost (mishap_impact.go), nil
	// while no agent has rated it.
	Rating *MishapRating
}

// MishapTally counts mishap reports for the listing's chips and its memories
// block.
type MishapTally struct {
	// ByType counts the reports of the filter's scope and window by type,
	// whatever its Type ("" counts the untyped ones), so every chip shows its
	// own number while one is selected.
	ByType map[core.MishapType]int
	// ByMemory counts, per memory id, the reports naming that memory among
	// those the filter selects, its Type included: which memories failed to
	// prevent the mishaps in view.
	ByMemory map[string]int
}

// mishapTypeSQL is a mishap event's recorded type in SQL: its payload's type,
// or the empty string for a payload with none or one that is not JSON.
const mishapTypeSQL = `COALESCE(CASE WHEN json_valid(e.payload) THEN json_extract(e.payload, '$.type') END, '')`

// mishapFrom is the FROM clause every listing and count reads: the mishap
// events (alias e) beside their ratings (alias r, NULL while unrated).
const mishapFrom = ` FROM events e LEFT JOIN mishap_ratings r ON r.event_id = e.id `

// mishapWhere builds the WHERE clause (without the keyword) and its arguments
// for f, over mishapFrom's aliases. withKind false leaves out every filter
// that narrows which reports of the scope and window are meant (Type, Hazard,
// Impact, Cause and Query), for the counts that cover them all.
func mishapWhere(f MishapFilter, withKind bool) (string, []any, error) {
	where := `e.kind = ?`
	args := []any{string(core.EventAgentMishap)}
	if f.ByProject {
		where += ` AND e.project_slug = ?`
		args = append(args, f.Project)
	}
	if !f.Since.IsZero() {
		where += ` AND e.ts >= ?`
		args = append(args, core.FormatTime(f.Since))
	}
	if !f.Until.IsZero() {
		where += ` AND e.ts < ?`
		args = append(args, core.FormatTime(f.Until))
	}
	if !withKind {
		return where, args, nil
	}
	switch imp := core.MishapImpact(f.Impact); {
	case f.Impact == "":
	case imp.Valid():
		where += ` AND r.impact = ?`
		args = append(args, string(imp))
	case f.Impact == core.MishapNotRated:
		where += ` AND r.event_id IS NULL`
	default:
		return "", nil, fmt.Errorf("invalid mishap impact %q", f.Impact)
	}
	if f.Cause != "" {
		where += ` AND r.cause = ?`
		args = append(args, f.Cause)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where += ` AND CASE WHEN json_valid(e.payload) THEN json_extract(e.payload, '$.description') END LIKE ? ESCAPE '\'`
		args = append(args, "%"+escapeLikePrefix(q)+"%")
	}
	if f.Type != "" {
		switch typ := core.MishapType(f.Type); {
		case typ.Valid():
			where += ` AND ` + mishapTypeSQL + ` = ?`
			args = append(args, string(typ))
		case f.Type == core.MishapUntyped:
			where, args = mishapTypeIn(where, args, false, core.MishapTypes)
		default:
			return "", nil, fmt.Errorf("invalid mishap type %q", f.Type)
		}
	}
	if f.Hazard != "" {
		switch h := core.MishapHazard(f.Hazard); {
		case h.Valid():
			where, args = mishapTypeIn(where, args, true, h.Types())
		case f.Hazard == core.MishapUnrated:
			var rated []core.MishapType
			for _, lvl := range core.MishapHazards {
				rated = append(rated, lvl.Types()...)
			}
			where, args = mishapTypeIn(where, args, false, rated)
		default:
			return "", nil, fmt.Errorf("invalid mishap hazard %q", f.Hazard)
		}
	}
	return where, args, nil
}

// mishapTypeIn adds to where a clause keeping the reports whose recorded type
// is one of types (in true) or none of them (in false). An empty list keeps
// nothing (in) or everything (not in), as SQL's IN () would.
func mishapTypeIn(where string, args []any, in bool, types []core.MishapType) (string, []any) {
	if len(types) == 0 {
		if in {
			return where + ` AND 0`, args
		}
		return where, args
	}
	op := ` NOT IN (`
	if in {
		op = ` IN (`
	}
	where += ` AND ` + mishapTypeSQL + op + placeholders(len(types)) + `)`
	for _, t := range types {
		args = append(args, string(t))
	}
	return where, args
}

// ListMishaps returns the agent.mishap events f selects, newest first (ties
// by id), at most f.Limit of them. It reads the handle it is given: on the
// console's filtered one a locked project's reports are simply absent. A
// payload that does not decode yields its row with no text, never a failed
// listing.
func ListMishaps(ctx context.Context, db *sql.DB, f MishapFilter) ([]MishapReport, error) {
	where, args, err := mishapWhere(f, true)
	if err != nil {
		return nil, fmt.Errorf("store.ListMishaps: %w", err)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = mishapListLimit
	}
	rows, err := db.QueryContext(ctx, `SELECT e.id, e.ts, e.session_id, e.project_slug, e.payload, `+ratingColumns+
		mishapFrom+`WHERE `+where+` ORDER BY e.ts DESC, e.id DESC LIMIT ? OFFSET ?`, append(args, limit, max(f.Offset, 0))...)
	if err != nil {
		return nil, fmt.Errorf("store.ListMishaps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []MishapReport
	for rows.Next() {
		var (
			r           MishapReport
			ts, payload string
			rc          ratingCols
		)
		if err := rows.Scan(append([]any{&r.ID, &ts, &r.SessionID, &r.Project, &payload}, rc.dest()...)...); err != nil {
			return nil, fmt.Errorf("store.ListMishaps: scan: %w", err)
		}
		if r.At, err = core.ParseTime(ts); err != nil {
			return nil, fmt.Errorf("store.ListMishaps: event %s: %w", r.ID, err)
		}
		decodeMishap(payload, &r)
		if r.Rating, err = rc.rating(r.ID, r.Project, r.SessionID); err != nil {
			return nil, fmt.Errorf("store.ListMishaps: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ListMishaps: %w", err)
	}
	return out, nil
}

// decodeMishap reads a mishap payload's type, attribution, description and
// memory ids into r. Each field is read on its own, so one of an unexpected
// shape costs only itself; a type outside the vocabulary reads as none, and
// so does the attribution its prefix carried.
func decodeMishap(payload string, r *MishapReport) {
	var p map[string]any
	if payload == "" || json.Unmarshal([]byte(payload), &p) != nil {
		return
	}
	typ, _ := p["type"].(string)
	if core.MishapType(typ).Valid() {
		r.Type = core.MishapType(typ)
		r.Attribution, _ = p["attribution"].(string)
	}
	r.Description, _ = p["description"].(string)
	if list, ok := p["item_ids"].([]any); ok {
		for _, v := range list {
			if id, ok := v.(string); ok && id != "" {
				r.ItemIDs = append(r.ItemIDs, id)
			}
		}
	}
}

// CountMishaps tallies the reports f selects: by type over its scope and
// window, and by the memories they named. Like ListMishaps, it reads the
// handle it is given.
func CountMishaps(ctx context.Context, db *sql.DB, f MishapFilter) (MishapTally, error) {
	byType, err := countMishapTypes(ctx, db, f)
	if err != nil {
		return MishapTally{}, fmt.Errorf("store.CountMishaps: %w", err)
	}
	byMemory, err := countMishapMemories(ctx, db, f)
	if err != nil {
		return MishapTally{}, fmt.Errorf("store.CountMishaps: %w", err)
	}
	return MishapTally{ByType: byType, ByMemory: byMemory}, nil
}

// CountMishapTypes counts the reports of f's scope and window by type, f.Type
// and f.Hazard aside ("" counts the untyped ones): MishapTally.ByType alone,
// for a window whose reports the page does not list (the prior window a
// comparison reads).
func CountMishapTypes(ctx context.Context, db *sql.DB, f MishapFilter) (map[core.MishapType]int, error) {
	out, err := countMishapTypes(ctx, db, f)
	if err != nil {
		return nil, fmt.Errorf("store.CountMishapTypes: %w", err)
	}
	return out, nil
}

// countMishapTypes counts f's scope and window by type, f.Type and f.Hazard aside.
func countMishapTypes(ctx context.Context, db *sql.DB, f MishapFilter) (map[core.MishapType]int, error) {
	where, args, err := mishapWhere(f, false)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT `+mishapTypeSQL+` AS t, COUNT(*)`+mishapFrom+
		`WHERE `+where+` GROUP BY t`, args...)
	if err != nil {
		return nil, fmt.Errorf("by type: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[core.MishapType]int{}
	for rows.Next() {
		var (
			t sql.NullString
			n int
		)
		if err := rows.Scan(&t, &n); err != nil {
			return nil, fmt.Errorf("by type: scan: %w", err)
		}
		typ := core.MishapType(t.String)
		if !typ.Valid() {
			typ = ""
		}
		out[typ] += n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("by type: %w", err)
	}
	return out, nil
}

// countMishapMemories counts, per memory id, the reports f selects that named
// it, reading item_ids only where it is a list, as ListMishaps does.
// COUNT(DISTINCT id): a report naming a memory twice names it once.
func countMishapMemories(ctx context.Context, db *sql.DB, f MishapFilter) (map[string]int, error) {
	where, args, err := mishapWhere(f, true)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT j.value, COUNT(DISTINCT e.id)`+mishapFrom+`,
		json_each(CASE WHEN json_valid(e.payload) AND json_type(e.payload, '$.item_ids') = 'array'
			THEN json_extract(e.payload, '$.item_ids') ELSE '[]' END) j
		WHERE `+where+` AND j.type = 'text' AND j.value != '' GROUP BY j.value`, args...)
	if err != nil {
		return nil, fmt.Errorf("by memory: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int{}
	for rows.Next() {
		var (
			id string
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return nil, fmt.Errorf("by memory: scan: %w", err)
		}
		out[id] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("by memory: %w", err)
	}
	return out, nil
}

// MishapStamp is one report as the charts read it: when, where, of what type
// ("" for none, as MishapReport.Type), and, once an agent rated it, its
// impact and the recurring cause it was grouped under ("" while unrated).
type MishapStamp struct {
	ID      string
	At      time.Time
	Project string
	Type    core.MishapType
	Impact  core.MishapImpact
	Cause   string
}

// ListMishapStamps returns every report f selects, oldest first (ties by id),
// f.Limit aside: the time, scope and type of each, which is all a chart over
// the reports needs. Like ListMishaps it reads the handle it is given.
func ListMishapStamps(ctx context.Context, db *sql.DB, f MishapFilter) ([]MishapStamp, error) {
	where, args, err := mishapWhere(f, true)
	if err != nil {
		return nil, fmt.Errorf("store.ListMishapStamps: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT e.id, e.ts, e.project_slug, `+mishapTypeSQL+`, COALESCE(r.impact, ''), COALESCE(r.cause, '')`+
		mishapFrom+`WHERE `+where+` ORDER BY e.ts ASC, e.id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.ListMishapStamps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []MishapStamp
	for rows.Next() {
		var (
			ts, impact string
			typ        sql.NullString
			st         MishapStamp
		)
		if err := rows.Scan(&st.ID, &ts, &st.Project, &typ, &impact, &st.Cause); err != nil {
			return nil, fmt.Errorf("store.ListMishapStamps: scan: %w", err)
		}
		if st.At, err = core.ParseTime(ts); err != nil {
			return nil, fmt.Errorf("store.ListMishapStamps: %w", err)
		}
		if t := core.MishapType(typ.String); t.Valid() {
			st.Type = t
		}
		if i := core.MishapImpact(impact); i.Valid() {
			st.Impact = i
		}
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ListMishapStamps: %w", err)
	}
	return out, nil
}

// FirstMishapAt returns when the oldest report of f's scope was recorded, f's
// window and kind filters aside, and false when the scope has none: the edge
// before which there is nothing to compare a window with.
func FirstMishapAt(ctx context.Context, db *sql.DB, f MishapFilter) (time.Time, bool, error) {
	where, args, err := mishapWhere(MishapFilter{Project: f.Project, ByProject: f.ByProject}, false)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store.FirstMishapAt: %w", err)
	}
	var ts sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT MIN(e.ts)`+mishapFrom+`WHERE `+where, args...).Scan(&ts); err != nil {
		return time.Time{}, false, fmt.Errorf("store.FirstMishapAt: %w", err)
	}
	if !ts.Valid || ts.String == "" {
		return time.Time{}, false, nil
	}
	at, err := core.ParseTime(ts.String)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store.FirstMishapAt: %w", err)
	}
	return at, true, nil
}
