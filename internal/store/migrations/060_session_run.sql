-- Run time: how long a session was working, by quarter-hour (store
-- ledger.go, core.RunBucket), so the Diary can say how long an agent ran
-- beside the minutes its model spoke in (agent time, migration 058).
--
-- A session is working while its model or one of its tools runs for it -- its
-- own turns, its subagents, and the background commands it started that ran
-- to their end -- and not while it waits on a person or on nothing. The
-- Claude Code harvests that write the usage ledger read it in the same pass
-- over the transcripts (harvest.ClaudeHarvest) and write it in the ledger
-- write's own transaction, split among a moved conversation's sessions as its
-- ledger rows are. A Codex session has none.
--
-- One row per session x bucket. A row holds an id, a time and two counts: no
-- text.
--
--   session_id  the session (sessions.id).
--   bucket      the quarter-hour's start, UTC (core.TimeFormat), as in
--               session_usage.
--   seconds     how long the session was working in the bucket, 1 to 900.
--   background  the part of seconds when only background commands were
--               running, 0 to seconds.
--
-- Additive only: one new table and its index, which the previous release
-- never reads. Its rows ride a merge with the sessions it inserts, as the
-- ledger's do (internal/archive merge.go). IF NOT EXISTS: a database whose
-- migration record was cut back below this one still migrates forward.
CREATE TABLE IF NOT EXISTS session_run (
    session_id TEXT    NOT NULL,
    bucket     TEXT    NOT NULL,
    seconds    INTEGER NOT NULL CHECK (seconds > 0 AND seconds <= 900),
    background INTEGER NOT NULL DEFAULT 0 CHECK (background >= 0 AND background <= seconds),
    PRIMARY KEY (session_id, bucket)
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS idx_session_run_bucket ON session_run(bucket);
