-- Tool-time rules (the tool_rules optional feature): each memory's triggers,
-- mirrored from its frontmatter by the indexer (files.Indexer.IndexMemory, in
-- the memory's own index transaction), so the PreToolUse hook reads a scope's
-- rules without opening a file, and memories_index keeps its columns.
--
-- One row per entry of a memory's triggers list, in list order. A row the
-- indexer could not apply keeps why, for doctor; the matcher reads only the
-- rows without a problem. A triggers value that is not a list at all is one
-- row at position -1.
--
--   memory_id  the memory (memories_index.id).
--   position   the entry's place in the list, from 0; -1 for a value that is
--              not a list.
--   tool       the tool the entry names (Bash), as written.
--   command    the pattern, as written: an RE2 regular expression over the
--              Bash command.
--   mode       the effective mode, warn or refuse (an entry without one is
--              warn); as written for an entry with a problem.
--   problem    why the entry is not applied ("triggers[1].command: ..."), ""
--              for an entry that is.
--
-- Additive only: one new table, which the previous release never reads. It is
-- a mirror the files rebuild, so a merge leaves it to the files pass
-- (internal/archive merge.go). IF NOT EXISTS: a database whose migration
-- record was cut back below this one still migrates forward.
CREATE TABLE IF NOT EXISTS memory_triggers (
    memory_id TEXT    NOT NULL,
    position  INTEGER NOT NULL,
    tool      TEXT    NOT NULL DEFAULT '',
    command   TEXT    NOT NULL DEFAULT '',
    mode      TEXT    NOT NULL DEFAULT '',
    problem   TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (memory_id, position)
) WITHOUT ROWID;
