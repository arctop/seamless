-- A new gardener proposal kind for tool-time rules: 'add_trigger'.
--
--   add_trigger   one active memory with no triggers that agents' mishap
--                 reports keep naming (gardener.trigger_mishaps reports within
--                 gardener.trigger_mishap_days): add a warn trigger whose
--                 pattern the chat model drafted from the reports and the
--                 memory. The mishap-trigger pass files it only while the
--                 tool_rules optional feature is on.
--
-- SQLite cannot alter a CHECK constraint in place, so gardener_proposals is
-- recreated with the widened kind check and its rows copied over, as
-- migrations 023 and 061 did. Nothing references gardener_proposals (no
-- foreign key, trigger or view), so the drop is safe. Every other column,
-- default and check carries across unchanged: the status check (migration
-- 021), `result` (migration 018) and `resolved_by` (migration 055, still the
-- last column with its default), and the status index.
--
-- Additive for the previous release: the columns are the same and it names
-- them in every statement, so it runs on this schema unchanged; it never
-- writes the new kind, and it reads a row of it like any other kind.
CREATE TABLE gardener_proposals_new (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL CHECK (kind IN ('merge','archive','digest','consolidate','reproject','split','abandon_plan','memory_wanted','tool_error','rekind','ship_plan','relocate','merge_plans','stale_task','settle_plan','add_trigger')),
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
