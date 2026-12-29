package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/face"
)

// sessionCols is every column a session read scans (scanSession), the
// held-until column last. It reads the table by its own name, sessions, which
// the held-until subquery correlates on: a statement that aliases the table
// cannot use it.
const sessionCols = `id, name, project_slug, status, findings, claude_session_id,
	external_client, cwd, host, source, model, ambient, favorite, metadata, created_at, updated_at,
	input_tokens, cached_input_tokens, cache_creation_tokens, output_tokens, total_tokens, account,
	parent_session_id, face, ` + sessionFlagCols + `, ` + sessionHeldUntil

// The liveness rule in SQL (core.Session.LiveAsOf is the rule; these are its
// SQL form, for the readers that judge or count sessions in the database).
//
// sessionHolds lists the holds of the sessions row a statement reads, one row
// per hold with the instant it lapses (expires_at, a core.TimeFormat string, so
// text order is time order and equality is exact). A hold is a task claim,
// read as core.Task.ClaimLive reads one (an in_progress task the session
// claimed, with a lease), or a repo lock, read as core.RepoLock.HoldLive reads
// one (an active lock the session holds, with a lease), or a host lock's hold
// (a repo_lock_holds row, read as core.RepoLockHold.Live reads one; a hold
// exists only on an active lock). It is the one place
// the holds are listed: another kind of hold joins here as a UNION ALL arm,
// and every reader follows -- the held-until column each session read fills
// core.Session.HeldUntil from (sessionHeldUntil), and the rule itself
// (sessionLive).
const sessionHolds = `SELECT lease_expires_at AS expires_at FROM tasks
	WHERE claimed_by = sessions.id AND status = 'in_progress' AND lease_expires_at IS NOT NULL
	UNION ALL SELECT lease_expires_at FROM repo_locks
	WHERE holder = sessions.id AND state = 'active' AND lease_expires_at IS NOT NULL
	UNION ALL SELECT lease_expires_at FROM repo_lock_holds WHERE session_id = sessions.id`

// sessionHeldUntil is the column core.Session.HeldUntil is read from: the
// latest expiry among the session's holds, lapsed or not; NULL when it holds
// none.
const sessionHeldUntil = `(SELECT MAX(expires_at) FROM (` + sessionHolds + `))`

// sessionHoldsLive is true when the session holds something live at the bound
// instant: an expiry strictly after it, core.Session.HoldsAt's boundary and
// core.Task.ClaimLive's, so a lease lapsing exactly then keeps nothing live.
// One bind: now.
const sessionHoldsLive = `EXISTS (SELECT 1 FROM (` + sessionHolds + `) WHERE expires_at > ?)`

// sessionLive is core.Session.LiveAsOf over the sessions row a statement
// reads: active, and either updated at or after the idle cutoff or holding
// something live at now. Two binds: the cutoff (now minus the idle threshold),
// then now. The reaper expires the active rows it rejects (ExpireIdleSessions,
// and its re-check); LiveSessionCount and ProjectsWithCounts count the rows it
// accepts.
const sessionLive = `(sessions.status = 'active' AND (sessions.updated_at >= ? OR ` + sessionHoldsLive + `))`

// ErrSessionNameExists is returned by CreateSession when the name is already
// taken (sessions.name is UNIQUE). It mirrors ErrSlugExists so a caller racing
// to create a named session can tell "someone beat me to this name" (resume it)
// apart from a real database failure, instead of having to match on error text.
//
// It reads any uniqueness failure on the insert as a name collision. The table's
// other unique constraint is the id primary key, and callers mint a fresh ULID
// per call, so a PK collision cannot happen without an id-generation bug -- the
// same assumption ErrSlugExists makes.
var ErrSessionNameExists = errors.New("store: session name already exists")

// ErrSessionIdentityExists is returned when an ambient row already owns the
// same full external session id and client discriminator. It is distinct from a
// display-name collision so callers can safely converge a concurrent create on
// the existing authoritative identity.
var ErrSessionIdentityExists = errors.New("store: ambient session identity already exists")

// CreateSession inserts a session. The caller mints the ULID id; a duplicate
// name returns ErrSessionNameExists, while a duplicate authoritative ambient
// identity returns ErrSessionIdentityExists.
//
// The session's account is the restricted account the request in ctx speaks
// for (access.AccountOf) unless the caller set one: a session belongs to the
// principal that started it, whichever surface created the row, so no caller
// has to remember to stamp it. Nothing ever changes it afterwards.
//
// A restricted account's session is stored inside its namespace
// (access.QualifiedSessionName): its name and its agent's external session id
// both carry "<account>:", so no name or id it gives can collide with, or
// find, a session another principal started. Callers that report the name
// qualify it first; qualifying again here changes nothing.
func CreateSession(ctx context.Context, db *sql.DB, s core.Session) error {
	if s.Account == "" {
		s.Account = access.AccountOf(ctx)
	}
	s.Name = access.QualifiedSessionName(s.Account, s.Name)
	s.ExternalSessionID = access.QualifiedSessionName(s.Account, s.ExternalSessionID)
	meta, err := marshalMetadata(s.Metadata)
	if err != nil {
		return fmt.Errorf("store.CreateSession: %w", err)
	}
	// A session continues no other unless it names one: NULL, not "", is the
	// column's "none" (migration 039), so a row from before it reads the same.
	var parent sql.NullString
	if s.ParentSessionID != "" {
		parent = sql.NullString{String: s.ParentSessionID, Valid: true}
	}
	if s.Face == 0 {
		s.Face = pickFace(ctx, db, s.ID)
	}
	_, err = db.ExecContext(ctx, `
		INSERT INTO sessions
		    (id, name, project_slug, status, findings, claude_session_id,
		     external_client, cwd, host, source, model, ambient, metadata, created_at, updated_at, account,
		     parent_session_id, face)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		// claude_session_id column holds core.Session.ExternalSessionID (the column
		// name predates Codex; see the field's doc for the intentional mismatch).
		s.ID, s.Name, s.ProjectSlug, string(s.Status), s.Findings, s.ExternalSessionID,
		s.ExternalClient, s.CWD, s.Host, s.Source, s.Model, boolToInt(s.Ambient), meta,
		core.FormatTime(s.CreatedAt), core.FormatTime(s.UpdatedAt), s.Account, parent, int64(s.Face))
	if err != nil {
		if isUniqueViolation(err) {
			if s.Ambient && s.ExternalClient != "" && s.ExternalSessionID != "" {
				_, found, lookupErr := AmbientSessionByExternalIdentity(
					ctx, db, s.ExternalClient, s.ExternalSessionID)
				if lookupErr != nil {
					return fmt.Errorf("store.CreateSession: classify identity conflict: %w", lookupErr)
				}
				if found {
					return fmt.Errorf("store.CreateSession: %w: client %q", ErrSessionIdentityExists, s.ExternalClient)
				}
			}
			return fmt.Errorf("store.CreateSession: %w: %q", ErrSessionNameExists, s.Name)
		}
		return fmt.Errorf("store.CreateSession: %w", err)
	}
	// A session that starts has nothing to search. One created with its findings
	// (a seed, an import) enters the corpus here: no later write would index it.
	if !SessionFindingsIndexable(s.Findings) {
		return nil
	}
	if err := IndexSessionFTS(ctx, db, s); err != nil {
		return fmt.Errorf("store.CreateSession: %w", err)
	}
	return nil
}

// UpdateSession updates the mutable fields of a session (status, findings,
// metadata, project scope, updated_at) by id. The parent session is not one of
// them: CreateSession sets it once.
func UpdateSession(ctx context.Context, db *sql.DB, s core.Session) error {
	meta, err := marshalMetadata(s.Metadata)
	if err != nil {
		return fmt.Errorf("store.UpdateSession: %w", err)
	}
	res, err := db.ExecContext(ctx, `
		UPDATE sessions
		   SET project_slug = ?, status = ?, findings = ?, metadata = ?, updated_at = ?
		 WHERE id = ?`,
		s.ProjectSlug, string(s.Status), s.Findings, meta,
		core.FormatTime(s.UpdatedAt), s.ID)
	if err != nil {
		return fmt.Errorf("store.UpdateSession: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store.UpdateSession: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("store.UpdateSession: no session with id %q", s.ID)
	}
	// session_end lands findings here, so this is the main entry point for a
	// session into the search corpus; IndexSessionFTS also removes the row when
	// findings were cleared back to nothing.
	if err := IndexSessionFTS(ctx, db, s); err != nil {
		return fmt.Errorf("store.UpdateSession: %w", err)
	}
	return nil
}

// ReactivateAmbientSession resumes an ambient session by its authoritative
// external identity. The targeted UPDATE flips status back to active, re-scopes
// only when project is non-empty, and bumps recency without touching findings or
// metadata. Returning the row gives callers its actual display name, including a
// legacy pre-digest name preserved by migration 010.
//
// A move's child (parent_session_id set, migration 039) is never re-scoped: it
// is the conversation's home for good, and a resume or compact from the
// repository it left must not carry it back there. No other session has a
// parent, so every install without isolation.requests resumes as before.
func ReactivateAmbientSession(
	ctx context.Context,
	db *sql.DB,
	externalClient, externalSessionID, project string,
	now time.Time,
) (core.Session, bool, error) {
	if externalClient == "" || externalSessionID == "" {
		return core.Session{}, false, nil
	}
	sess, found, err := sessionOne(ctx, db, `
		UPDATE sessions
		   SET status = 'active',
		       project_slug = CASE WHEN ? = '' OR parent_session_id IS NOT NULL THEN project_slug ELSE ? END,
		       updated_at = ?
		 WHERE ambient = 1
		   AND external_client = ?
		   AND claude_session_id = ?
		 RETURNING `+sessionCols,
		project, project, core.FormatTime(now.UTC()), externalClient, externalSessionID)
	if err != nil {
		return core.Session{}, false, fmt.Errorf("store.ReactivateAmbientSession: %w", err)
	}
	return sess, found, nil
}

// ActiveSessionIDs reports which of the given session ids belong to a currently
// active session. It backs the MCP server's connection-binding sweep: a binding
// whose session is no longer active -- ended by the session_end tool, the
// SessionEnd hook, or the idle reaper -- is evicted. Ids absent from the result
// (unknown or non-active) are simply not set.
func ActiveSessionIDs(ctx context.Context, db *sql.DB, ids []string) (map[string]bool, error) {
	active := make(map[string]bool, len(ids))
	const chunkSize = 500 // stay well under SQLite's bound-parameter limit
	for start := 0; start < len(ids); start += chunkSize {
		chunk := ids[start:min(start+chunkSize, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := db.QueryContext(ctx, `SELECT id FROM sessions
			WHERE status = 'active' AND id IN (`+placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("store.ActiveSessionIDs: %w", err)
		}
		if err := scanIDs(rows, active); err != nil {
			return nil, fmt.Errorf("store.ActiveSessionIDs: %w", err)
		}
	}
	return active, nil
}

// scanIDs collects single-column id rows into dst, closing rows.
func scanIDs(rows *sql.Rows, dst map[string]bool) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		dst[id] = true
	}
	return rows.Err()
}

// touchEvery is how old a session's heartbeat gets before the next one is
// written. Every hook and tool call is a heartbeat, a session waiting for a
// lock makes one every few seconds, and each write waits its turn on the
// store's one writer connection. What reads updated_at counts in minutes: the
// idle threshold (gardener.session_idle_minutes) is never under one.
const touchEvery = 15 * time.Second

// heartbeatDue reports whether an active session that where matches has a heartbeat
// due at now: one older than touchEvery, or stamped later than now. It reads
// beside the writer (readHandle), so a heartbeat that has nothing to write
// waits for no one.
func heartbeatDue(ctx context.Context, db *sql.DB, now time.Time, where string, args ...any) (bool, error) {
	args = append(args, core.FormatTime(now.Add(-touchEvery).UTC()), core.FormatTime(now.UTC()))
	return sessionMatches(ctx, db, where+` AND (updated_at <= ? OR updated_at > ?)`, args...)
}

// sessionMatches reports whether an active session matches where, read beside
// the writer: the look a write makes first when it mostly has nothing to do.
func sessionMatches(ctx context.Context, db *sql.DB, where string, args ...any) (bool, error) {
	var found bool
	err := readHandle(db).QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE status = 'active' AND `+where+`)`,
		args...).Scan(&found)
	return found, err
}

// touchErr names op on err, and is nil for none.
func touchErr(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err)
}

// TouchSession heartbeats an active session by bumping its updated_at, marking it
// still-alive for the idle reaper. It only touches active sessions (the WHERE
// guard), so it never resurrects a completed or expired one, and is a no-op on an
// empty id. Callers fire it on activity (a bound MCP tool call), best-effort.
// A heartbeat younger than touchEvery is left as it is.
func TouchSession(ctx context.Context, db *sql.DB, id string, now time.Time) error {
	if id == "" {
		return nil
	}
	due, err := heartbeatDue(ctx, db, now, `id = ?`, id)
	if err != nil || !due {
		return touchErr("store.TouchSession", err)
	}
	_, err = db.ExecContext(ctx,
		`UPDATE sessions SET updated_at = ? WHERE id = ? AND status = 'active'`,
		core.FormatTime(now.UTC()), id)
	if err != nil {
		return fmt.Errorf("store.TouchSession: %w", err)
	}
	return nil
}

// TouchAmbientSession is TouchSession keyed by the full external session id and
// client discriminator. The active-only guard prevents late hook traffic from
// reviving a completed or reaped row.
func TouchAmbientSession(ctx context.Context, db *sql.DB, externalClient, externalSessionID string, now time.Time) error {
	if externalClient == "" || externalSessionID == "" {
		return nil
	}
	due, err := heartbeatDue(ctx, db, now, `ambient = 1 AND external_client = ? AND claude_session_id = ?`, externalClient, externalSessionID)
	if err != nil || !due {
		return touchErr("store.TouchAmbientSession", err)
	}
	_, err = db.ExecContext(ctx,
		`UPDATE sessions SET updated_at = ?
		  WHERE ambient = 1 AND external_client = ? AND claude_session_id = ?
		    AND status = 'active'`,
		core.FormatTime(now.UTC()), externalClient, externalSessionID)
	if err != nil {
		return fmt.Errorf("store.TouchAmbientSession: %w", err)
	}
	return nil
}

// SetSessionModel records which LLM powers an active session's agent, keyed by
// session ULID. The value is stored verbatim as the provider names it (e.g.
// "claude-fable-5"). Targeted single-column write for the same reason as
// ReactivateAmbientSession: no read-modify-write of the whole row, so it cannot
// clobber a concurrent findings/metadata update. The active-only guard keeps a
// completed/expired session's attribution frozen at what it ended with, and the
// model <> ? guard makes repeated reports of the same value free. No-op on an
// empty id or model (an agent that never learns its model is not an error), so
// a matched-zero-rows outcome is legitimate and deliberately unchecked.
func SetSessionModel(ctx context.Context, db *sql.DB, id, model string) error {
	if id == "" || model == "" {
		return nil
	}
	due, err := sessionMatches(ctx, db, `id = ? AND model <> ?`, id, model)
	if err != nil || !due {
		return touchErr("store.SetSessionModel", err)
	}
	_, err = db.ExecContext(ctx,
		`UPDATE sessions SET model = ? WHERE id = ? AND status = 'active' AND model <> ?`,
		model, id, model)
	if err != nil {
		return fmt.Errorf("store.SetSessionModel: %w", err)
	}
	return nil
}

// SetAmbientSessionModel records the model by authoritative external identity.
func SetAmbientSessionModel(ctx context.Context, db *sql.DB, externalClient, externalSessionID, model string) error {
	if externalClient == "" || externalSessionID == "" || model == "" {
		return nil
	}
	due, err := sessionMatches(ctx, db, `ambient = 1 AND external_client = ? AND claude_session_id = ? AND model <> ?`,
		externalClient, externalSessionID, model)
	if err != nil || !due {
		return touchErr("store.SetAmbientSessionModel", err)
	}
	_, err = db.ExecContext(ctx,
		`UPDATE sessions SET model = ?
		  WHERE ambient = 1 AND external_client = ? AND claude_session_id = ?
		    AND status = 'active' AND model <> ?`,
		model, externalClient, externalSessionID, model)
	if err != nil {
		return fmt.Errorf("store.SetAmbientSessionModel: %w", err)
	}
	return nil
}

// A session's token totals (the five token columns) are written by the usage
// ledger's writers alone (ledger.go: ReplaceConversationUsage,
// CreditConversationUsage), which set them to the sum of the session's ledger
// rows in the same transaction.

// UpdateAmbientFindings upserts provisional findings onto an active ambient
// session by full external identity. It backs the Codex Stop hook, which
// harvests the last agent message every turn: Codex has no SessionEnd event, so
// findings must be in place BEFORE the idle reaper expires the session.
//
// The write is TARGETED -- only findings + updated_at, never a read-modify-write
// of the whole row -- so a Stop landing between a resume's read and write cannot
// be clobbered (mirroring the ensureAmbientSession contract), and repeated Stops
// simply converge findings on the latest turn's message. The active-only + ambient
// guard means it never resurrects a completed/expired session and never touches an
// explicit session (whose findings the agent owns via session_update). Bumping
// updated_at doubles as a heartbeat. No-op on an incomplete identity or empty
// findings (a turn with nothing to harvest leaves any prior harvest intact).
// Reports whether a row was updated.
func UpdateAmbientFindings(
	ctx context.Context,
	db *sql.DB,
	externalClient, externalSessionID, findings string,
	now time.Time,
) (bool, error) {
	if externalClient == "" || externalSessionID == "" || findings == "" {
		return false, nil
	}
	res, err := db.ExecContext(ctx, `
		UPDATE sessions SET findings = ?, updated_at = ?
		 WHERE external_client = ? AND claude_session_id = ?
		   AND status = 'active' AND ambient = 1`,
		findings, core.FormatTime(now.UTC()), externalClient, externalSessionID)
	if err != nil {
		return false, fmt.Errorf("store.UpdateAmbientFindings: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store.UpdateAmbientFindings: rows affected: %w", err)
	}
	if n > 0 {
		// Codex has no SessionEnd, so for those sessions this is the only path
		// findings ever take -- without it their handoff prose would never
		// reach the corpus. Keyed by external identity, so the mirror looks the
		// id up rather than making this targeted write a transaction.
		if err := reindexSessionFTSByExternal(ctx, db, externalClient, externalSessionID); err != nil {
			return true, fmt.Errorf("store.UpdateAmbientFindings: %w", err)
		}
	}
	return n > 0, nil
}

// ExpireIdleSessions reaps the active sessions that are not live at now
// (core.Session.LiveAsOf with idle as the threshold, <= 0 falling back to
// core.SessionIdleTTL): quiet since before now minus idle, and holding no claim
// live at now. A session idle past the threshold while it holds a live claim
// stays active, and the first pass after its last lease lapses reaps it.
//
// Each reaped session flips to SessionExpired. It leaves updated_at untouched so
// the row still records when the session was last alive (the console orders and
// dates by it), which also keeps the flip idempotent: a reaped session no longer
// matches the active filter. It returns only the sessions it actually flipped
// (id + project) so the caller can release their task claims and record
// telemetry -- a session that was heartbeated, took a claim, or was gracefully
// completed between the candidate read and the flip is skipped, never falsely
// reaped. Passing updated_at unchanged means a later graceful session_end/resume
// can still upgrade the row (its guards key off completed/active, not expired).
func ExpireIdleSessions(ctx context.Context, db *sql.DB, now time.Time, idle time.Duration) ([]core.Session, error) {
	if idle <= 0 {
		idle = core.SessionIdleTTL
	}
	return expireSessions(ctx, db, now.Add(-idle), now)
}

// ExpireStaleSessions is ExpireIdleSessions for a caller holding a cutoff rather
// than a clock and a threshold: it reaps the active sessions last updated before
// cutoff that hold no claim live at the wall clock.
func ExpireStaleSessions(ctx context.Context, db *sql.DB, cutoff time.Time) ([]core.Session, error) {
	return expireSessions(ctx, db, cutoff, time.Now().UTC())
}

// expireSessions reaps the active sessions sessionLive rejects for cutoff and
// now.
func expireSessions(ctx context.Context, db *sql.DB, cutoff, now time.Time) ([]core.Session, error) {
	candidates, err := staleActiveSessions(ctx, db, cutoff, now)
	if err != nil {
		return nil, err
	}
	var reaped []core.Session
	for _, s := range candidates {
		flipped, err := expireSessionIfStillStale(ctx, db, s.ID, cutoff, now)
		if err != nil {
			return nil, err
		}
		if flipped {
			reaped = append(reaped, s)
		}
	}
	return reaped, nil
}

// expireSessionIfStillStale flips one session to expired iff it is STILL an
// active session that is not live (sessionLive) at flip time, reporting whether
// it did. The re-check closes the window between the candidate SELECT and this
// UPDATE: a heartbeat (TouchSession bumping updated_at), a claim (tasks_claim,
// or a holder's re-claim refreshing its lease) or a graceful completion (status
// leaving 'active') that lands in between wins, and the session is not reaped.
func expireSessionIfStillStale(ctx context.Context, db *sql.DB, id string, cutoff, now time.Time) (bool, error) {
	res, err := db.ExecContext(ctx,
		`UPDATE sessions SET status = 'expired'
		  WHERE id = ? AND status = 'active' AND NOT `+sessionLive,
		id, core.FormatTime(cutoff.UTC()), core.FormatTime(now.UTC()))
	if err != nil {
		return false, fmt.Errorf("store.ExpireStaleSessions: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store.ExpireStaleSessions: rows affected: %w", err)
	}
	return n == 1, nil
}

// staleActiveSessions returns the active sessions that are not live at now
// (sessionLive), oldest first -- the reap candidate set. Split out so the read
// (with its deferred Close) is done before expireSessions issues its UPDATEs.
func staleActiveSessions(ctx context.Context, db *sql.DB, cutoff, now time.Time) ([]core.Session, error) {
	rows, err := db.QueryContext(ctx, `SELECT `+sessionCols+`
		FROM sessions
		WHERE status = 'active' AND NOT `+sessionLive+`
		ORDER BY updated_at ASC`, core.FormatTime(cutoff.UTC()), core.FormatTime(now.UTC()))
	if err != nil {
		return nil, fmt.Errorf("store.staleActiveSessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var stale []core.Session
	for rows.Next() {
		s, serr := scanSession(rows)
		if serr != nil {
			return nil, fmt.Errorf("store.staleActiveSessions: %w", serr)
		}
		stale = append(stale, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.staleActiveSessions: %w", err)
	}
	return stale, nil
}

// ActiveAmbientByCWD returns the active ambient (cc/* or cx/*) sessions on one
// host whose cwd matches, most recent first. session_start consults it to link a
// freshly created explicit session to the Claude session that owns the cwd (via
// its claude_session_id), so a graceful SessionEnd can close both at once instead
// of leaving the explicit one to the idle reaper. An empty cwd matches nothing
// (no basis to link).
//
// The host is matched exactly, including the empty one: the same absolute path
// on two machines is two different working directories, and linking across them
// would hand one agent's session to another agent entirely.
func ActiveAmbientByCWD(ctx context.Context, db *sql.DB, host, cwd string) ([]core.Session, error) {
	if cwd == "" {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT `+sessionCols+`
		FROM sessions
		WHERE status = 'active' AND ambient = 1 AND host = ? AND cwd = ?
		ORDER BY updated_at DESC, id DESC`, host, cwd)
	if err != nil {
		return nil, fmt.Errorf("store.ActiveAmbientByCWD: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Session
	for rows.Next() {
		s, serr := scanSession(rows)
		if serr != nil {
			return nil, fmt.Errorf("store.ActiveAmbientByCWD: %w", serr)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ActiveAmbientByCWD: %w", err)
	}
	return out, nil
}

// SetSessionAgentProcess records which agent process owns a session: an
// agentproc identity, or "" for none. The SessionStart hook stamps it on every
// start -- startup, resume, clear and compact -- so the row always names the
// process running it NOW: a session resumed in a new process moves to that
// process, and one resumed by an older client that sends no identity drops the
// dead process it named before.
func SetSessionAgentProcess(ctx context.Context, db *sql.DB, id, proc string) error {
	res, err := db.ExecContext(ctx, `UPDATE sessions SET agent_process = ? WHERE id = ?`, proc, id)
	if err != nil {
		return fmt.Errorf("store.SetSessionAgentProcess: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store.SetSessionAgentProcess: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("store.SetSessionAgentProcess: no session with id %q", id)
	}
	return nil
}

// MoveSessionAgentProcess is SetSessionAgentProcess from the process the
// caller read, from ("" for none), to to: it changes nothing, and answers
// false, when the row names another process by now, so of two processes that
// each take over an ended one's session only the first does.
func MoveSessionAgentProcess(ctx context.Context, db *sql.DB, id, from, to string) (bool, error) {
	res, err := db.ExecContext(ctx, `UPDATE sessions SET agent_process = ? WHERE id = ? AND agent_process = ?`, to, id, from)
	if err != nil {
		return false, fmt.Errorf("store.MoveSessionAgentProcess: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store.MoveSessionAgentProcess: rows affected: %w", err)
	}
	return n > 0, nil
}

// SetSessionTreeProcess records the process tree an explicit session belongs
// to when no conversation holds it (migration 073): the key
// (access.ProcessToken.Key) of the hop of its connection's kernel-verified
// chain that the connection named as its agent process. It is the
// session's place in a family-shaped restricted account's label
// (restrictedTreeProjects) and nothing more: unlike agent_process it binds no
// connection and anchors no approval.
func SetSessionTreeProcess(ctx context.Context, db *sql.DB, id, proc string) error {
	res, err := db.ExecContext(ctx, `UPDATE sessions SET tree_process = ? WHERE id = ?`, proc, id)
	if err != nil {
		return fmt.Errorf("store.SetSessionTreeProcess: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store.SetSessionTreeProcess: rows affected: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("store.SetSessionTreeProcess: no session with id %q", id)
	}
	return nil
}

// ActiveAmbientByAgentProcess returns the active ambient (cc/* or cx/*) sessions
// on one host that the given agent process owns, most recent first. It is how an
// MCP connection finds the session its own agent's SessionStart hook created:
// both name the same process. An empty identity matches nothing.
//
// The caller decides what more than one row means; it is not resolved here. A
// Claude Code process runs one session at a time and ends the old one on
// /clear or /resume, so two rows are a process hosting several live sessions,
// and a tool call from it cannot be pinned to either.
func ActiveAmbientByAgentProcess(ctx context.Context, db *sql.DB, host, proc string) ([]core.Session, error) {
	if proc == "" {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT `+sessionCols+`
		FROM sessions
		WHERE status = 'active' AND ambient = 1 AND host = ? AND agent_process = ?
		ORDER BY updated_at DESC, id DESC`, host, proc)
	if err != nil {
		return nil, fmt.Errorf("store.ActiveAmbientByAgentProcess: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Session
	for rows.Next() {
		s, serr := scanSession(rows)
		if serr != nil {
			return nil, fmt.Errorf("store.ActiveAmbientByAgentProcess: %w", serr)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ActiveAmbientByAgentProcess: %w", err)
	}
	return out, nil
}

// ReviveExpiredAgentSession reactivates the ambient session the idle reaper
// expired while the agent process that owns it was still alive. The reaper's TTL
// is a guess that a quiet session is dead (a crashed agent sends no SessionEnd);
// a tool call naming the same live process disproves it, and without the revival
// an agent back from a long pause would lose its process binding until its next
// SessionStart. Only EXPIRED rows qualify: a completed session was ended on
// purpose -- by the agent's session_end or the client's SessionEnd -- and is not
// reopened behind anyone's back. More than one expired candidate is a process
// that ran several sessions at once and revives nothing.
//
// The header naming the process is the client's own claim, and the revival is
// a write, so it reopens only a session the caller in ctx may act in: one the
// same principal started (access.SessionAccountOK) -- a restricted account's
// own, or for the owner, background work and every call with peer_auth off a
// session no restricted account started. Another principal's row is not a
// candidate at all, so it is filtered before the candidates are counted: a
// process runs as one OS account, so such a row is never this process's
// second session, and a forged stamp can neither be reopened nor make the
// caller's own revival ambiguous. The one candidate must also lie where the
// caller may place a session (access.Writable), or in a project the owner has
// locked (access.Locked: the owner's own session there revives as before and
// binds nothing until a lease opens it). A restricted account's session in a
// project it no longer reaches -- made confidential, sealed or locked since --
// stays expired.
//
// found is false when there was nothing to revive, including when a concurrent
// call revived the row first (the UPDATE re-checks the status and project).
func ReviveExpiredAgentSession(ctx context.Context, db *sql.DB, host, proc string, now time.Time) (core.Session, bool, error) {
	if proc == "" {
		return core.Session{}, false, nil
	}
	candidates, err := expiredAgentSessions(ctx, db, host, proc, access.AccountOf(ctx))
	if err != nil {
		return core.Session{}, false, fmt.Errorf("store.ReviveExpiredAgentSession: %w", err)
	}
	if len(candidates) != 1 {
		return core.Session{}, false, nil
	}
	c := candidates[0]
	if !access.Writable(ctx, c.project) && !access.Locked(ctx, c.project) {
		return core.Session{}, false, nil
	}
	sess, found, err := sessionOne(ctx, db, `
		UPDATE sessions SET status = 'active', updated_at = ?
		 WHERE id = ? AND status = 'expired' AND project_slug = ?
		 RETURNING `+sessionCols,
		core.FormatTime(now.UTC()), c.id, c.project)
	if err != nil {
		return core.Session{}, false, fmt.Errorf("store.ReviveExpiredAgentSession: %w", err)
	}
	return sess, found, nil
}

// expiredAgentCandidate is one session ReviveExpiredAgentSession could reopen.
type expiredAgentCandidate struct{ id, project string }

// expiredAgentSessions returns up to two expired ambient sessions on host that
// proc is stamped on and account started ("" the owner's): two are enough to
// tell one candidate from several. The rows are closed before it returns, so
// the caller's UPDATE never waits on this read's connection.
func expiredAgentSessions(ctx context.Context, db *sql.DB, host, proc, account string) ([]expiredAgentCandidate, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, project_slug FROM sessions
		WHERE status = 'expired' AND ambient = 1 AND host = ? AND agent_process = ? AND account = ?
		LIMIT 2`, host, proc, account)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []expiredAgentCandidate
	for rows.Next() {
		var c expiredAgentCandidate
		if err := rows.Scan(&c.id, &c.project); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ActiveSessionsByExternalIdentity returns every active session -- the ambient
// cc/* or cx/* plus any explicit session_start that linked to it -- stamped with
// the same full external id and client discriminator, ambient first. A graceful
// SessionEnd uses it to close only the issuing client's session family.
//
// It reads through the read pool (readHandle), as AmbientSessionByExternalIdentity
// does: under peer_auth every hook judges the sessions its id names, Bash's
// pre-tool-use within its 500 ms, and must not wait for a write on the writer.
func ActiveSessionsByExternalIdentity(
	ctx context.Context,
	db *sql.DB,
	externalClient, externalSessionID string,
) ([]core.Session, error) {
	if externalClient == "" || externalSessionID == "" {
		return nil, nil
	}
	rows, err := readHandle(db).QueryContext(ctx, `SELECT `+sessionCols+`
		FROM sessions
		WHERE status = 'active' AND external_client = ? AND claude_session_id = ?
		ORDER BY ambient DESC, updated_at DESC, id DESC`, externalClient, externalSessionID)
	if err != nil {
		return nil, fmt.Errorf("store.ActiveSessionsByExternalIdentity: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Session
	for rows.Next() {
		s, serr := scanSession(rows)
		if serr != nil {
			return nil, fmt.Errorf("store.ActiveSessionsByExternalIdentity: %w", serr)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store.ActiveSessionsByExternalIdentity: %w", err)
	}
	return out, nil
}

// SessionByID returns the session with the given id. found is false when absent.
func SessionByID(ctx context.Context, db *sql.DB, id string) (core.Session, bool, error) {
	return sessionOne(ctx, db, `SELECT `+sessionCols+` FROM sessions WHERE id = ? LIMIT 1`, id)
}

// SessionByName returns the session with the given (unique) name. found is false
// when absent.
//
// The name is read inside the namespace of the caller in ctx
// (access.QualifySessionName): a restricted account's "sess/x" is its own
// "<account>:sess/x", never the owner's "sess/x", so a name another principal
// holds reads exactly like a free one. The owner, background work and every
// call with peer_auth off look the name up as given.
func SessionByName(ctx context.Context, db *sql.DB, name string) (core.Session, bool, error) {
	return sessionOne(ctx, db, `SELECT `+sessionCols+` FROM sessions WHERE name = ? LIMIT 1`,
		access.QualifySessionName(ctx, name))
}

// SessionByStoredName returns the session stored under name exactly, whoever
// started it: no namespace is applied, so a restricted account's call finds
// the owner's "sess/x" and another account's "<account>:sess/x" by those
// names. It is for the one caller that may address another principal's
// session by name, the board's direct addressing (plan dispatcher-hub,
// DA-T5), which judges the session it finds before using it; every other
// lookup by name is SessionByName's.
func SessionByStoredName(ctx context.Context, db *sql.DB, name string) (core.Session, bool, error) {
	return sessionOne(ctx, db, `SELECT `+sessionCols+` FROM sessions WHERE name = ? LIMIT 1`, name)
}

// AmbientSessionByExternalIdentity resolves the authoritative ambient row for
// a client-issued session id. Display names are deliberately absent from the
// predicate so legacy and digest-suffixed names behave identically.
//
// It reads through the read pool (readHandle): every hook looks its
// conversation's row up, Bash's pre-tool-use within its 500 ms, and must not
// wait for a write on the writer. A caller that just created or changed the
// row committed it first, so the read sees it.
func AmbientSessionByExternalIdentity(
	ctx context.Context,
	db *sql.DB,
	externalClient, externalSessionID string,
) (core.Session, bool, error) {
	if externalClient == "" || externalSessionID == "" {
		return core.Session{}, false, nil
	}
	sess, found, err := sessionOne(ctx, readHandle(db), `SELECT `+sessionCols+` FROM sessions
		WHERE ambient = 1 AND external_client = ? AND claude_session_id = ? LIMIT 1`,
		externalClient, externalSessionID)
	if err != nil {
		return core.Session{}, false, fmt.Errorf("store.AmbientSessionByExternalIdentity: %w", err)
	}
	return sess, found, nil
}

// RecentFindings returns ended sessions with meaningful findings visible to a
// project, most recent first: the project's own sessions. A project-bound
// caller reads no project-less session (CanReadSession), and for the
// project-less caller ("") its own are exactly those, when it may read them
// at all (ReadsUnboundSessions: never a restricted account). It backs the
// briefing's "recent findings" section, so it excludes both blank findings and
// the core.FindingNoSummary sentinel (a session that ended with nothing to
// harvest) -- a content-free line is not worth an agent's context.
//
// "Ended" is completed OR reaper-expired-while-ambient. A Codex ambient session
// has no SessionEnd event (design D5): the Stop hook harvests findings onto the
// live row and the idle reaper flips it to 'expired', so requiring 'completed'
// would hide every Codex session's findings. Restricting the expired arm to
// ambient rows keeps this exact: a CC ambient session only ever gains findings at
// SessionEnd (which also sets 'completed'), so no CC row is active-with-findings
// to be reaped, and a crashed explicit session (ambient = 0) still does not
// surface -- the set added here is precisely Codex's reaper-ended sessions.
//
// A session whose findings are only a metadata-only line of the record
// routing (isolation.requests: a move's pointer, the not-recorded line;
// sessions_record.go) is skipped the same way: it says where a record went, or
// why none was kept, and nothing more.
func RecentFindings(ctx context.Context, db *sql.DB, project string, limit int) ([]core.Session, error) {
	if limit <= 0 {
		limit = 3
	}
	if project == "" && !ReadsUnboundSessions(ctx, "") {
		return nil, nil
	}
	args := make([]any, 0, len(recordLineShapes)+3)
	args = append(args, core.FindingNoSummary)
	args = append(args, recordLineShapes...)
	args = append(args, project, limit)
	rows, err := readHandle(db).QueryContext(ctx, `SELECT `+sessionCols+`
		FROM sessions
		WHERE (status = 'completed' OR (status = 'expired' AND ambient = 1))
		  AND findings <> '' AND findings <> ?`+recordLineFilter+`
		  AND project_slug = ?
		ORDER BY updated_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.RecentFindings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []core.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("store.RecentFindings: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// LatestSessionProject returns the project of the most recently updated session
// that has one -- the project the owner's agents worked in last -- or "" when
// no session names a project. It is the console's default for "which project"
// questions, such as the Settings briefing preview.
func LatestSessionProject(ctx context.Context, db *sql.DB) (string, error) {
	var project string
	err := db.QueryRowContext(ctx, `SELECT project_slug FROM sessions
		WHERE project_slug <> ''
		ORDER BY updated_at DESC, id DESC LIMIT 1`).Scan(&project)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("store.LatestSessionProject: %w", err)
	}
	return project, nil
}

// ListSessions returns sessions newest-updated first, optionally filtered by
// status and to those updated since a cutoff (a zero `since` means all time),
// capped at limit (default 100). It backs the console Sessions list, and the
// live lists that read it with the idle cutoff and confirm each row with
// core.Session.LiveAsOf.
//
// The cutoff keeps every active session that holds a claim live at the wall
// clock as well, however long ago it was last updated: such a session is live
// (core.Session.LiveAsOf), so a list of the recent ones must not drop it.
func ListSessions(ctx context.Context, db *sql.DB, status core.SessionStatus, since time.Time, limit int) ([]core.Session, error) {
	return ListSessionsWhere(ctx, db, SessionFilter{Status: status, Since: since, Limit: limit})
}

// SessionFilter narrows ListSessionsWhere. The zero value lists every session,
// the newest 100.
type SessionFilter struct {
	// Status keeps one status; "" keeps all.
	Status core.SessionStatus
	// State keeps the sessions in one state (SessionStateAt), judged at the
	// wall clock with Idle as the threshold (<= 0 is core.SessionIdleTTL);
	// "" keeps all.
	State SessionState
	Idle  time.Duration
	// Since keeps the sessions updated since then, as ListSessions reads it;
	// zero means all time.
	Since time.Time
	// CreatedFrom and CreatedTo keep the sessions created in [CreatedFrom,
	// CreatedTo), each bound applied when it is set: the console's day view.
	CreatedFrom, CreatedTo time.Time
	// Flagged keeps only flagged sessions, and Verdict (one of
	// core.FlagVerdicts, implying Flagged) only those with that verdict.
	Flagged bool
	Verdict core.SessionVerdict
	// ByProject keeps only the sessions of Project, "" being the global
	// scope's; without it Project is ignored and every project is listed.
	ByProject bool
	Project   string
	// Retained keeps the sessions that left a durable artifact behind, or
	// those that kept nothing (SessionRetained); "" keeps both.
	Retained SessionRetained
	// Query keeps the sessions whose name, project, findings or id hold
	// every whitespace-separated term of it (SessionTerms), "" keeping all.
	Query string
	// Limit caps the rows (default 100).
	Limit int
}

// SessionRetained is SessionFilter.Retained: whether a session retained
// knowledge by GetSessionCoverage's covered-ness test, non-empty findings or
// a written memory or note or a recorded trial.
type SessionRetained string

// The SessionFilter.Retained values.
const (
	SessionRetainedAny SessionRetained = ""
	SessionRetainedYes SessionRetained = "yes" // left a durable artifact behind
	SessionRetainedNo  SessionRetained = "no"  // kept nothing
)

// sessionArtifact is the event half of the covered-ness test over the
// sessions row a statement reads (GetSessionCoverage's kinds): it wrote a
// memory or a note, or recorded a trial. Three binds: the kinds.
const sessionArtifact = `EXISTS (SELECT 1 FROM events e WHERE e.session_id = sessions.id AND e.kind IN (?, ?, ?))`

// sessionSearched is the text a SessionFilter.Query term is looked for in,
// lowercased: the session's name, project, findings and id.
const sessionSearched = `lower(name || ' ' || project_slug || ' ' || findings || ' ' || id)`

// SessionTerms splits a search into the terms SessionFilter.Query keeps a
// session by, lowercased: each must appear in its name, project, findings
// or id. The fold is Go's, the column's is SQLite's lower(), which folds
// ASCII letters only, so a term matches other letters only in the case it
// is typed in.
func SessionTerms(q string) []string {
	return strings.Fields(strings.ToLower(q))
}

// where is the filter as a WHERE clause ("" for none) and its binds, for
// the statements that read the sessions table by its own name. now is the
// instant a claim's lease is judged at.
func (f SessionFilter) where(now time.Time) (string, []any) {
	var conds []string
	var args []any
	add := func(cond string, vals ...any) {
		conds = append(conds, cond)
		args = append(args, vals...)
	}
	if f.Status != "" {
		add(`status = ?`, string(f.Status))
	}
	if f.State != "" {
		cond, vals := f.state(now)
		add(cond, vals...)
	}
	if !f.Since.IsZero() {
		add(`(updated_at >= ? OR (status = 'active' AND `+sessionHoldsLive+`))`,
			core.FormatTime(f.Since), core.FormatTime(now))
	}
	if !f.CreatedFrom.IsZero() {
		add(`created_at >= ?`, core.FormatTime(f.CreatedFrom))
	}
	if !f.CreatedTo.IsZero() {
		add(`created_at < ?`, core.FormatTime(f.CreatedTo))
	}
	switch {
	case f.Verdict != "":
		add(`verdict = ?`, string(f.Verdict))
	case f.Flagged:
		add(`verdict IS NOT NULL`)
	}
	if f.ByProject {
		add(`project_slug = ?`, f.Project)
	}
	kinds := []any{string(core.EventMemoryWritten), string(core.EventNoteWritten), string(core.EventTrialRecorded)}
	switch f.Retained {
	case SessionRetainedYes:
		add(`(findings <> '' OR `+sessionArtifact+`)`, kinds...)
	case SessionRetainedNo:
		add(`(findings = '' AND NOT `+sessionArtifact+`)`, kinds...)
	}
	for _, term := range SessionTerms(f.Query) {
		add(`instr(`+sessionSearched+`, ?) > 0`, term)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// CountSessionsWhere counts every session the filter keeps, its Limit
// aside: the N of a list that shows the newest Limit of them.
func CountSessionsWhere(ctx context.Context, db *sql.DB, f SessionFilter) (int, error) {
	where, args := f.where(time.Now().UTC())
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`+where, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("store.CountSessionsWhere: %w", err)
	}
	return n, nil
}

// ListSessionsWhere is ListSessions with the whole filter: the console's
// Sessions list, its filters and its search.
func ListSessionsWhere(ctx context.Context, db *sql.DB, f SessionFilter) ([]core.Session, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	where, args := f.where(time.Now().UTC())
	query := `SELECT ` + sessionCols + ` FROM sessions` + where + ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store.ListSessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("store.ListSessions: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// sessionClaimChunk bounds the session ids one ClaimsHeldBy statement binds.
const sessionClaimChunk = 500

// ClaimsHeldBy returns the in-progress tasks each of the given sessions
// claimed, keyed by session ULID, each list oldest-created first (ties by
// id, TasksClaimedBy's order): TasksClaimedBy's rows that are still in
// progress, for a whole list of sessions in one statement per chunk rather
// than one per session. A lease may have lapsed: the caller judges each
// with core.Task.ClaimLive. A session holding none is absent, and an id that
// is not ULID-shaped (TasksClaimedBy's guard) is skipped, never matched.
func ClaimsHeldBy(ctx context.Context, db *sql.DB, sessionIDs []string) (map[string][]core.Task, error) {
	ids := slices.DeleteFunc(slices.Clone(sessionIDs), func(id string) bool { return !LooksLikeSessionULID(id) })
	slices.Sort(ids)
	ids = slices.Compact(ids)
	out := map[string][]core.Task{}
	for chunk := range slices.Chunk(ids, sessionClaimChunk) {
		rows, err := db.QueryContext(ctx, `SELECT `+taskCols+` FROM tasks
			WHERE claimed_by IN (`+placeholders(len(chunk))+`) AND status = ?
			ORDER BY created_at ASC, id ASC`, append(anySlice(chunk), string(core.TaskInProgress))...)
		if err != nil {
			return nil, fmt.Errorf("store.ClaimsHeldBy: %w", err)
		}
		tasks, err := scanTasksWithDeps(ctx, db, rows)
		if err != nil {
			return nil, fmt.Errorf("store.ClaimsHeldBy: %w", err)
		}
		for _, t := range tasks {
			out[t.ClaimedBy] = append(out[t.ClaimedBy], t)
		}
	}
	return out, nil
}

// SessionFirstPrompts returns each of the given sessions' first prompt with
// words in it, of its whole life, keyed by session id; a session with none, or
// one the handle does not hold, is absent. The prompt-bearing events are
// DiaryFirstPrompts' (diaryPromptKinds, the prompt payload key, eventPrompt and
// promptHasWords), and so is the walk: each session's own events from its
// start (idx_events_session, +kind keeping the kind index out), stopping at
// its first prompt with words, where DiaryFirstPrompts walks a day's. A list
// of sessions costs a few rows each, however many prompts the log holds.
func SessionFirstPrompts(ctx context.Context, db *sql.DB, sessionIDs []string) (map[string]string, error) {
	ids := slices.DeleteFunc(slices.Clone(sessionIDs), func(id string) bool { return id == "" })
	slices.Sort(ids)
	ids = slices.Compact(ids)
	kinds := make([]any, len(diaryPromptKinds))
	for i, k := range diaryPromptKinds {
		kinds[i] = string(k)
	}
	out := map[string]string{}
	for chunk := range slices.Chunk(ids, sessionClaimChunk) {
		rows, err := db.QueryContext(ctx, `SELECT s.id, COALESCE((SELECT `+eventPrompt+` FROM events e
			 WHERE e.session_id = s.id AND +e.kind IN (`+placeholders(len(kinds))+`)
			   AND instr(e.payload, '"prompt":') > 0 AND `+promptHasWords+`
			 ORDER BY e.ts, e.id LIMIT 1), '')
			FROM sessions s WHERE s.id IN (`+placeholders(len(chunk))+`)`,
			append(slices.Clone(kinds), anySlice(chunk)...)...)
		if err != nil {
			return nil, fmt.Errorf("store.SessionFirstPrompts: %w", err)
		}
		if err := scanSessionPrompts(rows, out); err != nil {
			return nil, fmt.Errorf("store.SessionFirstPrompts: %w", err)
		}
	}
	return out, nil
}

// scanSessionPrompts scans SessionFirstPrompts' and DiaryFirstPrompts' rows into
// out, each session's prompt when it has words, closing rows.
func scanSessionPrompts(rows *sql.Rows, out map[string]string) error {
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, prompt string
		if err := rows.Scan(&id, &prompt); err != nil {
			return fmt.Errorf("scan: %w", err)
		}
		if strings.TrimSpace(prompt) != "" {
			out[id] = prompt
		}
	}
	return rows.Err()
}

// LiveSessionCount counts the sessions live right now (core.Session.LiveAsOf,
// in SQL: sessionLive): active, and heartbeating on or after the cutoff or
// holding a claim live at the wall clock -- the same rule as ProjectsWithCounts'
// live column and the reaper's. It backs the console's Now nav badge and the
// automatic-update idle gate, so it is one scalar query, safe on every page load.
func LiveSessionCount(ctx context.Context, db *sql.DB, cutoff time.Time) (int, error) {
	var n int
	err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions WHERE `+sessionLive,
		core.FormatTime(cutoff), core.FormatTime(time.Now().UTC())).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store.LiveSessionCount: %w", err)
	}
	return n, nil
}

// LatestActiveAmbientSessionForProject returns the most recently updated active
// ambient (cc/* or cx/*) session in the given project, updated within the window, or
// found=false when none. It backs the MCP write-scope fallback: an agent that
// writes without calling session_start inherits its project's ambient session's
// provenance. A non-positive within disables the recency filter. Scoping to a
// single project is what prevents cross-agent bleed -- see ActiveAmbientProjects.
//
// scope narrows the candidates (see AmbientScope); a scope with no Host spans
// every machine, which is what lets a caller widen its search after finding
// nothing on its own.
func LatestActiveAmbientSessionForProject(ctx context.Context, db *sql.DB, scope AmbientScope, project string, within time.Duration) (core.Session, bool, error) {
	query, args := scope.where(`SELECT `+sessionCols+` FROM sessions
		WHERE status = 'active' AND ambient = 1 AND project_slug = ?`, []any{project})
	if within > 0 {
		query += ` AND updated_at >= ?`
		args = append(args, core.FormatTime(time.Now().UTC().Add(-within)))
	}
	query += ` ORDER BY updated_at DESC, id DESC LIMIT 1`
	return sessionOne(ctx, db, query, args...)
}

// AmbientScope narrows the ambient-fallback lookups (ActiveAmbientProjects,
// LatestActiveAmbientSessionForProject, ActiveAmbientSessionsForProject) -- the
// inference an MCP call falls back to when its connection is bound to nothing.
type AmbientScope struct {
	// Host narrows the candidates to one machine; "" means every host (the filter
	// is absent, not a match on the unnamed bucket).
	Host string
	// Caller is the calling agent's process identity (internal/agentproc), when
	// it named one. A session stamped with a DIFFERENT process belongs to another
	// agent and is never a candidate: a caller that identified itself is not
	// guessed into someone else's session -- which, once its own session has
	// ended, would otherwise be exactly what the sole-ambient inference picks.
	// Unstamped sessions (older clients) stay candidates, as before identities
	// existed.
	Caller string
}

// where appends the scope's filters to a sessions query.
func (a AmbientScope) where(query string, args []any) (string, []any) {
	if a.Host != "" {
		query += ` AND host = ?`
		args = append(args, a.Host)
	}
	if a.Caller != "" {
		query += ` AND (agent_process = '' OR agent_process = ?)`
		args = append(args, a.Caller)
	}
	return query, args
}

// ActiveAmbientProjects returns the distinct project slugs that have at least one
// active ambient (cc/* or cx/*) session updated within the window, ordered by each
// project's most recent activity. The MCP fallback consults it to tell a safe
// single-project inference (len 1) from the ambiguous concurrent-agent case
// (len > 1, agents in different repos) where guessing would bleed a write into
// the wrong project. A non-positive within disables the recency filter. The
// global scope is reported as the empty string, distinct from any named project.
//
// scope narrows the candidates to one machine and away from other agents' sessions
// (see AmbientScope).
func ActiveAmbientProjects(ctx context.Context, db *sql.DB, scope AmbientScope, within time.Duration) ([]string, error) {
	query, args := scope.where(`SELECT project_slug FROM sessions
		WHERE status = 'active' AND ambient = 1`, nil)
	if within > 0 {
		query += ` AND updated_at >= ?`
		args = append(args, core.FormatTime(time.Now().UTC().Add(-within)))
	}
	query += ` GROUP BY project_slug ORDER BY MAX(updated_at) DESC`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store.ActiveAmbientProjects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, fmt.Errorf("store.ActiveAmbientProjects: %w", err)
		}
		out = append(out, slug)
	}
	return out, rows.Err()
}

// ActiveAmbientSessionsForProject returns every active ambient (cc/* or cx/*) session in
// the given project updated within the window, most recent first. resolveSession
// uses it to refuse targeting a session by inference when more than one same-
// project ambient could be the one meant -- two agents in the same repo -- so a
// session_update/end without an explicit id can't complete a sibling's session.
// A non-positive within disables the recency filter. scope narrows the
// candidates (see AmbientScope).
func ActiveAmbientSessionsForProject(ctx context.Context, db *sql.DB, scope AmbientScope, project string, within time.Duration) ([]core.Session, error) {
	query, args := scope.where(`SELECT `+sessionCols+` FROM sessions
		WHERE status = 'active' AND ambient = 1 AND project_slug = ?`, []any{project})
	if within > 0 {
		query += ` AND updated_at >= ?`
		args = append(args, core.FormatTime(time.Now().UTC().Add(-within)))
	}
	query += ` ORDER BY updated_at DESC, id DESC`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store.ActiveAmbientSessionsForProject: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("store.ActiveAmbientSessionsForProject: %w", err)
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// SiblingFindings returns the most recent ended sessions with meaningful findings
// across the given sibling projects, newest first, capped at limit. It backs the
// briefing's "Sibling projects" section, so -- like RecentFindings -- it excludes
// blank findings and the core.FindingNoSummary sentinel, and treats a
// reaper-expired ambient session as ended so Codex's SessionEnd-less sessions
// surface too (see RecentFindings for why the expired arm is ambient-only, and
// for the metadata-only lines it skips as well). An empty slugs slice yields
// no results.
func SiblingFindings(ctx context.Context, db *sql.DB, slugs []string, limit int) ([]core.Session, error) {
	if len(slugs) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 2
	}
	args := make([]any, 0, len(slugs)+len(recordLineShapes)+2)
	args = append(args, core.FindingNoSummary)
	args = append(args, recordLineShapes...)
	for _, s := range slugs {
		args = append(args, s)
	}
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, `SELECT `+sessionCols+`
		FROM sessions
		WHERE (status = 'completed' OR (status = 'expired' AND ambient = 1))
		  AND findings <> '' AND findings <> ?`+recordLineFilter+`
		  AND project_slug IN (`+placeholders(len(slugs))+`)
		ORDER BY updated_at DESC, id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("store.SiblingFindings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("store.SiblingFindings: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func sessionOne(ctx context.Context, db *sql.DB, query string, args ...any) (core.Session, bool, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return core.Session{}, false, fmt.Errorf("store: session query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return core.Session{}, false, rows.Err()
	}
	s, err := scanSession(rows)
	if err != nil {
		return core.Session{}, false, fmt.Errorf("store: scan session: %w", err)
	}
	return s, true, nil
}

func scanSession(rows interface{ Scan(dest ...any) error }) (core.Session, error) {
	var (
		s                core.Session
		status, meta     string
		ambient          int
		created, updated string
		parent, held     sql.NullString
		flag             sessionFlagScan
		faceN            int64
	)
	if err := rows.Scan(
		&s.ID, &s.Name, &s.ProjectSlug, &status, &s.Findings, &s.ExternalSessionID,
		&s.ExternalClient, &s.CWD, &s.Host, &s.Source, &s.Model, &ambient, &s.Favorite, &meta, &created, &updated,
		&s.Tokens.Input, &s.Tokens.Cached, &s.Tokens.CacheCreation, &s.Tokens.Output, &s.Tokens.Total, &s.Account,
		&parent, &faceN, &flag.path, &flag.verdict, &flag.reason, &flag.flaggedAt, &flag.copy, &flag.bytes, &flag.copiedAt,
		&held,
	); err != nil {
		return core.Session{}, err
	}
	if err := flag.apply(&s); err != nil {
		return core.Session{}, err
	}
	if held.Valid {
		until, err := core.ParseTime(held.String)
		if err != nil {
			return core.Session{}, fmt.Errorf("held until: %w", err)
		}
		s.HeldUntil = &until
	}
	s.ParentSessionID = parent.String
	s.Face = uint32(faceN)
	s.Status = core.SessionStatus(status)
	s.Ambient = ambient != 0
	if meta != "" && meta != "{}" {
		if err := json.Unmarshal([]byte(meta), &s.Metadata); err != nil {
			return core.Session{}, fmt.Errorf("metadata: %w", err)
		}
	}
	var err error
	if s.CreatedAt, err = core.ParseTime(created); err != nil {
		return core.Session{}, fmt.Errorf("created_at: %w", err)
	}
	if s.UpdatedAt, err = core.ParseTime(updated); err != nil {
		return core.Session{}, fmt.Errorf("updated_at: %w", err)
	}
	return s, nil
}

// marshalMetadata serializes a metadata map to a JSON object string ("{}" when
// empty), matching the sessions.metadata column default.
func marshalMetadata(m map[string]any) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal metadata: %w", err)
	}
	return string(b), nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// faceRoom is how many open sessions a new session's face is chosen to look
// unlike: the ones last heard from.
const faceRoom = 48

// pickFace chooses a new session's face (internal/face): unlike the faces of
// the sessions open now. Its random numbers are drawn from the session's id,
// which is random itself, so the same ids started in the same order draw the
// same faces: a fixture seeded twice comes out row for row the same.
func pickFace(ctx context.Context, db *sql.DB, id string) uint32 {
	rnd := rand.New(rand.NewChaCha8(sha256.Sum256([]byte(id))))
	return face.Pick(openFaces(ctx, db), rnd.Uint32)
}

// openFaces is the faces of the sessions open now, the last heard from first,
// at most faceRoom of them: the one each has stored, or, for a session from
// before faces were stored, the one its id picks, which is the face it is
// drawn with. A read that fails answers none: it costs a newcomer the
// comparison, never its session.
func openFaces(ctx context.Context, db *sql.DB) []uint32 {
	var faces []uint32
	rows, err := db.QueryContext(ctx,
		`SELECT id, face FROM sessions WHERE status = 'active' ORDER BY updated_at DESC, id DESC LIMIT ?`, faceRoom)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id string
			n  int64
		)
		if rows.Scan(&id, &n) != nil {
			continue
		}
		if n == 0 {
			n = int64(face.FromString(id))
		}
		faces = append(faces, uint32(n))
	}
	if rows.Err() != nil {
		return nil
	}
	return faces
}
