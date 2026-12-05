-- New gardener proposal kinds for the work record: 'stale_task' and
-- 'settle_plan'. Until now every pass read knowledge (memories, notes) or a
-- captured plan; these two read tasks and composed plans.
--
--   stale_task    one open, ready step nobody has touched in
--                 gardener.stale_task_days: drop it, or mark it done when
--                 evidence says the work landed.
--   settle_plan   one composed plan: a stalled one (open steps, none claimed,
--                 no open gate, idle past gardener.stalled_plan_days) has its
--                 open steps dropped; an empty one (a narrative note and no
--                 steps) has the note tagged plan-status:abandoned.
--
-- SQLite cannot alter a CHECK constraint in place, so gardener_proposals is
-- recreated with the widened kind check and its rows copied over, as migration
-- 023 did. Nothing references gardener_proposals (no foreign key, trigger or
-- view), so the drop is safe. Every other column, default and check carries
-- across unchanged: the status check (migration 021), `result` (migration 018)
-- and `resolved_by` (migration 055, still the last column with its default),
-- and the status index.
--
-- Additive for the previous release: the columns are the same and it names
-- them in every statement, so it runs on this schema unchanged; it never
-- writes the two new kinds, and it reads a row of one like any other kind.
CREATE TABLE gardener_proposals_new (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL CHECK (kind IN ('merge','archive','digest','consolidate','reproject','split','abandon_plan','memory_wanted','tool_error','rekind','ship_plan','relocate','merge_plans','stale_task','settle_plan')),
    payload     TEXT NOT NULL,                          -- JSON object
    status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','applied','dismissed','hidden')),
    created_at  TEXT NOT NULL,
    resolved_at TEXT,
    result      TEXT,                                   -- JSON object; what an apply produced
    resolved_by TEXT NOT NULL DEFAULT ''                -- who decided it (migration 055)
);

INSERT INTO gardener_proposals_new (id, kind, payload, status, created_at, resolved_at, result, resolved_by)
    SELECT id, kind, payload, status, created_at, resolved_at, result, resolved_by FROM gardener_proposals;

DROP TABLE gardener_proposals;
ALTER TABLE gardener_proposals_new RENAME TO gardener_proposals;

CREATE INDEX IF NOT EXISTS idx_gardener_status ON gardener_proposals(status, created_at);
