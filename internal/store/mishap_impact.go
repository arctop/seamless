package store

// Mishap impact (migration 072): what each agent-reported mishap actually
// cost, as an agent rated it after reading the report (the seam-mishaps
// skill), the analyses those agents wrote over the ratings, and the owner's
// decisions on the actions an analysis suggested. The agent.mishap event is
// never rewritten: a rating sits beside it, keyed by the event's id, and the
// listing reads the two together (mishapFrom).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// EventMishapsRated is recorded when an agent rates mishap reports (payload:
// rated, the reports newly rated; rerated, the ratings it replaced; model).
// EventMishapsAnalyzed is recorded when an agent saves an analysis (payload:
// analysis, its id; reports, the reports in its window; model). Both name
// the rating session as the event's session when the rater named one.
const (
	EventMishapsRated    core.EventKind = "mishaps.rated"
	EventMishapsAnalyzed core.EventKind = "mishaps.analyzed"
)

// ErrMishapNotFound is a rating or a decision naming a report, an analysis or
// an action that does not exist (or that the handle it was read through does
// not show).
var ErrMishapNotFound = errors.New("not found")

// MishapRating is one report's impact as an agent judged it.
type MishapRating struct {
	EventID string
	// Project and SessionID are the report's, copied from its event.
	Project   string
	SessionID string
	Impact    core.MishapImpact
	// Why is the rater's one line on the impact it chose.
	Why string
	// Cause is the recurring cause the rater grouped the report under, a
	// slug an analysis explains; "" for none.
	Cause string
	// SuggestedType is the type the rater suggests for a report that named
	// none or named other; "" for none. A suggestion only: the report keeps
	// the type it was recorded with.
	SuggestedType core.MishapType
	// RatedBy is the rating session's id ("" when the rater named none), and
	// Model the model it ran on as the rater named it.
	RatedBy string
	Model   string
	RatedAt time.Time
}

// ratingColumns are the rating's columns as a listing selects them beside
// its event, NULL while the report is unrated.
const ratingColumns = `r.event_id, r.impact, r.why, r.cause, r.suggested_type, r.rated_by, r.model, r.rated_at`

// ratingCols scans ratingColumns.
type ratingCols struct {
	eventID, impact, why, cause, typ, by, model, at sql.NullString
}

func (c *ratingCols) dest() []any {
	return []any{&c.eventID, &c.impact, &c.why, &c.cause, &c.typ, &c.by, &c.model, &c.at}
}

// rating is the scanned rating, nil for an unrated report. A stored time that
// does not read is an error naming the report, never a zero time.
func (c *ratingCols) rating(eventID, project, session string) (*MishapRating, error) {
	if !c.eventID.Valid {
		return nil, nil
	}
	at, err := core.ParseTime(c.at.String)
	if err != nil {
		return nil, fmt.Errorf("rating of %s: %w", eventID, err)
	}
	r := &MishapRating{
		EventID: eventID, Project: project, SessionID: session, Impact: core.MishapImpact(c.impact.String),
		Why: c.why.String, Cause: c.cause.String, RatedBy: c.by.String, Model: c.model.String, RatedAt: at,
	}
	if t := core.MishapType(c.typ.String); t.Valid() {
		r.SuggestedType = t
	}
	return r, nil
}

// MishapRatingInput is one rating as a rater sends it.
type MishapRatingInput struct {
	EventID       string
	Impact        core.MishapImpact
	Why           string
	Cause         string
	SuggestedType core.MishapType
}

// The rating limits: a why is one line, a cause a slug.
const (
	MishapWhyMax   = 300
	MishapCauseMax = 64
)

// ValidMishapCause reports whether s is a cause key: lowercase letters,
// digits and single hyphens, starting with a letter, at most MishapCauseMax
// bytes. An action's key is written the same way.
func ValidMishapCause(s string) bool {
	if s == "" || len(s) > MishapCauseMax || s[0] < 'a' || s[0] > 'z' || strings.HasSuffix(s, "-") || strings.Contains(s, "--") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// Check reports what is wrong with the input, "" when nothing is.
func (in MishapRatingInput) Check() string {
	switch {
	case strings.TrimSpace(in.EventID) == "":
		return "id is required: the report's id, as seam mishaps pending lists it"
	case !in.Impact.Valid():
		return fmt.Sprintf("impact %q is not a level: valid values are %s", in.Impact, joinImpacts())
	case strings.TrimSpace(in.Why) == "":
		return "why is required: one line on why the report cost what its impact says"
	case len(in.Why) > MishapWhyMax:
		return fmt.Sprintf("why is %d bytes: at most %d, one line", len(in.Why), MishapWhyMax)
	case strings.ContainsAny(in.Why, "\r\n"):
		return "why must be one line"
	case in.Cause != "" && !ValidMishapCause(in.Cause):
		return fmt.Sprintf("cause %q is not a cause key: lowercase letters, digits and single hyphens, starting with a letter, at most %d bytes", in.Cause, MishapCauseMax)
	case in.SuggestedType != "" && (!in.SuggestedType.Valid() || in.SuggestedType == core.MishapOther):
		return fmt.Sprintf("suggestedType %q is not a type to suggest: valid values are %s", in.SuggestedType, joinSuggestable())
	}
	return ""
}

func joinImpacts() string {
	out := make([]string, 0, len(core.MishapImpacts))
	for _, i := range core.MishapImpacts {
		out = append(out, string(i))
	}
	return strings.Join(out, ", ")
}

func joinSuggestable() string {
	var out []string
	for _, t := range core.MishapTypes {
		if t != core.MishapOther {
			out = append(out, string(t))
		}
	}
	return strings.Join(out, ", ")
}

// MishapRateResult is what RateMishaps did: the reports newly rated and the
// ratings it replaced.
type MishapRateResult struct {
	Rated, Rerated int
}

// RateMishaps writes ratings, in one transaction: every input must name an
// agent.mishap event that reads through view (the request's handle, so a
// report in a locked project cannot be rated through a handle that hides
// it), or nothing is written. A report rated before is rated again: its row
// is replaced. by and model name the rating session and its model ("" when
// the rater named none); now stamps every row.
func RateMishaps(ctx context.Context, view, db *sql.DB, ins []MishapRatingInput, by, model string, now time.Time) (MishapRateResult, error) {
	var res MishapRateResult
	type target struct{ project, session string }
	targets := make(map[string]target, len(ins))
	for _, in := range ins {
		var t target
		err := view.QueryRowContext(ctx, `SELECT project_slug, session_id FROM events WHERE id = ? AND kind = ?`,
			in.EventID, string(core.EventAgentMishap)).Scan(&t.project, &t.session)
		if errors.Is(err, sql.ErrNoRows) {
			return res, fmt.Errorf("store.RateMishaps: report %s: %w", in.EventID, ErrMishapNotFound)
		}
		if err != nil {
			return res, fmt.Errorf("store.RateMishaps: report %s: %w", in.EventID, err)
		}
		targets[in.EventID] = t
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return res, fmt.Errorf("store.RateMishaps: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stamp := core.FormatTime(now)
	for _, in := range ins {
		var had int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM mishap_ratings WHERE event_id = ?`, in.EventID).Scan(&had); err != nil {
			return res, fmt.Errorf("store.RateMishaps: %w", err)
		}
		t := targets[in.EventID]
		if _, err := tx.ExecContext(ctx, `INSERT INTO mishap_ratings
			(event_id, project_slug, session_id, impact, why, cause, suggested_type, rated_by, model, rated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(event_id) DO UPDATE SET impact = excluded.impact, why = excluded.why, cause = excluded.cause,
				suggested_type = excluded.suggested_type, rated_by = excluded.rated_by, model = excluded.model,
				rated_at = excluded.rated_at`,
			in.EventID, t.project, t.session, string(in.Impact), strings.TrimSpace(in.Why), in.Cause,
			string(in.SuggestedType), by, model, stamp); err != nil {
			return res, fmt.Errorf("store.RateMishaps: report %s: %w", in.EventID, err)
		}
		if had > 0 {
			res.Rerated++
		} else {
			res.Rated++
		}
	}
	if err := tx.Commit(); err != nil {
		return res, fmt.Errorf("store.RateMishaps: commit: %w", err)
	}
	return res, nil
}

// CountMishapImpacts counts the reports of f's scope and window by impact,
// the kind filters aside, as CountMishapTypes counts them by type: "" counts
// the reports no agent has rated.
func CountMishapImpacts(ctx context.Context, db *sql.DB, f MishapFilter) (map[core.MishapImpact]int, error) {
	where, args, err := mishapWhere(f, false)
	if err != nil {
		return nil, fmt.Errorf("store.CountMishapImpacts: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT COALESCE(r.impact, '') AS i, COUNT(*)`+mishapFrom+
		`WHERE `+where+` GROUP BY i`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.CountMishapImpacts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[core.MishapImpact]int{}
	for rows.Next() {
		var (
			i string
			n int
		)
		if err := rows.Scan(&i, &n); err != nil {
			return nil, fmt.Errorf("store.CountMishapImpacts: scan: %w", err)
		}
		imp := core.MishapImpact(i)
		if !imp.Valid() {
			imp = ""
		}
		out[imp] += n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.CountMishapImpacts: %w", err)
	}
	return out, nil
}

// CountMishapsSelected counts the reports f selects, f.Limit and f.Offset aside: the
// size of the list a page of ListMishaps comes from.
func CountMishapsSelected(ctx context.Context, db *sql.DB, f MishapFilter) (int, error) {
	where, args, err := mishapWhere(f, true)
	if err != nil {
		return 0, fmt.Errorf("store.CountMishapsSelected: %w", err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*)`+mishapFrom+`WHERE `+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountMishapsSelected: %w", err)
	}
	return n, nil
}

// MishapsByIDs returns the agent.mishap events among ids that read through
// db, each with its rating, newest first; an id the handle does not show is
// simply absent.
func MishapsByIDs(ctx context.Context, db *sql.DB, ids []string) ([]MishapReport, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := []any{string(core.EventAgentMishap)}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := db.QueryContext(ctx, `SELECT e.id, e.ts, e.session_id, e.project_slug, e.payload, `+ratingColumns+
		mishapFrom+`WHERE e.kind = ? AND e.id IN (`+placeholders(len(ids))+`) ORDER BY e.ts DESC, e.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.MishapsByIDs: %w", err)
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
			return nil, fmt.Errorf("store.MishapsByIDs: scan: %w", err)
		}
		if r.At, err = core.ParseTime(ts); err != nil {
			return nil, fmt.Errorf("store.MishapsByIDs: event %s: %w", r.ID, err)
		}
		decodeMishap(payload, &r)
		if r.Rating, err = rc.rating(r.ID, r.Project, r.SessionID); err != nil {
			return nil, fmt.Errorf("store.MishapsByIDs: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.MishapsByIDs: %w", err)
	}
	return out, nil
}

// MishapCauseCount is one cause's reports, as a rater named it.
type MishapCauseCount struct {
	Cause string
	Count int
	Last  time.Time
}

// ListMishapCauses counts the rated reports of f's scope and window by the
// cause they were grouped under, most first, the kind filters aside: the
// causes a rater can reuse rather than coin again.
func ListMishapCauses(ctx context.Context, db *sql.DB, f MishapFilter, limit int) ([]MishapCauseCount, error) {
	where, args, err := mishapWhere(f, false)
	if err != nil {
		return nil, fmt.Errorf("store.ListMishapCauses: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT r.cause, COUNT(*), MAX(e.ts)`+mishapFrom+
		`WHERE `+where+` AND r.cause <> '' GROUP BY r.cause ORDER BY COUNT(*) DESC, r.cause ASC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("store.ListMishapCauses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []MishapCauseCount
	for rows.Next() {
		var (
			c    MishapCauseCount
			last string
		)
		if err := rows.Scan(&c.Cause, &c.Count, &last); err != nil {
			return nil, fmt.Errorf("store.ListMishapCauses: scan: %w", err)
		}
		if c.Last, err = core.ParseTime(last); err != nil {
			return nil, fmt.Errorf("store.ListMishapCauses: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ListMishapCauses: %w", err)
	}
	return out, nil
}

// MishapAnalysis is one saved analysis. Payload is the JSON document as the
// console renders it (the agent's words and the server's counts); Since is
// zero for an analysis over all time.
type MishapAnalysis struct {
	ID        string
	CreatedAt time.Time
	SessionID string
	Model     string
	Since     time.Time
	Until     time.Time
	Payload   json.RawMessage
}

// SaveMishapAnalysis stores a. Its payload must be valid JSON.
func SaveMishapAnalysis(ctx context.Context, db *sql.DB, a MishapAnalysis) error {
	if !json.Valid(a.Payload) {
		return errors.New("store.SaveMishapAnalysis: payload is not JSON")
	}
	since := ""
	if !a.Since.IsZero() {
		since = core.FormatTime(a.Since)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO mishap_analyses (id, created_at, session_id, model, since, until, payload)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, a.ID, core.FormatTime(a.CreatedAt), a.SessionID, a.Model, since,
		core.FormatTime(a.Until), string(a.Payload)); err != nil {
		return fmt.Errorf("store.SaveMishapAnalysis: %w", err)
	}
	return nil
}

// ListMishapAnalyses returns the newest analyses, newest first, at most limit.
func ListMishapAnalyses(ctx context.Context, db *sql.DB, limit int) ([]MishapAnalysis, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, created_at, session_id, model, since, until, payload
		FROM mishap_analyses ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store.ListMishapAnalyses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []MishapAnalysis
	for rows.Next() {
		a, err := scanMishapAnalysis(rows)
		if err != nil {
			return nil, fmt.Errorf("store.ListMishapAnalyses: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ListMishapAnalyses: %w", err)
	}
	return out, nil
}

// MishapAnalysisByID returns one analysis, ErrMishapNotFound when the handle
// shows none by that id.
func MishapAnalysisByID(ctx context.Context, db *sql.DB, id string) (MishapAnalysis, error) {
	row := db.QueryRowContext(ctx, `SELECT id, created_at, session_id, model, since, until, payload
		FROM mishap_analyses WHERE id = ?`, id)
	a, err := scanMishapAnalysis(row)
	if errors.Is(err, sql.ErrNoRows) {
		return MishapAnalysis{}, fmt.Errorf("store.MishapAnalysisByID: %s: %w", id, ErrMishapNotFound)
	}
	if err != nil {
		return MishapAnalysis{}, fmt.Errorf("store.MishapAnalysisByID: %w", err)
	}
	return a, nil
}

func scanMishapAnalysis(row rowScanner) (MishapAnalysis, error) {
	var (
		a                          MishapAnalysis
		created, since, until, raw string
	)
	if err := row.Scan(&a.ID, &created, &a.SessionID, &a.Model, &since, &until, &raw); err != nil {
		return a, err
	}
	var err error
	if a.CreatedAt, err = core.ParseTime(created); err != nil {
		return a, fmt.Errorf("analysis %s: %w", a.ID, err)
	}
	if since != "" {
		if a.Since, err = core.ParseTime(since); err != nil {
			return a, fmt.Errorf("analysis %s: %w", a.ID, err)
		}
	}
	if a.Until, err = core.ParseTime(until); err != nil {
		return a, fmt.Errorf("analysis %s: %w", a.ID, err)
	}
	a.Payload = json.RawMessage(raw)
	return a, nil
}

// The decisions on a suggested action. An action with no decision is open.
const (
	MishapActionOpen      = "open"
	MishapActionDone      = "done"
	MishapActionDismissed = "dismissed"
)

// MishapActionStates are the values a decision takes, open included (which
// removes the decision).
var MishapActionStates = []string{MishapActionOpen, MishapActionDone, MishapActionDismissed}

// MishapActionDecision is the owner's decision on one action.
type MishapActionDecision struct {
	Key        string
	State      string
	AnalysisID string
	ChangedAt  time.Time
}

// SetMishapAction records the decision on the action key, made from the
// analysis analysisID: done or dismissed, or open, which removes it. The
// analysis must read through view.
func SetMishapAction(ctx context.Context, view, db *sql.DB, key, state, analysisID string, now time.Time) error {
	if !ValidMishapCause(key) {
		return fmt.Errorf("store.SetMishapAction: key %q: %w", key, ErrMishapNotFound)
	}
	if _, err := MishapAnalysisByID(ctx, view, analysisID); err != nil {
		return fmt.Errorf("store.SetMishapAction: %w", err)
	}
	switch state {
	case MishapActionOpen:
		if _, err := db.ExecContext(ctx, `DELETE FROM mishap_actions WHERE key = ?`, key); err != nil {
			return fmt.Errorf("store.SetMishapAction: %w", err)
		}
		return nil
	case MishapActionDone, MishapActionDismissed:
	default:
		return fmt.Errorf("store.SetMishapAction: invalid state %q: valid values are %s", state, strings.Join(MishapActionStates, ", "))
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO mishap_actions (key, state, analysis_id, changed_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET state = excluded.state, analysis_id = excluded.analysis_id, changed_at = excluded.changed_at`,
		key, state, analysisID, core.FormatTime(now)); err != nil {
		return fmt.Errorf("store.SetMishapAction: %w", err)
	}
	return nil
}

// MishapActionDecisions returns every decision, by action key.
func MishapActionDecisions(ctx context.Context, db *sql.DB) (map[string]MishapActionDecision, error) {
	rows, err := db.QueryContext(ctx, `SELECT key, state, analysis_id, changed_at FROM mishap_actions`)
	if err != nil {
		return nil, fmt.Errorf("store.MishapActionDecisions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]MishapActionDecision{}
	for rows.Next() {
		var (
			d  MishapActionDecision
			at string
		)
		if err := rows.Scan(&d.Key, &d.State, &d.AnalysisID, &at); err != nil {
			return nil, fmt.Errorf("store.MishapActionDecisions: scan: %w", err)
		}
		if d.ChangedAt, err = core.ParseTime(at); err != nil {
			return nil, fmt.Errorf("store.MishapActionDecisions: %s: %w", d.Key, err)
		}
		out[d.Key] = d
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.MishapActionDecisions: %w", err)
	}
	return out, nil
}
