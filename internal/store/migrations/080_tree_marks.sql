-- What a restricted account's process tree may hold (store.MarkTree): one row
-- per process and project, written before the text of a fenced family's
-- member is answered to that process's tree.
--
-- A family-shaped restricted account's label is the projects its process tree
-- read (store.restrictedTreeProjects). It rested on the one process a session
-- row names (sessions.agent_process, tree_process): a row that came to name
-- another process, or none, took the label from a process that was still
-- running. A mark is its own row, so naming another process adds one and
-- takes none away.
--
--   account       the restricted account (core.Session.Account's label).
--   process       the process's whole key, "<boot>:<pid>:<start>"
--                 ("relay/<device>/..." for a process a relay reported), as a
--                 lease's: a reused pid, or a process of another boot, is
--                 another key.
--   project       the project whose text the tree may hold, or the label
--                 entry it heard (held_labels.entry); '' records only that
--                 a SessionStart named the conversation from this
--                 process, so a start that carries another conversation's
--                 text under an id no start named is told apart
--                 (store.TreeOrigin). It labels nothing.
--   client,
--   conversation  the conversation whose hook or call wrote the mark, as a
--                 session row names it; '' for none. A conversation resumed
--                 in another process carries its projects there by these.
--
-- A label never shrinks: nothing updates or deletes a row. A mark of a process
-- that ended matches no later request, since no later process has its key.
-- No free text: ids and slugs only.
--
-- Additive only: one new table and its index, which the previous release
-- never reads.
CREATE TABLE IF NOT EXISTS tree_marks (
    account      TEXT NOT NULL CHECK (account <> ''),
    process      TEXT NOT NULL CHECK (process <> ''),
    project      TEXT NOT NULL DEFAULT '',
    client       TEXT NOT NULL DEFAULT '',
    conversation TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    PRIMARY KEY (account, process, project, client, conversation)
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS idx_tree_marks_conversation
    ON tree_marks(account, client, conversation)
 WHERE conversation <> '';
