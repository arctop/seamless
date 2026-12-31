package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"
)

//go:embed migrations/001_initial.sql
var migration001 string

//go:embed migrations/002_task_plans_claims.sql
var migration002 string

//go:embed migrations/003_gardener_consolidate.sql
var migration003 string

//go:embed migrations/004_project_topology.sql
var migration004 string

//go:embed migrations/005_abandon_plan.sql
var migration005 string

//go:embed migrations/006_session_expired.sql
var migration006 string

//go:embed migrations/007_open_claims_repair.sql
var migration007 string

//go:embed migrations/008_tasks_claimed_by_index.sql
var migration008 string

//go:embed migrations/009_model_attribution.sql
var migration009 string

//go:embed migrations/010_session_external_identity.sql
var migration010 string

//go:embed migrations/011_session_token_usage.sql
var migration011 string

//go:embed migrations/012_favorites.sql
var migration012 string

//go:embed migrations/013_retrieval_utility.sql
var migration013 string

//go:embed migrations/014_memory_wanted.sql
var migration014 string

//go:embed migrations/015_tool_error.sql
var migration015 string

//go:embed migrations/016_rekind.sql
var migration016 string

//go:embed migrations/017_ship_plan.sql
var migration017 string

//go:embed migrations/018_proposal_undo.sql
var migration018 string

//go:embed migrations/019_project_isolation.sql
var migration019 string

//go:embed migrations/020_isolation_relocate.sql
var migration020 string

//go:embed migrations/021_proposal_hidden.sql
var migration021 string

//go:embed migrations/022_features_grandfather.sql
var migration022 string

//go:embed migrations/023_merge_plans.sql
var migration023 string

//go:embed migrations/024_work_record_fts.sql
var migration024 string

//go:embed migrations/025_session_host_repo_map.sql
var migration025 string

//go:embed migrations/026_console_level_grandfather.sql
var migration026 string

//go:embed migrations/027_session_agent_process.sql
var migration027 string

//go:embed migrations/028_write_screening.sql
var migration028 string

//go:embed migrations/029_screening_corpus.sql
var migration029 string

//go:embed migrations/030_commit_records.sql
var migration030 string

//go:embed migrations/031_access_leases.sql
var migration031 string

//go:embed migrations/032_approvers.sql
var migration032 string

//go:embed migrations/033_console_unlocks.sql
var migration033 string

//go:embed migrations/034_access_grants.sql
var migration034 string

//go:embed migrations/035_restricted_accounts.sql
var migration035 string

//go:embed migrations/036_mcp_sessions.sql
var migration036 string

//go:embed migrations/037_console_locks.sql
var migration037 string

//go:embed migrations/038_approver_rp_id.sql
var migration038 string

//go:embed migrations/039_fenced_sessions.sql
var migration039 string

//go:embed migrations/040_move_briefing.sql
var migration040 string

//go:embed migrations/041_console_signins.sql
var migration041 string

//go:embed migrations/042_devices.sql
var migration042 string

//go:embed migrations/043_relay_leases.sql
var migration043 string

//go:embed migrations/044_terminal_signin_browser.sql
var migration044 string

//go:embed migrations/045_task_gates.sql
var migration045 string

//go:embed migrations/046_claim_notices.sql
var migration046 string

//go:embed migrations/047_repo_locks.sql
var migration047 string

//go:embed migrations/048_repo_lock_waiters.sql
var migration048 string

//go:embed migrations/049_passkey_enrollment_source.sql
var migration049 string

//go:embed migrations/050_device_owner_uid.sql
var migration050 string

//go:embed migrations/051_session_flags.sql
var migration051 string

//go:embed migrations/052_session_transcript_asks.sql
var migration052 string

//go:embed migrations/053_session_usage.sql
var migration053 string

//go:embed migrations/054_task_body_revisions.sql
var migration054 string

//go:embed migrations/055_proposal_resolved_by.sql
var migration055 string

//go:embed migrations/056_events_project_index.sql
var migration056 string

//go:embed migrations/057_session_usage_owed.sql
var migration057 string

//go:embed migrations/058_session_usage_agent_minutes.sql
var migration058 string

//go:embed migrations/059_device_builds.sql
var migration059 string

//go:embed migrations/060_session_run.sql
var migration060 string

//go:embed migrations/061_gardener_work_record_kinds.sql
var migration061 string

//go:embed migrations/062_memory_triggers.sql
var migration062 string

//go:embed migrations/063_gardener_add_trigger_kind.sql
var migration063 string

//go:embed migrations/064_fenced_families.sql
var migration064 string

//go:embed migrations/065_message_board.sql
var migration065 string

//go:embed migrations/066_warrants.sql
var migration066 string

//go:embed migrations/067_task_approval.sql
var migration067 string

//go:embed migrations/068_board_limits.sql
var migration068 string

//go:embed migrations/069_memory_triggers_message.sql
var migration069 string

//go:embed migrations/070_host_locks.sql
var migration070 string

//go:embed migrations/071_landing_queue.sql
var migration071 string

//go:embed migrations/072_mishap_impact.sql
var migration072 string

//go:embed migrations/073_session_tree_process.sql
var migration073 string

//go:embed migrations/074_task_filing.sql
var migration074 string

//go:embed migrations/075_tab_grants.sql
var migration075 string

//go:embed migrations/076_board_conversations.sql
var migration076 string

//go:embed migrations/077_board_direct_mark.sql
var migration077 string

//go:embed migrations/078_board_conversation_reach.sql
var migration078 string

//go:embed migrations/079_lock_runs.sql
var migration079 string

//go:embed migrations/080_tree_marks.sql
var migration080 string

//go:embed migrations/081_account_record_indexes.sql
var migration081 string

//go:embed migrations/082_phones.sql
var migration082 string

//go:embed migrations/083_phone_push.sql
var migration083 string

//go:embed migrations/084_device_approved_by_phone.sql
var migration084 string

//go:embed migrations/085_session_face.sql
var migration085 string

//go:embed migrations/086_trial_goal.sql
var migration086 string

// Migration is a single numbered schema migration.
type Migration struct {
	Version int
	SQL     string
	// Present, when set, reports that the migration's change is already in
	// the schema, so the version is recorded without running SQL that cannot
	// run twice (ADD COLUMN has no IF NOT EXISTS). That is a database whose
	// migration record was cut back below the migration while its schema kept
	// the change: it still migrates forward, as an IF NOT EXISTS migration
	// does. It runs under the migration's write lock.
	Present func(ctx context.Context, conn *sql.Conn) (bool, error)
}

// columnPresent is a Present for a migration that adds one column.
func columnPresent(table, column string) func(context.Context, *sql.Conn) (bool, error) {
	return func(ctx context.Context, conn *sql.Conn) (bool, error) {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`,
			table, column).Scan(&n); err != nil {
			return false, fmt.Errorf("store.migrate: read %s columns: %w", table, err)
		}
		return n > 0, nil
	}
}

// columnsPresent is a Present for a migration that adds several columns to
// one table in its one transaction: present only when every one is there. A
// schema holding some of them is no state a migration left, and running the
// SQL then fails on the duplicate, as it should.
func columnsPresent(table string, columns ...string) func(context.Context, *sql.Conn) (bool, error) {
	return func(ctx context.Context, conn *sql.Conn) (bool, error) {
		for _, column := range columns {
			present, err := columnPresent(table, column)(ctx, conn)
			if err != nil || !present {
				return false, err
			}
		}
		return true, nil
	}
}

// allPresent is a Present for a migration that adds columns to more than one
// table: present only when every part is.
func allPresent(parts ...func(context.Context, *sql.Conn) (bool, error)) func(context.Context, *sql.Conn) (bool, error) {
	return func(ctx context.Context, conn *sql.Conn) (bool, error) {
		for _, part := range parts {
			present, err := part(ctx, conn)
			if err != nil || !present {
				return false, err
			}
		}
		return true, nil
	}
}

// migrationList returns the ordered migrations. Append new numbered files here
// (with a matching go:embed) -- NEVER edit an already-applied migration.
func migrationList() []Migration {
	return []Migration{
		{Version: 1, SQL: migration001},
		{Version: 2, SQL: migration002},
		{Version: 3, SQL: migration003},
		{Version: 4, SQL: migration004},
		{Version: 5, SQL: migration005},
		{Version: 6, SQL: migration006},
		{Version: 7, SQL: migration007},
		{Version: 8, SQL: migration008},
		{Version: 9, SQL: migration009},
		{Version: 10, SQL: migration010},
		{Version: 11, SQL: migration011},
		{Version: 12, SQL: migration012},
		{Version: 13, SQL: migration013},
		{Version: 14, SQL: migration014},
		{Version: 15, SQL: migration015},
		{Version: 16, SQL: migration016},
		{Version: 17, SQL: migration017},
		{Version: 18, SQL: migration018},
		{Version: 19, SQL: migration019},
		{Version: 20, SQL: migration020},
		{Version: 21, SQL: migration021},
		{Version: 22, SQL: migration022},
		{Version: 23, SQL: migration023},
		{Version: 24, SQL: migration024},
		{Version: 25, SQL: migration025},
		{Version: 26, SQL: migration026},
		{Version: 27, SQL: migration027},
		{Version: 28, SQL: migration028},
		{Version: 29, SQL: migration029},
		{Version: 30, SQL: migration030},
		{Version: 31, SQL: migration031},
		{Version: 32, SQL: migration032},
		{Version: 33, SQL: migration033},
		{Version: 34, SQL: migration034},
		{Version: 35, SQL: migration035},
		{Version: 36, SQL: migration036},
		{Version: 37, SQL: migration037},
		{Version: 38, SQL: migration038},
		{Version: 39, SQL: migration039},
		{Version: 40, SQL: migration040},
		{Version: 41, SQL: migration041},
		{Version: 42, SQL: migration042},
		{Version: 43, SQL: migration043},
		{Version: 44, SQL: migration044},
		{Version: 45, SQL: migration045},
		{Version: 46, SQL: migration046},
		{Version: 47, SQL: migration047},
		{Version: 48, SQL: migration048},
		{Version: 49, SQL: migration049},
		{Version: 50, SQL: migration050},
		{Version: 51, SQL: migration051},
		{Version: 52, SQL: migration052},
		{Version: 53, SQL: migration053},
		{Version: 54, SQL: migration054},
		{Version: 55, SQL: migration055, Present: columnPresent("gardener_proposals", "resolved_by")},
		{Version: 56, SQL: migration056},
		{Version: 57, SQL: migration057},
		{Version: 58, SQL: migration058, Present: columnPresent("session_usage", "agent_minutes")},
		{Version: 59, SQL: migration059, Present: columnsPresent("devices", "relay_build", "relay_build_seen_at", "seam_build",
			"seam_build_seen_at")},
		{Version: 60, SQL: migration060},
		{Version: 61, SQL: migration061},
		{Version: 62, SQL: migration062},
		{Version: 63, SQL: migration063},
		{Version: 64, SQL: migration064},
		{Version: 65, SQL: migration065},
		{Version: 66, SQL: migration066},
		{Version: 67, SQL: migration067, Present: columnsPresent("tasks", "approval_state", "approved_hash", "approved_at",
			"approved_by")},
		{Version: 68, SQL: migration068},
		{Version: 69, SQL: migration069, Present: columnPresent("memory_triggers", "message")},
		{Version: 70, SQL: migration070, Present: columnsPresent("repo_locks", "kind", "host", "slots")},
		{Version: 71, SQL: migration071},
		{Version: 72, SQL: migration072},
		{Version: 73, SQL: migration073, Present: columnPresent("sessions", "tree_process")},
		{Version: 74, SQL: migration074, Present: allPresent(columnsPresent("tasks", "filed_warrant", "filed_for", "filed_via"),
			columnPresent("warrants", "held"))},
		{Version: 75, SQL: migration075, Present: allPresent(columnPresent("access_approvals", "account"),
			columnsPresent("access_grants", "account", "expiry_recorded_at"))},
		{Version: 76, SQL: migration076, Present: columnsPresent("board_messages", "conversation", "held")},
		{Version: 77, SQL: migration077, Present: columnPresent("board_messages", "direct")},
		{Version: 78, SQL: migration078, Present: columnPresent("board_conversations", "reach")},
		{Version: 79, SQL: migration079, Present: allPresent(columnPresent("repo_locks", "holder_run"),
			columnPresent("repo_lock_holds", "run_id"), columnPresent("repo_lock_waiters", "run_id"))},
		{Version: 80, SQL: migration080},
		{Version: 81, SQL: migration081},
		{Version: 82, SQL: migration082, Present: allPresent(columnsPresent("devices", "approver_key", "approver_key_hash",
			"code_hash", "remote_addr", "app_id", "app_version", "app_security"), columnPresent("approver_credentials", "device_id"))},
		{Version: 83, SQL: migration083},
		{Version: 84, SQL: migration084, Present: columnPresent("devices", "approved_by_phone")},
		{Version: 85, SQL: migration085, Present: columnPresent("sessions", "face")},
		{Version: 86, SQL: migration086, Present: columnPresent("trials", "goal")},
	}
}

// LatestSchemaVersion returns the version of the newest COMPILED migration --
// what a fresh Open would leave in schema_migrations -- as opposed to
// SchemaVersion, which reports what a given database has actually applied.
//
// The pair is the newer-schema refusal: an archive whose schema_version exceeds
// this binary's LatestSchemaVersion was written by a newer seamlessd and cannot
// be understood by migrating forward, because the migrations that produced it
// are not in this build.
func LatestSchemaVersion() int {
	ms := migrationList()
	if len(ms) == 0 {
		return 0
	}
	return ms[len(ms)-1].Version
}

// migrate applies every migration whose version exceeds the current max, each
// inside its own transaction, recording the version in schema_migrations.
// Ported from Seam v1 (migrations/migrate.go); the rarely-used PreHook was
// dropped -- add it back only if a future migration needs pre-transaction DDL.
//
// The version read here is only a fast path that keeps the common case (nothing
// pending) lock-free: applyNext re-reads it under the write lock, because this
// one is a snapshot that a concurrent process can invalidate. ms is in version
// order, as migrationList is.
func migrate(db *sql.DB, ms []Migration) error {
	ctx := context.Background()

	// Looked for before it is created: CREATE TABLE needs the write lock, and
	// on a new database the peer that created the table takes that lock again
	// the moment it lets it go, through every migration after it (below), so
	// a waiter's retry finds the table rather than waiting all of them out.
	if err := retryBusy(ctx, func() error {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master
			WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&n); err != nil || n > 0 {
			return err
		}
		_, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`)
		return err
	}); err != nil {
		return fmt.Errorf("store.migrate: create tracking table: %w", err)
	}

	var current int
	if err := retryBusy(ctx, func() error {
		return db.QueryRow(versionQuery).Scan(&current)
	}); err != nil {
		return fmt.Errorf("store.migrate: read current version: %w", err)
	}

	for slices.ContainsFunc(ms, func(m Migration) bool { return m.Version > current }) {
		err := retryBusy(ctx, func() error {
			reached, err := applyNext(ctx, db, ms)
			if err == nil {
				current = reached
			}
			return err
		})
		if err == nil {
			continue
		}
		// BUSY for a whole window: a peer held the write lock throughout. One
		// that is migrating takes it again the moment it commits each
		// migration, so a waiter in the busy handler gets in only once the
		// peer is done -- the whole migration's time, which under the race
		// detector on a loaded CI runner passed the window
		// (TestMigrate_ConcurrentFirstEverOpen, "begin v1: database is
		// locked"). So a wait in which the version moved is waited again, and
		// only one in which nothing moved fails the open.
		if !isBusy(err) || !advanced(db, &current) {
			return err
		}
	}
	return nil
}

// versionQuery reads the newest migration a database records.
const versionQuery = "SELECT COALESCE(MAX(version), 0) FROM schema_migrations"

// advanced reports whether the newest version the database records has moved
// past *current, and moves *current to it. It reads without the write lock:
// WAL lets the read run beside a peer's write transaction.
func advanced(db *sql.DB, current *int) bool {
	var v int
	if err := db.QueryRow(versionQuery).Scan(&v); err != nil || v <= *current {
		return false
	}
	*current = v
	return true
}

// busyRetryWindow bounds how long an opener waits out a peer holding the
// database in a state SQLite's own busy handler does not cover, or a peer
// holding the write lock in which nothing moves (migrate waits again while
// the version advances). Generous
// because losing this race costs an install real behavior (install-hooks falls
// back to the file/env features config and silently skips the skills of every
// feature enabled only in the database), and free in the common case, which
// never retries at all.
const busyRetryWindow = 10 * time.Second

// retryBusy runs fn until it stops reporting BUSY, the window closes, or ctx
// ends, returning fn's own error in the first two cases.
//
// The DSN's busy_timeout already covers ordinary write contention, and this
// does not duplicate it. It exists for the one case that timeout cannot see: on
// a brand-new database several connections race to perform the
// journal_mode=WAL transition, which takes an exclusive lock, and SQLite hands
// everyone else SQLITE_BUSY *without consulting the busy handler*, so the
// timeout never applies. A concurrent first-ever open then failed outright --
// 2 openers in 40 at a concurrency of 12.
//
// That transition happens once in a database's lifetime, so this loop can only
// spin on a first-ever open; every later one takes the fast path on the first
// try. fn must be idempotent, which every caller is: CREATE TABLE IF NOT
// EXISTS, a read, and applyNext, which re-reads the version under the write
// lock.
func retryBusy(ctx context.Context, fn func() error) error {
	const (
		baseDelay = 2 * time.Millisecond
		maxDelay  = 100 * time.Millisecond
	)

	deadline := time.Now().Add(busyRetryWindow)
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil || !isBusy(err) || !time.Now().Before(deadline) {
			return err
		}

		d := baseDelay << (attempt - 1)
		if d <= 0 || d > maxDelay {
			d = maxDelay
		}
		// Equal jitter, as in internal/llm: keep half the backoff as a floor
		// and randomize the rest, so racing openers do not wake in lockstep
		// and collide again.
		d = d/2 + rand.N(d/2+1)

		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// applyNext applies, under SQLite's write lock, the first migration of ms past
// the newest version the database records, and reports the newest version
// recorded when it lets the lock go: the one it applied, or, when another
// process applied the rest while it waited, the one it found.
//
// Two things make this safe to run from several processes at once, and both are
// load-bearing. BEGIN IMMEDIATE takes the write lock at the start of the
// transaction rather than at its first write, so competing migrators serialize
// here instead of interleaving (the busy_timeout on the DSN makes the loser wait
// rather than fail). Reading the applied version INSIDE that lock is what
// picks the migration: the snapshot migrate took before the lock can be stale
// by the time we hold it.
//
// Without the pair, `make install` -- which restarts the daemon and then runs
// install-hooks -- had both processes replay the same pending migration, and the
// loser died on "duplicate column name". It is a dedicated connection rather
// than db.Begin so the raw BEGIN/COMMIT cannot be interleaved with another
// caller's statements on a pooled one.
//
// Each hold applies whichever migration is next, so a process that waited
// while a peer migrated goes on from the peer's version, rather than taking
// the lock once more for each migration its own snapshot listed only to find
// it applied: twelve openers of one new database under the race detector made
// 670 to 860 holds a round that way, and make about 80.
func applyNext(ctx context.Context, db *sql.DB, ms []Migration) (int, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("store.migrate: connection: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return 0, fmt.Errorf("store.migrate: begin: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			// best-effort unwind: every path here is already returning the
			// error that matters, and a ROLLBACK that fails means a connection
			// that is about to be closed anyway
			_, _ = conn.ExecContext(ctx, "ROLLBACK") //nolint:errcheck // see above
		}
	}()

	var applied int
	const q = "SELECT COALESCE(MAX(version), 0) FROM schema_migrations"
	if err := conn.QueryRowContext(ctx, q).Scan(&applied); err != nil {
		return 0, fmt.Errorf("store.migrate: re-read version: %w", err)
	}
	next := slices.IndexFunc(ms, func(m Migration) bool { return m.Version > applied })
	if next < 0 {
		return applied, nil // another process applied the rest while we waited for the lock
	}
	m := ms[next]

	present := false
	if m.Present != nil {
		if present, err = m.Present(ctx, conn); err != nil {
			return 0, fmt.Errorf("store.migrate: v%d: %w", m.Version, err)
		}
	}
	if !present {
		if _, err := conn.ExecContext(ctx, m.SQL); err != nil {
			return 0, fmt.Errorf("store.migrate: apply v%d: %w", m.Version, err)
		}
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (?)", m.Version); err != nil {
		return 0, fmt.Errorf("store.migrate: record v%d: %w", m.Version, err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return 0, fmt.Errorf("store.migrate: commit v%d: %w", m.Version, err)
	}
	committed = true
	return m.Version, nil
}
