package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/arctop/seamless/internal/core"
)

// The health ledger's readers (plan:console-next S6): the causes no pass of
// the gardener computes. Each is one statement whatever the number of
// memories, bounded by a window over an index: sessions by project and
// updated_at (idx_sessions_project), events by kind and ts (idx_events_kind).
// A cause a pass does compute (finished, quiet, duplicates) is counted from
// that pass's proposals by the console, never here.
//
// Every reader takes the handle it is given, so on the console's filtered
// handle a locked project's memories, sessions and events are absent.

// AskedWindow is how far back a search that found nothing is still listed. It
// is the memory-wanted pass's window (internal/gardener/wanted.go reads this),
// so the list and the proposals raised from it cover the same days.
const AskedWindow = 14 * 24 * time.Hour

// MishapNamedWindow is how far back a mishap report that named a memory
// counts for the ledger: the days the gardener's unruled line reads.
const MishapNamedWindow = 30 * 24 * time.Hour

// MemoryFlow is one project's memories entering the briefings of another
// project's sessions.
type MemoryFlow struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Rules: From's constraints and stages come too, as a parent's do. A
	// sibling's never do.
	Rules bool `json:"rules"`
}

// MemoryFlows is where memories reach beyond their own project's sessions, as
// the briefing gives them (retrieve.MemoryFlows, the one place that decides
// it). The zero value is a project's memories reaching its own sessions, and
// the global ones every session.
type MemoryFlows struct {
	Edges []MemoryFlow
	// NoGlobal is the projects whose sessions get no global memory.
	NoGlobal []string
}

// args is the flows as ledgerCouldCTE's ?2 and ?3: JSON lists, never null.
func (f MemoryFlows) args() (edges, noGlobal string, err error) {
	e, err := json.Marshal(append([]MemoryFlow{}, f.Edges...))
	if err != nil {
		return "", "", fmt.Errorf("memory flows: %w", err)
	}
	n, err := json.Marshal(append([]string{}, f.NoGlobal...))
	if err != nil {
		return "", "", fmt.Errorf("memory flows: %w", err)
	}
	return string(e), string(n), nil
}

// ledgerRule is the kinds a briefing promises: it never drops a constraint or
// a stage, so one of them passed over is a fault, where another kind passed
// over may only not have been asked for. They are the kinds that never cross
// to a sibling, too.
const ledgerRule = `(m.kind IN ('constraint', 'stage'))`

// ledgerCouldCTE is the sessions started at or after ?1 that could have
// received a project's memories, by project and by whether the memory is a
// rule (ledgerRule): the project's own sessions, those of the projects its
// memories flow to (?2, MemoryFlow), and under ” every session but those of
// the projects that get no global memory (?3).
// The scopes drive it, so each project is one range of idx_sessions_project
// (project_slug, updated_at): a session started in the window was updated in
// it, and the rows before the window are never read.
const ledgerCouldCTE = `
	WITH scopes(slug) AS (
		SELECT slug FROM projects
		UNION SELECT project FROM memories_index WHERE invalid_at IS NULL
		UNION SELECT ''
	),
	started AS MATERIALIZED (
		SELECT sc.slug AS project, MAX(s.created_at) AS last_start, COUNT(*) AS sessions
		FROM scopes sc JOIN sessions s ON s.project_slug = sc.slug AND s.updated_at >= ?1
		WHERE s.created_at >= ?1
		GROUP BY sc.slug
	),
	kinds(rule) AS (VALUES (0), (1)),
	reads(owner, reader, rule) AS (
		SELECT st.project, st.project, k.rule FROM started st, kinds k WHERE st.project <> ''
		UNION SELECT '', st.project, k.rule FROM started st, kinds k
			WHERE st.project NOT IN (SELECT value FROM json_each(?3))
		UNION SELECT json_extract(e.value, '$.from'), json_extract(e.value, '$.to'), k.rule FROM json_each(?2) e, kinds k
			WHERE k.rule = 0 OR json_extract(e.value, '$.rules')
	),
	could AS (
		SELECT r.owner AS project, r.rule, MAX(st.last_start) AS last_start, SUM(st.sessions) AS sessions
		FROM reads r JOIN started st ON st.project = r.reader
		GROUP BY r.owner, r.rule
	)`

// LedgerProject is one project's line of the tally.
type LedgerProject struct {
	Project string
	// Active is its active memories, Reached those that reached an agent at
	// least once (all time, as retrieval_stats counts).
	Active, Reached int
	// PassedPromised and PassedOther are its passed-over memories: never
	// reached an agent, though a session that could have received it (its
	// project's own, or one its briefing gives it to) started after it was
	// written and inside the window. Promised are the constraints and stages.
	PassedPromised, PassedOther int
	// Sessions is the sessions started in the window that could have
	// received its memories.
	Sessions int
}

// LedgerTally is the ledger's first line and its passed-over and waiting
// causes, from one statement.
type LedgerTally struct {
	Active, Reached int
	// PassedOver counts both kinds; PassedPromised the constraints and stages
	// of them.
	PassedOver, PassedPromised int
	// Waiting is the rest of what never reached an agent: no session has
	// started where it could have since it was written. Nothing to do.
	Waiting int
	// Could is the active memories a session started in the window could have
	// received: those that could have reached an agent. CouldReached is how
	// many of them ever did.
	Could, CouldReached int
	// Projects holds the projects with a passed-over memory, promised first,
	// then by how many.
	Projects []LedgerProject
}

// MemoryLedger tallies the active memories against the sessions started
// since: how many there are, how many reached an agent, how many were passed
// over and how many wait. flows is which sessions each project's memories go
// to. One statement: the sessions of the window by project, then one pass over
// the active memories.
func MemoryLedger(ctx context.Context, db *sql.DB, since time.Time, flows MemoryFlows) (LedgerTally, error) {
	edges, noGlobal, err := flows.args()
	if err != nil {
		return LedgerTally{}, fmt.Errorf("store.MemoryLedger: %w", err)
	}
	rows, err := db.QueryContext(ctx, ledgerCouldCTE+`
		SELECT m.project, COUNT(*),
			COALESCE(SUM(COALESCE(rs.inject_count, 0) > 0), 0),
			COALESCE(SUM(COALESCE(rs.inject_count, 0) = 0 AND c.last_start IS NOT NULL AND m.created_at < c.last_start AND `+ledgerRule+`), 0),
			COALESCE(SUM(COALESCE(rs.inject_count, 0) = 0 AND c.last_start IS NOT NULL AND m.created_at < c.last_start AND NOT `+ledgerRule+`), 0),
			COALESCE(MAX(c.sessions), 0),
			COALESCE(SUM(c.last_start IS NOT NULL), 0),
			COALESCE(SUM(c.last_start IS NOT NULL AND COALESCE(rs.inject_count, 0) > 0), 0)
		FROM memories_index m
		LEFT JOIN retrieval_stats rs ON rs.item_id = m.id
		LEFT JOIN could c ON c.project = m.project AND c.rule = `+ledgerRule+`
		WHERE m.invalid_at IS NULL
		GROUP BY m.project
		ORDER BY 4 DESC, 5 DESC, m.project`, core.FormatTime(since), edges, noGlobal)
	if err != nil {
		return LedgerTally{}, fmt.Errorf("store.MemoryLedger: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var t LedgerTally
	for rows.Next() {
		var (
			p                   LedgerProject
			could, couldReached int
		)
		if err := rows.Scan(&p.Project, &p.Active, &p.Reached, &p.PassedPromised, &p.PassedOther, &p.Sessions, &could, &couldReached); err != nil {
			return LedgerTally{}, fmt.Errorf("store.MemoryLedger: scan: %w", err)
		}
		t.Active += p.Active
		t.Reached += p.Reached
		t.PassedPromised += p.PassedPromised
		t.PassedOver += p.PassedPromised + p.PassedOther
		t.Could += could
		t.CouldReached += couldReached
		if p.PassedPromised+p.PassedOther > 0 {
			t.Projects = append(t.Projects, p)
		}
	}
	if err := rows.Err(); err != nil {
		return LedgerTally{}, fmt.Errorf("store.MemoryLedger: %w", err)
	}
	t.Waiting = t.Active - t.Reached - t.PassedOver
	return t, nil
}

// PassedOverMemory is one row of the passed-over cause.
type PassedOverMemory struct {
	ID, Name, Kind, Project, Description string
	Created                              time.Time
	// Promised: a constraint or a stage, which briefings never drop.
	Promised bool
	// Sessions is the sessions started in the window where it could have
	// been received.
	Sessions int
}

// PassedOverMemories lists the memories MemoryLedger counts as passed over,
// constraints and stages first, then by project and name, at most limit. It
// starts from the projects a session of the window could have read, so a
// project whose memories went to nobody is never read.
func PassedOverMemories(ctx context.Context, db *sql.DB, since time.Time, flows MemoryFlows, limit int) ([]PassedOverMemory, error) {
	edges, noGlobal, err := flows.args()
	if err != nil {
		return nil, fmt.Errorf("store.PassedOverMemories: %w", err)
	}
	rows, err := db.QueryContext(ctx, ledgerCouldCTE+`
		SELECT m.id, m.name, m.kind, m.project, m.description, m.created_at, `+ledgerRule+`, c.sessions
		FROM could c
		JOIN memories_index m ON m.project = c.project AND c.rule = `+ledgerRule+`
		LEFT JOIN retrieval_stats rs ON rs.item_id = m.id
		WHERE m.invalid_at IS NULL AND m.created_at < c.last_start AND COALESCE(rs.inject_count, 0) = 0
		ORDER BY 7 DESC, m.project, m.name, m.id
		LIMIT ?4`, core.FormatTime(since), edges, noGlobal, limit)
	if err != nil {
		return nil, fmt.Errorf("store.PassedOverMemories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []PassedOverMemory
	for rows.Next() {
		var (
			m       PassedOverMemory
			created string
		)
		if err := rows.Scan(&m.ID, &m.Name, &m.Kind, &m.Project, &m.Description, &created, &m.Promised, &m.Sessions); err != nil {
			return nil, fmt.Errorf("store.PassedOverMemories: scan: %w", err)
		}
		if m.Created, err = core.ParseTime(created); err != nil {
			return nil, fmt.Errorf("store.PassedOverMemories: created: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.PassedOverMemories: %w", err)
	}
	return out, nil
}

// AskedMissing is one search that found nothing, as agents asked it: the
// recall calls of the window with the same words in the same project.
type AskedMissing struct {
	Project string
	// Query is the words as the newest of them was asked. It is data an
	// agent wrote: the caller bounds it and blanks secrets before showing it.
	Query string
	// Times is how often it was asked, Sessions by how many sessions, Last
	// when it was asked last.
	Times, Sessions int
	Last            time.Time
}

// AskedAndMissing lists the searches that found nothing since the cutoff
// (recall.miss events), the most asked first, at most limit. total is how
// many distinct searches there are, and misses how many calls they are, both
// over the whole window whatever the limit. One statement over
// idx_events_kind (kind, ts).
func AskedAndMissing(ctx context.Context, db *sql.DB, since time.Time, limit int) (list []AskedMissing, total, misses int, err error) {
	rows, err := db.QueryContext(ctx, `
		SELECT project_slug, q, COUNT(*) AS n, COUNT(DISTINCT session_id), MAX(ts) AS last,
			COUNT(*) OVER (), SUM(COUNT(*)) OVER ()
		FROM (
			SELECT project_slug, session_id, ts,
				TRIM(CASE WHEN json_valid(payload) THEN json_extract(payload, '$.query') END) AS q
			FROM events WHERE kind = ?1 AND ts >= ?2 ORDER BY ts
		)
		WHERE q IS NOT NULL AND q <> ''
		GROUP BY project_slug, LOWER(q)
		ORDER BY n DESC, last DESC
		LIMIT ?3`, string(core.EventRecallMiss), core.FormatTime(since), limit)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("store.AskedAndMissing: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			a    AskedMissing
			last string
		)
		if err := rows.Scan(&a.Project, &a.Query, &a.Times, &a.Sessions, &last, &total, &misses); err != nil {
			return nil, 0, 0, fmt.Errorf("store.AskedAndMissing: scan: %w", err)
		}
		if a.Last, err = core.ParseTime(last); err != nil {
			return nil, 0, 0, fmt.Errorf("store.AskedAndMissing: last: %w", err)
		}
		list = append(list, a)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, fmt.Errorf("store.AskedAndMissing: %w", err)
	}
	return list, total, misses, nil
}

// PromptMissesSince counts the prompts that matched no memory since the
// cutoff (hook.prompt events). A prompt is what a person typed, not a search
// for a memory, so they are a number beside the searches here, and
// Interactions lists them.
func PromptMissesSince(ctx context.Context, db *sql.DB, since time.Time) (int, error) {
	return countEventsSince(ctx, db, core.EventHookPrompt, since)
}

// MishapNamedMemory is an active memory the window's mishap reports named.
type MishapNamedMemory struct {
	ID, Name, Kind, Project string
	// Reports is how many reports named it (one naming it twice counts
	// once), and Last the newest of them.
	Reports int
	Last    time.Time
}

// MemoriesNamedInMishaps lists the active memories that agent.mishap reports
// named since the cutoff, the most named first, at most limit; total is how
// many there are whatever the limit. A report counts as the Mishaps listing
// counts it (item_ids read only where it is a list). One statement over
// idx_events_kind (kind, ts), each id joined by the memories' primary key.
func MemoriesNamedInMishaps(ctx context.Context, db *sql.DB, since time.Time, limit int) (list []MishapNamedMemory, total int, err error) {
	rows, err := db.QueryContext(ctx, `
		SELECT m.id, m.name, m.kind, m.project, COUNT(DISTINCT e.id) AS n, MAX(e.ts) AS last, COUNT(*) OVER ()
		FROM events e
		CROSS JOIN json_each(CASE WHEN json_valid(e.payload) AND json_type(e.payload, '$.item_ids') = 'array'
			THEN json_extract(e.payload, '$.item_ids') ELSE '[]' END) j
		CROSS JOIN memories_index m
		WHERE e.kind = ?1 AND e.ts >= ?2 AND j.type = 'text' AND m.id = j.value AND m.invalid_at IS NULL
		GROUP BY m.id
		ORDER BY n DESC, last DESC, m.id
		LIMIT ?3`, string(core.EventAgentMishap), core.FormatTime(since), limit)
	if err != nil {
		return nil, 0, fmt.Errorf("store.MemoriesNamedInMishaps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			m    MishapNamedMemory
			last string
		)
		if err := rows.Scan(&m.ID, &m.Name, &m.Kind, &m.Project, &m.Reports, &last, &total); err != nil {
			return nil, 0, fmt.Errorf("store.MemoriesNamedInMishaps: scan: %w", err)
		}
		if m.Last, err = core.ParseTime(last); err != nil {
			return nil, 0, fmt.Errorf("store.MemoriesNamedInMishaps: last: %w", err)
		}
		list = append(list, m)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store.MemoriesNamedInMishaps: %w", err)
	}
	return list, total, nil
}

// SessionScopes is where a memory could have reached an agent in a window, for
// reach's denominator: only where a session ran that would have received it.
type SessionScopes struct {
	// Any: some session that gets global memories was active in the window.
	Any bool
	// all is the projects whose memories of every kind a session could have
	// received; some those whose constraints and stages it could not (a
	// sibling's session).
	all, some map[string]bool
}

// Could reports whether a memory of project could have reached an agent in
// the window.
func (s SessionScopes) Could(project string) bool {
	if project == "" {
		return s.Any
	}
	return s.all[project] || s.some[project]
}

// Over is one project's reach over its memories that could have reached an
// agent: could of them, surfaced of which did.
func (s SessionScopes) Over(r ProjectReach) (surfaced, could int) {
	switch {
	case !s.Could(r.Project):
		return 0, 0
	case r.Project != "" && !s.all[r.Project]:
		return r.Surfaced - r.RulesSurfaced, r.Active - r.Rules
	}
	return r.Surfaced, r.Active
}

// ProjectsWithSessions reads which projects had a session active at or after
// since (the zero time: ever), and by flows whose memories those sessions
// could have received. One statement, each project one range of
// idx_sessions_project.
func ProjectsWithSessions(ctx context.Context, db *sql.DB, since time.Time, flows MemoryFlows) (SessionScopes, error) {
	cutoff := ""
	if !since.IsZero() {
		cutoff = core.FormatTime(since)
	}
	rows, err := db.QueryContext(ctx, `
		WITH scopes(slug) AS (
			SELECT slug FROM projects
			UNION SELECT project FROM memories_index WHERE invalid_at IS NULL
			UNION SELECT ''
		)
		SELECT sc.slug FROM scopes sc
		WHERE EXISTS (SELECT 1 FROM sessions s WHERE s.project_slug = sc.slug AND s.updated_at >= ?1)`, cutoff)
	if err != nil {
		return SessionScopes{}, fmt.Errorf("store.ProjectsWithSessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := SessionScopes{all: map[string]bool{}, some: map[string]bool{}}
	ran := map[string]bool{}
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return SessionScopes{}, fmt.Errorf("store.ProjectsWithSessions: scan: %w", err)
		}
		ran[slug], out.all[slug] = true, true
		out.Any = out.Any || !slices.Contains(flows.NoGlobal, slug)
	}
	if err := rows.Err(); err != nil {
		return SessionScopes{}, fmt.Errorf("store.ProjectsWithSessions: %w", err)
	}
	for _, e := range flows.Edges {
		if !ran[e.To] {
			continue
		}
		if e.Rules {
			out.all[e.From] = true
		} else {
			out.some[e.From] = true
		}
	}
	return out, nil
}

// ReachOver is reach over the memories that could have reached an agent
// (SessionScopes.Over), summed over the per-project rows of a retrieval
// report. could is the active ones, surfaced how many of them reached an agent
// in the window.
func ReachOver(rows []ProjectReach, scopes SessionScopes) (surfaced, could int) {
	for _, r := range rows {
		s, c := scopes.Over(r)
		surfaced += s
		could += c
	}
	return surfaced, could
}
