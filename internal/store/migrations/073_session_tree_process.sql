-- The process tree an explicit session belongs to, when no conversation holds
-- it (store.SetSessionTreeProcess): the process's key, "<boot>:<pid>:<start>"
-- ("relay/<device>/..." for a process a relay reported), as a lease's.
--
-- A family-shaped restricted account's label is the projects of its process
-- tree's sessions (store.restrictedTreeProjects). A Claude Code or Codex
-- agent's sessions reach it through the ambient row its SessionStart hook
-- stamped. A job that runs seam with no hook -- one `seam call` per tool call,
-- under a scheduler -- has no such row, so the session its session_start makes
-- is recorded here against the process the connection named, once the daemon
-- found that process in the connection's kernel-verified chain. A later call
-- from that process's tree counts the session in its label; no other tree's
-- does.
--
-- Not agent_process: that column names a session's agent, for the process
-- binding and the approval anchor rule, and a job's process is no agent. And
-- the whole key, not agent_process's "<pid>.<start>": Linux counts a start
-- time from boot, so only the boot id keeps a process of a later boot from
-- naming this one.
--
--   tree_process  the process, "" for none: every session from before this
--                 column, and every session a conversation holds.
--
-- Additive only: one new column with a default, which the previous release
-- never reads (its statements name their columns). ADD COLUMN cannot run
-- twice: a database whose migration record was cut back below this one finds
-- the column there (Present) and moves on.
ALTER TABLE sessions ADD COLUMN tree_process TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_sessions_account_tree_process
    ON sessions(account, tree_process)
 WHERE tree_process <> '';
