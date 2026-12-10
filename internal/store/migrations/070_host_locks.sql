-- Host locks (repo locks' second kind; store locks_host.go): a lock on a
-- machine rather than on a repository's refs, for a job that saturates the
-- machine whichever repository runs it -- a full test gate, say. It is keyed by
-- the machine's name and the lock's name ("HOST example-host gate"), guards no
-- refs, and may let several sessions hold it at once (slots).
--
-- repo_locks gains its kind ('repo' for every lock an earlier release made),
-- the host a host lock belongs to ('' for a repo lock) and its slots (1 for a
-- repo lock, which one session holds). A host lock answers to no alias: it is
-- found by (host, name), which idx_repo_locks_host makes unique, so two
-- declarations of one machine's lock of one name are one lock.
--
-- repo_lock_holds: a host lock's holds, one row per holding session, since a
-- host lock may have several. held_since is when the hold began (a heartbeat
-- keeps it) and lease_expires_at when it lapses unless its holder asks again;
-- a hold is live only while lease_expires_at > now (core.RepoLockHold.Live,
-- Task.ClaimLive's rule). A lapsed row is still its holder's until another
-- session takes a slot, which deletes it and tells its holder (the lapsed hold
-- of a repo lock is taken over the same way). A repo lock's hold stays on its
-- own row (repo_locks.holder), as before: no row here is a repo lock's. No free
-- text: a lock, a session and two times.
--
-- Additive: an earlier release reads repo_locks by its own column list and
-- never reads repo_lock_holds. IF NOT EXISTS for the table and the indexes: a
-- database whose migration record was cut back below this one still migrates
-- forward (Present covers the columns).
ALTER TABLE repo_locks ADD COLUMN kind TEXT NOT NULL DEFAULT 'repo' CHECK (kind IN ('repo', 'host'));
ALTER TABLE repo_locks ADD COLUMN host TEXT NOT NULL DEFAULT '';
ALTER TABLE repo_locks ADD COLUMN slots INTEGER NOT NULL DEFAULT 1 CHECK (slots >= 1);

CREATE UNIQUE INDEX IF NOT EXISTS idx_repo_locks_host ON repo_locks(host, name) WHERE kind = 'host';

CREATE TABLE IF NOT EXISTS repo_lock_holds (
    lock_id          TEXT NOT NULL,
    session_id       TEXT NOT NULL,
    held_since       TEXT NOT NULL,
    lease_expires_at TEXT NOT NULL,
    UNIQUE (lock_id, session_id)
);

-- idx_repo_lock_holds_session: a session's holds, read with every session row
-- (the liveness rule's holds, store sessionHolds) and by the releases at
-- session end and by the reaper.
CREATE INDEX IF NOT EXISTS idx_repo_lock_holds_session ON repo_lock_holds(session_id);
