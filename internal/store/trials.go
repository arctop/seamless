package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
)

const (
	// DefaultTrialQueryLimit is used when TrialFilter.Limit is left at zero.
	DefaultTrialQueryLimit = 20
	// MaxTrialQueryLimit bounds the result slice. The console's largest reader
	// asks for 200 rows.
	MaxTrialQueryLimit = 200
)

// ErrInvalidTrialQueryLimit marks a TrialFilter limit outside the store API.
var ErrInvalidTrialQueryLimit = errors.New("invalid trial query limit")

// trialCols is the SELECT list for the trials table, matching scanTrial.
const trialCols = `id, lab, title, changes, expected, actual, outcome, metrics,
	session_id, project_slug, favorite, created_at, account, goal`

// TrialFilter parameterizes QueryTrials. Empty string fields are not filtered;
// MetricsEquals matches trials whose metrics contain each given key with an
// equal value (compared after JSON normalization). A zero Limit uses
// DefaultTrialQueryLimit; negative or oversized values are rejected.
type TrialFilter struct {
	Lab       string
	Outcome   string
	Project   string
	SessionID string
	// Projects, when not nil, narrows to the trials of these projects ("" is
	// the global scope): the ones a caller may read, judged before the query,
	// so that its limit and its counts are of what the caller can see. An
	// empty list matches nothing.
	Projects      []string
	MetricsEquals map[string]any
	Limit         int
}

// CreateTrial inserts a trial row. The caller mints the ULID id and timestamp.
// The trial's account is the restricted account the request in ctx speaks for
// (access.AccountOf) unless the caller set one.
func CreateTrial(ctx context.Context, db *sql.DB, tr core.Trial) error {
	if tr.Account == "" {
		tr.Account = access.AccountOf(ctx)
	}
	metrics, err := marshalMetrics(tr.Metrics)
	if err != nil {
		return fmt.Errorf("store.CreateTrial: %w", err)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO trials (id, lab, title, changes, expected, actual, outcome,
		                    metrics, session_id, project_slug, created_at, account, goal)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tr.ID, tr.Lab, tr.Title, tr.Changes, tr.Expected, tr.Actual, string(tr.Outcome),
		metrics, tr.SessionID, tr.ProjectSlug, core.FormatTime(tr.CreatedAt), tr.Account, tr.Goal)
	if err != nil {
		return fmt.Errorf("store.CreateTrial: %w", err)
	}
	if err := IndexTrialFTS(ctx, db, tr); err != nil {
		return fmt.Errorf("store.CreateTrial: %w", err)
	}
	return nil
}

// QueryTrials returns trials matching the filter, newest first, up to its
// limit.
func QueryTrials(ctx context.Context, db *sql.DB, f TrialFilter) ([]core.Trial, error) {
	trials, _, err := QueryTrialsCounted(ctx, db, f)
	return trials, err
}

// QueryTrialsCounted is QueryTrials plus how many trials match in all, so that
// a caller can say its list is cut. Every filter reaches every trial: the
// metrics filter is applied in Go (labs are small, and this matches the
// DB-first metrics design without a JSON1 dependency), to the metrics alone,
// and only the matches it returns are read whole.
func QueryTrialsCounted(ctx context.Context, db *sql.DB, f TrialFilter) ([]core.Trial, int, error) {
	limit := f.Limit
	if limit == 0 {
		limit = DefaultTrialQueryLimit
	}
	if limit < 1 || limit > MaxTrialQueryLimit {
		return nil, 0, fmt.Errorf("store.QueryTrials: %w: got %d, want 1-%d (or 0 for the default)",
			ErrInvalidTrialQueryLimit, f.Limit, MaxTrialQueryLimit)
	}
	if len(f.MetricsEquals) > 0 {
		return trialsByMetrics(ctx, db, f, limit)
	}
	where, args := trialWhere(f)
	rows, err := db.QueryContext(ctx, `SELECT `+trialCols+` FROM trials`+where+`
		ORDER BY created_at DESC, id DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("store.QueryTrials: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]core.Trial, 0, limit)
	for rows.Next() {
		tr, err := scanTrial(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("store.QueryTrials: %w", err)
		}
		out = append(out, tr)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store.QueryTrials: %w", err)
	}
	if len(out) < limit {
		return out, len(out), nil
	}
	// The connection is one, so the rows are given back before the count.
	if err := rows.Close(); err != nil {
		return nil, 0, fmt.Errorf("store.QueryTrials: %w", err)
	}
	total, err := CountTrials(ctx, db, f)
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// trialsByMetrics is QueryTrialsCounted under a metrics filter: every matching
// trial is counted, and the newest limit of them are read whole.
func trialsByMetrics(ctx context.Context, db *sql.DB, f TrialFilter, limit int) ([]core.Trial, int, error) {
	where, args := trialWhere(f)
	ids, total := make([]string, 0, limit), 0
	err := eachRow(ctx, db, `SELECT id, metrics FROM trials`+where+` AND metrics NOT IN ('', '{}')
		ORDER BY created_at DESC, id DESC`, args, func(rows *sql.Rows) error {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		var metrics map[string]any
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
			return fmt.Errorf("metrics of trial %s: %w", id, err)
		}
		if !metricsMatch(metrics, f.MetricsEquals) {
			return nil
		}
		total++
		if len(ids) < limit {
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		return nil, 0, fmt.Errorf("store.QueryTrials: %w", err)
	}
	byID, err := TrialsByIDs(ctx, db, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]core.Trial, 0, len(ids))
	for _, id := range ids {
		if tr, ok := byID[id]; ok {
			out = append(out, tr)
		}
	}
	return out, total, nil
}

// TrialProjects lists the distinct projects ("" is the global scope) of the
// trials matching f's lab, outcome, project and session: what a caller's reach
// is judged over before it reads them.
func TrialProjects(ctx context.Context, db *sql.DB, f TrialFilter) ([]string, error) {
	where, args := trialWhere(f)
	var out []string
	err := eachRow(ctx, db, `SELECT DISTINCT project_slug FROM trials`+where+` ORDER BY project_slug`, args,
		func(rows *sql.Rows) error {
			var slug string
			if err := rows.Scan(&slug); err != nil {
				return err
			}
			out = append(out, slug)
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store.TrialProjects: %w", err)
	}
	return out, nil
}

// CountTrialOutcomes tallies the trials matching f by outcome, "" for those
// recorded with none. Like CountTrials it applies no metrics filter.
func CountTrialOutcomes(ctx context.Context, db *sql.DB, f TrialFilter) (map[string]int, error) {
	if len(f.MetricsEquals) > 0 {
		return nil, errors.New("store.CountTrialOutcomes: a metrics filter is applied in Go, by QueryTrials only")
	}
	where, args := trialWhere(f)
	out := map[string]int{}
	err := eachRow(ctx, db, `SELECT outcome, COUNT(*) FROM trials`+where+` GROUP BY outcome`, args,
		func(rows *sql.Rows) error {
			var outcome string
			var n int
			if err := rows.Scan(&outcome, &n); err != nil {
				return err
			}
			out[outcome] = n
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store.CountTrialOutcomes: %w", err)
	}
	return out, nil
}

// trialWhere is the SQL filter of f's lab, outcome, project and session (the
// metrics filter runs in Go), shared by QueryTrials and CountTrials.
func trialWhere(f TrialFilter) (string, []any) {
	where := ` WHERE 1=1`
	var args []any
	if f.Lab != "" {
		where += ` AND lab = ?`
		args = append(args, f.Lab)
	}
	if f.Outcome != "" {
		where += ` AND outcome = ?`
		args = append(args, f.Outcome)
	}
	if f.Project != "" {
		where += ` AND project_slug = ?`
		args = append(args, f.Project)
	}
	if f.SessionID != "" {
		where += ` AND session_id = ?`
		args = append(args, f.SessionID)
	}
	inProjects, more := trialProjectsIn(f.Projects)
	return where + inProjects, append(args, more...)
}

// trialProjectsIn narrows a trials query to projects: nothing for nil, and no
// row at all for an empty list.
func trialProjectsIn(projects []string) (string, []any) {
	switch {
	case projects == nil:
		return "", nil
	case len(projects) == 0:
		return ` AND 0`, nil
	default:
		return ` AND project_slug IN (` + placeholders(len(projects)) + `)`, anySlice(projects)
	}
}

// CountTrials counts the trials matching f's lab, outcome, project and
// session, with no limit: what a capped QueryTrials list is a part of. It
// refuses a metrics filter, which only QueryTrials applies.
func CountTrials(ctx context.Context, db *sql.DB, f TrialFilter) (int, error) {
	if len(f.MetricsEquals) > 0 {
		return 0, errors.New("store.CountTrials: a metrics filter is applied in Go, by QueryTrials only")
	}
	where, args := trialWhere(f)
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM trials`+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountTrials: %w", err)
	}
	return n, nil
}

// TrialByID loads one trial. found=false means no such trial.
func TrialByID(ctx context.Context, db *sql.DB, id string) (core.Trial, bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+trialCols+` FROM trials WHERE id = ?`, id)
	if err != nil {
		return core.Trial{}, false, fmt.Errorf("store.TrialByID: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return core.Trial{}, false, fmt.Errorf("store.TrialByID: %w", err)
		}
		return core.Trial{}, false, nil
	}
	tr, err := scanTrial(rows)
	if err != nil {
		return core.Trial{}, false, fmt.Errorf("store.TrialByID: %w", err)
	}
	return tr, true, rows.Err()
}

// LabSummary aggregates one lab's trials for the console: outcome tallies over
// the conventional values (anything else -- including an empty outcome -- lands
// in Other), the distinct projects and sessions its trials touched, and the
// first/last trial stamps. A lab exists only as the label its trials carry, so
// this is the lab's whole identity.
type LabSummary struct {
	Lab          string    `json:"lab"`
	Trials       int       `json:"trials"`
	Pass         int       `json:"pass"`
	Fail         int       `json:"fail"`
	Partial      int       `json:"partial"`
	Inconclusive int       `json:"inconclusive"`
	Other        int       `json:"other"`
	Projects     []string  `json:"projects"` // distinct project slugs ("" = global), sorted
	Sessions     int       `json:"sessions"` // distinct recording sessions
	FirstAt      time.Time `json:"firstAt"`
	LastAt       time.Time `json:"lastAt"`
	// Goal is what the lab is investigating, "" when none of its trials says.
	Goal string `json:"goal,omitempty"`
}

// ListLabs returns every lab with its aggregate summary, most recently active
// first (ties broken by name). Labs are few -- one per line of investigation --
// so this is a single GROUP BY over trials with no pagination.
func ListLabs(ctx context.Context, db *sql.DB) ([]LabSummary, error) {
	return ListLabsIn(ctx, db, nil)
}

// ListLabsIn is ListLabs over the trials of projects alone (nil is every
// project, an empty list none): a lab spans projects, and a caller that may
// not read them all sees the lab its own reach draws.
func ListLabsIn(ctx context.Context, db *sql.DB, projects []string) ([]LabSummary, error) {
	goals, err := LabGoals(ctx, db, projects)
	if err != nil {
		return nil, err
	}
	in, args := trialProjectsIn(projects)
	rows, err := db.QueryContext(ctx, `
		SELECT lab, COUNT(*),
			SUM(CASE WHEN outcome = 'pass' THEN 1 ELSE 0 END),
			SUM(CASE WHEN outcome = 'fail' THEN 1 ELSE 0 END),
			SUM(CASE WHEN outcome = 'partial' THEN 1 ELSE 0 END),
			SUM(CASE WHEN outcome = 'inconclusive' THEN 1 ELSE 0 END),
			COUNT(DISTINCT CASE WHEN session_id <> '' THEN session_id END),
			GROUP_CONCAT(DISTINCT project_slug),
			MIN(created_at), MAX(created_at)
		FROM trials WHERE 1=1`+in+` GROUP BY lab
		ORDER BY MAX(created_at) DESC, lab ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.ListLabs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []LabSummary
	for rows.Next() {
		var (
			l               LabSummary
			projects        sql.NullString
			firstAt, lastAt string
		)
		if err := rows.Scan(&l.Lab, &l.Trials, &l.Pass, &l.Fail, &l.Partial,
			&l.Inconclusive, &l.Sessions, &projects, &firstAt, &lastAt); err != nil {
			return nil, fmt.Errorf("store.ListLabs: scan: %w", err)
		}
		l.Other = l.Trials - l.Pass - l.Fail - l.Partial - l.Inconclusive
		// GROUP_CONCAT joins with "," and slugs cannot contain one
		// (validate.Name); "" survives the split as the global scope.
		l.Projects = strings.Split(projects.String, ",")
		sort.Strings(l.Projects)
		if l.FirstAt, err = core.ParseTime(firstAt); err != nil {
			return nil, fmt.Errorf("store.ListLabs: first_at: %w", err)
		}
		if l.LastAt, err = core.ParseTime(lastAt); err != nil {
			return nil, fmt.Errorf("store.ListLabs: last_at: %w", err)
		}
		l.Goal = goals[l.Lab]
		out = append(out, l)
	}
	return out, rows.Err()
}

// LabGoals maps each lab to its goal, the newest one the trials of projects
// carry (nil is every project). A lab none of them names a goal for is absent.
func LabGoals(ctx context.Context, db *sql.DB, projects []string) (map[string]string, error) {
	in, args := trialProjectsIn(projects)
	out := map[string]string{}
	err := eachRow(ctx, db, `SELECT lab, goal FROM trials WHERE goal <> ''`+in+` ORDER BY created_at, id`, args,
		func(rows *sql.Rows) error {
			var lab, goal string
			if err := rows.Scan(&lab, &goal); err != nil {
				return err
			}
			out[lab] = goal // oldest first, so the newest stays
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("store.LabGoals: %w", err)
	}
	return out, nil
}

// metricsMatch reports whether metrics contains every key in want with an equal
// value. An empty want matches everything. Values are compared after JSON
// normalization so 497 (int literal) equals 497.0 (float).
func metricsMatch(metrics, want map[string]any) bool {
	for k, wv := range want {
		mv, ok := metrics[k]
		if !ok || !jsonEqual(mv, wv) {
			return false
		}
	}
	return true
}

// jsonEqual compares two decoded-JSON values by re-encoding, so numeric literals
// of different Go types (int vs float64) that render identically compare equal.
func jsonEqual(a, b any) bool {
	ba, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	if err1 != nil || err2 != nil {
		return reflect.DeepEqual(a, b)
	}
	return string(ba) == string(bb)
}

func scanTrial(rows *sql.Rows) (core.Trial, error) {
	var (
		tr      core.Trial
		outcome string
		metrics string
		created string
	)
	if err := rows.Scan(&tr.ID, &tr.Lab, &tr.Title, &tr.Changes, &tr.Expected,
		&tr.Actual, &outcome, &metrics, &tr.SessionID, &tr.ProjectSlug, &tr.Favorite, &created, &tr.Account, &tr.Goal); err != nil {
		return core.Trial{}, err
	}
	tr.Outcome = core.TrialOutcome(outcome)
	if metrics != "" && metrics != "{}" {
		if err := json.Unmarshal([]byte(metrics), &tr.Metrics); err != nil {
			return core.Trial{}, fmt.Errorf("metrics: %w", err)
		}
	}
	var err error
	if tr.CreatedAt, err = core.ParseTime(created); err != nil {
		return core.Trial{}, fmt.Errorf("created_at: %w", err)
	}
	return tr, nil
}

// marshalMetrics serializes a metrics map to a JSON object string ("{}" when
// empty), matching the trials.metrics column default.
func marshalMetrics(m map[string]any) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal metrics: %w", err)
	}
	return string(b), nil
}
