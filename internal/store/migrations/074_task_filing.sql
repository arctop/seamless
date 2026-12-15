-- Warrant-bound task filing (plan dispatcher-hub, S2): a warrant executor
-- whose config entry has a file_tasks block asks Seamless, with tasks_file
-- warrant=<id>, to create exactly the task a warrant it claimed asks for --
-- the warrant's own project, title, body and plan params -- in an open
-- project its config lists (store.FileTask).
--
-- On tasks, the filing's record, set at creation:
--
--   filed_warrant  the warrant whose params the task is, "" for every task no
--                  executor filed. At most one task per warrant: the unique
--                  index below is the store's half of "once per warrant".
--                  Never changed.
--   filed_for      the requesting session's id as the warrant's record holds
--                  it, never its name (which the requester chooses): Seamless
--                  identified it when the warrant was filed, never from an
--                  argument. Cleared once the task's title or body changes
--                  after the filing, when the mark says "edited since filing".
--   filed_via      the owner's file_tasks label for the channel. Never changed.
--
-- On warrants, held: the label the requesting conversation held when it
-- filed the warrant (a JSON array of label entries -- fenced projects, a
-- family's "family:<name>" -- "[]" for none), which a filed task's provenance
-- stamps name. "" for every warrant filed before this column, whose filing
-- falls back on the warrant's own project.
--
-- Additive only: new columns with defaults, which the previous release never
-- reads (its statements name their columns), and an index over one of them.
-- ADD COLUMN cannot run twice: a database whose migration record was cut back
-- below this one finds the columns there (Present) and moves on.
ALTER TABLE tasks ADD COLUMN filed_warrant TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN filed_for     TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN filed_via     TEXT NOT NULL DEFAULT '';
ALTER TABLE warrants ADD COLUMN held       TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS idx_tasks_filed_warrant
    ON tasks(filed_warrant)
 WHERE filed_warrant <> '';
