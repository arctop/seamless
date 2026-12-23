-- What a restricted account's record names (store.accountRecordProjectsTx), by
-- account and project: the projects of its trees' marks and of its sessions.
--
-- A conversation no record names starts with every one of them, before
-- anything is answered to it. Without these the answer read every mark the
-- account has and every session there is, and tree_marks has a row for each
-- process that was ever answered: the wait grew with the record, toward the
-- hook's own limit. With them it is one step a project (the query walks from
-- each project to the next), whatever the record holds.
--
-- Both are partial, on a condition that query alone writes (account > '', next
-- to account = ?): SQLite uses a partial index only where the statement states
-- its condition. A plain index on account and project was measured first, and
-- the planner took it for a call's own label (store.restrictedTreeProjects),
-- which reads by process: that read then grew with the record too, on every
-- call, in the previous release as in this one.
--
-- Additive only: two indexes the previous release's statements cannot use.
CREATE INDEX IF NOT EXISTS idx_tree_marks_account_project
    ON tree_marks(account, project)
 WHERE account > '';

CREATE INDEX IF NOT EXISTS idx_sessions_account_project
    ON sessions(account, project_slug)
 WHERE account > '';
