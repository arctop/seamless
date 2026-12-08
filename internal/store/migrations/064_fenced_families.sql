-- Family fences (plan family-fences-board-warrants, step FF2): a family of
-- projects isolated as one unit. Open families stay where they are, in the
-- project_families setting, and every isolated project keeps its state: this
-- migration only adds empty tables. With none of them holding a row, every
-- fence reads exactly as before (store.FenceOf: a standalone project's fence
-- is its own isolation column).
--
-- fenced_families holds one row per fenced family:
--   name        the family's name (validate.Name); no open family in the
--               project_families setting holds it too (the writers check)
--   isolation   the family's level, confidential or sealed, with today's
--               directional meanings applied at family level
--   created_at, updated_at
--
-- fenced_family_members holds its members, one row per project: the primary
-- key is the invariant that a project belongs to at most one fenced family.
-- A member's role is derived, never stored: a member whose own isolation
-- (projects.isolation) is open is a plain member, sharing freely with the
-- family's other plain members; one that is confidential or sealed is a
-- compartment at that level, keeping its own fence against its siblings.
--   project_slug  the member
--   family        its family
--   joined_at
--
-- family_flows holds the standing flows the owner approved: content of the
-- family may be written into to_project, for the item kinds listed (task,
-- note, board, warrant). A flow ends (ended_at) and is never deleted, so the
-- change that approved it stays readable; one family has at most one open
-- flow per destination.
--   id, family, to_project
--   kinds       a JSON array of kinds, sorted and distinct
--   change_id   the family_changes row that approved it
--   created_at, ended_at
--
-- family_changes is every change applied to a fenced family -- fence, attach,
-- detach, role, level, flow_add, flow_end, unfence -- with its proof:
--   id, family, kind
--   subject       the project or flow the change names ('' for none)
--   effects       the effects the decider approved, as canonical JSON: the
--                 SHA-256 of these bytes is preview_hash
--   preview_hash  "sha256:<hex>", the hash the decider approved and the
--                 passkey's challenge when there was one
--   proof         passkey (an approver passkey's assertion) or confirm
--   credential_id the passkey credential that signed, '' for a confirm
--   decided_by    who decided: the owner, or the account or session the
--                 surface names for a pure tightening
--   at
--
-- Additive only: new tables the previous release never reads. Every row is
-- metadata (names, slugs, levels, kinds, ids, hashes and times), never corpus
-- content. An archive merge leaves all four alone (internal/archive merge.go):
-- a merged fence or flow would be a decision nobody made here. IF NOT EXISTS:
-- a database whose migration record was cut back below this one still
-- migrates forward.
CREATE TABLE IF NOT EXISTS fenced_families (
    name       TEXT PRIMARY KEY,
    isolation  TEXT NOT NULL CHECK (isolation IN ('confidential', 'sealed')),
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS fenced_family_members (
    project_slug TEXT PRIMARY KEY,
    family       TEXT NOT NULL REFERENCES fenced_families (name),
    joined_at    TEXT NOT NULL,
    CHECK (project_slug <> '')
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS idx_fenced_family_members_family ON fenced_family_members (family);

CREATE TABLE IF NOT EXISTS family_flows (
    id         TEXT PRIMARY KEY,
    family     TEXT NOT NULL,
    to_project TEXT NOT NULL,
    kinds      TEXT NOT NULL CHECK (json_valid(kinds)),
    change_id  TEXT NOT NULL,
    created_at TEXT NOT NULL,
    ended_at   TEXT,
    CHECK (family <> '' AND to_project <> '')
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_family_flows_open ON family_flows (family, to_project) WHERE ended_at IS NULL;

CREATE TABLE IF NOT EXISTS family_changes (
    id            TEXT PRIMARY KEY,
    family        TEXT NOT NULL,
    kind          TEXT NOT NULL,
    subject       TEXT NOT NULL DEFAULT '',
    effects       TEXT NOT NULL CHECK (json_valid(effects)),
    preview_hash  TEXT NOT NULL,
    proof         TEXT NOT NULL CHECK (proof IN ('passkey', 'confirm')),
    credential_id TEXT NOT NULL DEFAULT '',
    decided_by    TEXT NOT NULL,
    at            TEXT NOT NULL,
    CHECK (family <> '' AND kind <> '' AND preview_hash <> '' AND decided_by <> '')
);

CREATE INDEX IF NOT EXISTS idx_family_changes_family ON family_changes (family, at);
