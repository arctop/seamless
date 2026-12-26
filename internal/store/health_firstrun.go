package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/core"
)

// The facts of Home's getting-started path that the health strip does not
// already read (GetHealthFacts): the first session an agent started, the first
// memory an agent wrote, and the first time a memory reached a session other
// than its writer's. Each is one statement that walks one kind of event in
// time order and stops at the first match (the events' (kind, ts) index), and
// nil means the log has none yet. The console asks for them only while the
// path is on screen.

// FirstSession is the first session an agent client started here.
type FirstSession struct {
	ID, Name string
	// Client is the agent client, by the rule GetHealthFacts names one.
	Client string
	// Project is the repository's project, "" outside one.
	Project string
	// Hooked says the client's session-start hook opened it; false is a
	// session the agent began over MCP, which starts with no briefing.
	Hooked bool
	At     time.Time
}

const firstAgentSessionSQL = `
SELECT s.id, s.name, s.project_slug,
       CASE
         WHEN s.external_client <> '' THEN s.external_client
         WHEN substr(s.name, 1, 3) = 'cc/' THEN 'claude-code'
         ELSE 'codex'
       END,
       COALESCE(json_extract(e.payload, '$.ambient'), 0), e.ts
  FROM events e CROSS JOIN sessions s ON s.id = e.session_id
 WHERE e.kind = ?
   AND (s.external_client <> '' OR substr(s.name, 1, 3) IN ('cc/', 'cx/'))
 ORDER BY e.ts LIMIT 1`

// FirstAgentSession reads it from the event log.
func FirstAgentSession(ctx context.Context, db *sql.DB) (*FirstSession, error) {
	var out FirstSession
	var at string
	err := db.QueryRowContext(ctx, firstAgentSessionSQL, string(core.EventSessionStarted)).
		Scan(&out.ID, &out.Name, &out.Project, &out.Client, &out.Hooked, &at)
	if ok, err := firstRow("FirstAgentSession", err, at, &out.At); !ok {
		return nil, err
	}
	return &out, nil
}

// FirstMemory is the first memory an agent wrote here.
type FirstMemory struct {
	ID, Name string
	At       time.Time
}

const firstAgentMemorySQL = `
SELECT m.id, m.name, e.ts
  FROM events e CROSS JOIN memories_index m ON m.id = e.item_id
 WHERE e.kind = ? AND json_extract(e.payload, '$.by') IS NULL
 ORDER BY e.ts LIMIT 1`

// FirstAgentMemory reads it from the event log. A memory the gardener wrote
// (its events say who by) is not an agent's, and one whose row is gone has no
// page to open, so the next one stands in for it.
func FirstAgentMemory(ctx context.Context, db *sql.DB) (*FirstMemory, error) {
	var out FirstMemory
	var at string
	err := db.QueryRowContext(ctx, firstAgentMemorySQL, string(core.EventMemoryWritten)).Scan(&out.ID, &out.Name, &at)
	if ok, err := firstRow("FirstAgentMemory", err, at, &out.At); !ok {
		return nil, err
	}
	return &out, nil
}

// MemoryReturn is a memory that reached a session other than its writer's.
type MemoryReturn struct {
	// EventID is the injection that carried it, Briefing whether that was a
	// session's start.
	EventID  string
	Briefing bool
	// Memory is the memory's name, Session the session it reached.
	Memory  string
	Session string
	At      time.Time
}

const firstMemoryReturnSQL = `
SELECT e.id, COALESCE(json_extract(e.payload, '$.hook'), '') = 'session-start', m.name, s.name, e.ts
  FROM events e
 CROSS JOIN sessions s ON s.id = e.session_id
 CROSS JOIN json_each(e.payload, '$.item_ids') j
 CROSS JOIN memories_index m ON m.id = j.value
 WHERE e.kind = ? AND e.ts >= ?
   AND s.id <> m.source_session AND s.name <> m.source_session
   AND (m.source_session <> '' OR s.created_at > m.created_at)
 ORDER BY e.ts LIMIT 1`

// FirstMemoryReturn reads the first one at or after since, the moment of
// FirstAgentMemory: nothing came back before something was written. A memory
// that names no writer (a client with no session of its own wrote it) counts
// once it reaches a session that started after it was written.
func FirstMemoryReturn(ctx context.Context, db *sql.DB, since time.Time) (*MemoryReturn, error) {
	var out MemoryReturn
	var at string
	err := db.QueryRowContext(ctx, firstMemoryReturnSQL, string(core.EventInjected), core.FormatTime(since)).
		Scan(&out.EventID, &out.Briefing, &out.Memory, &out.Session, &at)
	if ok, err := firstRow("FirstMemoryReturn", err, at, &out.At); !ok {
		return nil, err
	}
	return &out, nil
}

// firstRow settles a one-row read: false with no error when there was no row,
// and the row's moment parsed into at otherwise.
func firstRow(op string, err error, ts string, at *time.Time) (bool, error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("store.%s: %w", op, err)
	}
	t, err := core.ParseTime(ts)
	if err != nil {
		return false, fmt.Errorf("store.%s: %w", op, err)
	}
	*at = t
	return true, nil
}

// ChooseConsoleLevel stores the owner's level as SetConsoleLevel does, and
// leaves the welcome flag as it stands: a level picked while the
// getting-started path is still under way does not end the path, which goes
// when it is done or hidden (MarkConsoleWelcomed).
func ChooseConsoleLevel(ctx context.Context, db *sql.DB, level string) error {
	if !slices.Contains(config.ConsoleLevels, level) {
		return fmt.Errorf("store.ChooseConsoleLevel: invalid level %q: valid values are %s",
			level, strings.Join(config.ConsoleLevels, ", "))
	}
	return mutateConsoleLevelRow(ctx, db, "store.ChooseConsoleLevel", func(row *consoleLevelRow) {
		row.Level, row.Source = level, ConsoleLevelChosen
	})
}
