-- A lock's holds and places belong to a run, not only to a session. `seam lock
-- run` holds a lock around one command, and one agent session may start
-- several at once (two test gates in the background, say). Keyed by session
-- alone they shared one hold and one place: when it reached the front both
-- commands ran in one slot, and the first to end released the lock under the
-- other. run_id is the run that took the hold or the place, an id the run
-- mints; '' is the session's own (locks_acquire, `seam lock acquire`), which
-- is every row an earlier release wrote.
--
--   repo_locks.holder_run     a repo lock's one hold: the run it belongs to
--   repo_lock_holds.run_id    a host lock's holds, one row per (session, run)
--   repo_lock_waiters.run_id  the queues, one place per (session, run)
--
-- SQLite cannot widen a UNIQUE constraint in place, so the two tables are
-- recreated and their rows copied over (as migration 063 did for a CHECK), the
-- waiters in rowid order, which breaks a tie in the queue. Nothing references
-- either table (no foreign key, trigger or view). No free text: a run is an id.
--
-- An earlier release runs on this schema unchanged: it names its columns, and
-- the rows it writes are a session's own ('').
ALTER TABLE repo_locks ADD COLUMN holder_run TEXT NOT NULL DEFAULT '';

CREATE TABLE repo_lock_holds_new (
    lock_id          TEXT NOT NULL,
    session_id       TEXT NOT NULL,
    held_since       TEXT NOT NULL,
    lease_expires_at TEXT NOT NULL,
    run_id           TEXT NOT NULL DEFAULT '',
    UNIQUE (lock_id, session_id, run_id)
);
INSERT INTO repo_lock_holds_new (lock_id, session_id, held_since, lease_expires_at)
    SELECT lock_id, session_id, held_since, lease_expires_at FROM repo_lock_holds ORDER BY rowid;
DROP TABLE repo_lock_holds;
ALTER TABLE repo_lock_holds_new RENAME TO repo_lock_holds;
CREATE INDEX IF NOT EXISTS idx_repo_lock_holds_session ON repo_lock_holds(session_id);

CREATE TABLE repo_lock_waiters_new (
    lock_id     TEXT NOT NULL,
    session_id  TEXT NOT NULL,
    queued_at   TEXT NOT NULL,
    place_until TEXT NOT NULL,
    run_id      TEXT NOT NULL DEFAULT '',
    UNIQUE (lock_id, session_id, run_id)
);
INSERT INTO repo_lock_waiters_new (lock_id, session_id, queued_at, place_until)
    SELECT lock_id, session_id, queued_at, place_until FROM repo_lock_waiters ORDER BY rowid;
DROP TABLE repo_lock_waiters;
ALTER TABLE repo_lock_waiters_new RENAME TO repo_lock_waiters;
CREATE INDEX IF NOT EXISTS idx_repo_lock_waiters_session ON repo_lock_waiters(session_id);
