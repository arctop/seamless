-- Mishap impact (store mishap_impact.go): what each agent-reported mishap
-- actually cost, as an agent rated it after reading the report (the
-- seam-mishaps skill), and the analyses those agents wrote over the ratings.
-- The agent.mishap event itself is never rewritten: the event log keeps the
-- report as its agent wrote it, and a rating lives beside it, keyed by the
-- event's id.
--
-- mishap_ratings: one row per rated report, the latest rating (a re-rating
-- replaces it). project_slug and session_id are the report's, copied from its
-- event when it is rated, so a filtered read handle hides a rating with its
-- report; rated_by is the rating session ('' when the rater named none).
-- cause is the recurring cause the rater grouped the report under (a slug an
-- analysis explains), suggested_type the type it suggests for a report that
-- named none (or named other): a suggestion shown beside the report, never
-- written into it.
--
-- mishap_analyses: one row per saved analysis. payload is the JSON document:
-- the agent's headline, summary, causes, actions and memory verdicts, the
-- projects whose reports it read, and the counts the server computed when it
-- was saved. since is '' for an analysis over all time.
--
-- mishap_actions: the owner's decision on a suggested action, by the action's
-- key, which an action suggested again in a later analysis keeps: done or
-- dismissed. An action with no row is open. analysis_id is the analysis the
-- decision was made from.
--
-- Additive: an earlier release never reads these tables. IF NOT EXISTS: a
-- database whose migration record was cut back below this one still migrates
-- forward.
CREATE TABLE IF NOT EXISTS mishap_ratings (
    event_id       TEXT PRIMARY KEY,
    project_slug   TEXT NOT NULL DEFAULT '',
    session_id     TEXT NOT NULL DEFAULT '',
    impact         TEXT NOT NULL CHECK (impact IN ('near-miss', 'minor', 'major', 'severe')),
    why            TEXT NOT NULL DEFAULT '',
    cause          TEXT NOT NULL DEFAULT '',
    suggested_type TEXT NOT NULL DEFAULT '',
    rated_by       TEXT NOT NULL DEFAULT '',
    model          TEXT NOT NULL DEFAULT '',
    rated_at       TEXT NOT NULL
);
-- idx_mishap_ratings_cause: a cause's reports, for its recurrence.
CREATE INDEX IF NOT EXISTS idx_mishap_ratings_cause ON mishap_ratings(cause) WHERE cause <> '';

CREATE TABLE IF NOT EXISTS mishap_analyses (
    id         TEXT PRIMARY KEY,
    created_at TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    model      TEXT NOT NULL DEFAULT '',
    since      TEXT NOT NULL DEFAULT '',
    until      TEXT NOT NULL,
    payload    TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mishap_analyses_created ON mishap_analyses(created_at);

CREATE TABLE IF NOT EXISTS mishap_actions (
    key         TEXT PRIMARY KEY,
    state       TEXT NOT NULL CHECK (state IN ('done', 'dismissed')),
    analysis_id TEXT NOT NULL DEFAULT '',
    changed_at  TEXT NOT NULL
);
