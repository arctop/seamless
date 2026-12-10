-- The landing queue (repo locks' second queue; store locks_land.go): changes
-- waiting to land on the refs a repo lock guards. A session submits an entry
-- -- the ref holding its change, the change's tip and the base it was gated on,
-- and optionally its task -- to a lock; the lock's live holder takes a batch
-- (state in_batch, taken_by the holder), lands it outside Seamless, and settles
-- each entry: landed (landed_sha), ejected (reason, a closed list), or queued
-- again in its place. Settling tells the submitter once (claim_notices, kind
-- landing). No free text: a lock, a ref, commit ids, a task id, sessions, a
-- reason code and times.
--
-- One open entry (queued or in_batch) per (lock, ref), and per (lock, task)
-- when a task is named: the partial unique indexes. queued_at orders the queue
-- and a requeue keeps it; submitted_at is when the entry was first submitted.
-- A settled entry is history, deleted by the daemon's upkeep a week after it
-- settled (core.RepoLockEntryRetention).
--
-- Additive: an earlier release never reads this table. IF NOT EXISTS: a
-- database whose migration record was cut back below this one still migrates
-- forward.
CREATE TABLE IF NOT EXISTS repo_lock_entries (
    id           TEXT PRIMARY KEY,
    lock_id      TEXT NOT NULL,
    state        TEXT NOT NULL CHECK (state IN ('queued', 'in_batch', 'landed', 'ejected')),
    ref          TEXT NOT NULL,
    tip          TEXT NOT NULL,
    base         TEXT NOT NULL,
    landed_sha   TEXT NOT NULL DEFAULT '',
    reason       TEXT NOT NULL DEFAULT '',
    task_id      TEXT NOT NULL DEFAULT '',
    session_id   TEXT NOT NULL,
    taken_by     TEXT NOT NULL DEFAULT '',
    submitted_at TEXT NOT NULL,
    queued_at    TEXT NOT NULL,
    taken_at     TEXT,
    settled_at   TEXT
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_repo_lock_entries_open_ref
    ON repo_lock_entries(lock_id, ref) WHERE state IN ('queued', 'in_batch');
CREATE UNIQUE INDEX IF NOT EXISTS idx_repo_lock_entries_open_task
    ON repo_lock_entries(lock_id, task_id) WHERE state IN ('queued', 'in_batch') AND task_id <> '';
-- idx_repo_lock_entries_lock: a lock's queue in order, and its counts.
CREATE INDEX IF NOT EXISTS idx_repo_lock_entries_lock ON repo_lock_entries(lock_id, state, queued_at);
-- idx_repo_lock_entries_settled: the upkeep's prune of settled entries.
CREATE INDEX IF NOT EXISTS idx_repo_lock_entries_settled ON repo_lock_entries(settled_at) WHERE settled_at IS NOT NULL;
