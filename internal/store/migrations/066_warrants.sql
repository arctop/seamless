-- Warrants (the warrants optional feature, plan family-fences-board-warrants,
-- design note WR1 section 10): structured requests an agent files, the owner
-- signs, and an executor outside Seamless verifies offline and carries out.
-- Seamless records, renders and stores proofs; it never executes.
--
-- Every table is append-only: the triggers below refuse every DELETE, and
-- every UPDATE but the few a lifecycle needs. A warrant's meaning is its
-- canonical bytes (RFC 8785), which never change; warrants.state is a cached
-- view of its last transition, and a claim is final (claimed_by, once set,
-- never changes).
--
-- warrant_catalogs  each catalog document an executor declared: its canonical
--                   form and SHA-256, its name and executor, and whether it is
--                   the name's current one (one per name).
-- warrants          one row per warrant: its canonical bytes and hash, the
--                   fields Seamless filters on, its state, the project it was
--                   filed from (the requesting session's home), the requester
--                   (account and session), whether its executor was cleared
--                   for the requesting conversation when it was filed
--                   (cleared), the warrant it replaced (reissue_of: a change, a
--                   tier switch), the batch whose signature signed it, and the
--                   claim.
-- warrant_batches   each batch object: the hashes of several warrants one
--                   signature approves.
-- warrant_proofs    a proof of one warrant or one batch (exactly one is set):
--                   its kind (passkey, sshsig), the credential (an approver id,
--                   or an SSH key's SHA256 fingerprint), the proof record, and
--                   how far Seamless checked it (verified, format).
-- warrant_transitions  every state change, numbered per warrant, with who made
--                   it (by_kind, by_id) and a reason code.
-- warrant_receipts  the executor's one receipt: executed or refused, a reason
--                   code, a short detail and refs (a JSON object of strings).
-- warrant_prechecks flags an executor posted on a requested warrant before it
--                   was signed.
--
-- Additive only: new tables nothing older reads. Never merged by an import
-- (internal/archive merge.go): another machine's signatures were never this
-- owner's. IF NOT EXISTS: a database whose migration record was cut back below
-- this one still migrates forward.
CREATE TABLE IF NOT EXISTS warrant_catalogs (
    hash        TEXT    PRIMARY KEY,
    name        TEXT    NOT NULL,
    executor    TEXT    NOT NULL,
    canonical   BLOB    NOT NULL,
    declared_at TEXT    NOT NULL,
    current     INTEGER NOT NULL DEFAULT 1
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_warrant_catalogs_current ON warrant_catalogs (name) WHERE current = 1;

CREATE TABLE IF NOT EXISTS warrants (
    id                TEXT    PRIMARY KEY,
    hash              TEXT    NOT NULL UNIQUE,
    canonical         BLOB    NOT NULL,
    kind              TEXT    NOT NULL,
    catalog           TEXT    NOT NULL,
    action            TEXT    NOT NULL,
    executor          TEXT    NOT NULL,
    catalog_hash      TEXT    NOT NULL,
    tier              TEXT    NOT NULL,
    state             TEXT    NOT NULL,
    project           TEXT    NOT NULL DEFAULT '',
    requester_account TEXT    NOT NULL,
    requester_session TEXT    NOT NULL DEFAULT '',
    mission           TEXT    NOT NULL DEFAULT '',
    chain             TEXT    NOT NULL DEFAULT '',
    renews            TEXT    NOT NULL DEFAULT '',
    reissue_of        TEXT    NOT NULL DEFAULT '',
    batch             TEXT    NOT NULL DEFAULT '',
    cleared           INTEGER NOT NULL DEFAULT 0,
    created_at        TEXT    NOT NULL,
    expires_at        TEXT    NOT NULL,
    updated_at        TEXT    NOT NULL,
    claimed_by        TEXT    NOT NULL DEFAULT '',
    claimed_at        TEXT
);

CREATE INDEX IF NOT EXISTS idx_warrants_executor_state ON warrants (executor, state);
CREATE INDEX IF NOT EXISTS idx_warrants_requester_state ON warrants (requester_account, state);
CREATE INDEX IF NOT EXISTS idx_warrants_catalog_state ON warrants (catalog, state);
CREATE INDEX IF NOT EXISTS idx_warrants_chain ON warrants (chain);

CREATE TABLE IF NOT EXISTS warrant_batches (
    id         TEXT PRIMARY KEY,
    hash       TEXT NOT NULL UNIQUE,
    canonical  BLOB NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS warrant_proofs (
    id         TEXT PRIMARY KEY,
    warrant    TEXT NOT NULL DEFAULT '',
    batch      TEXT NOT NULL DEFAULT '',
    kind       TEXT NOT NULL,
    credential TEXT NOT NULL DEFAULT '',
    proof      BLOB NOT NULL,
    checked    TEXT NOT NULL,
    added_at   TEXT NOT NULL,
    CHECK ((warrant = '') <> (batch = ''))
);

CREATE INDEX IF NOT EXISTS idx_warrant_proofs_warrant ON warrant_proofs (warrant);
CREATE INDEX IF NOT EXISTS idx_warrant_proofs_batch ON warrant_proofs (batch);

CREATE TABLE IF NOT EXISTS warrant_transitions (
    warrant    TEXT    NOT NULL,
    seq        INTEGER NOT NULL,
    from_state TEXT    NOT NULL,
    to_state   TEXT    NOT NULL,
    at         TEXT    NOT NULL,
    by_kind    TEXT    NOT NULL,
    by_id      TEXT    NOT NULL DEFAULT '',
    reason     TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (warrant, seq)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS warrant_receipts (
    warrant  TEXT PRIMARY KEY,
    executor TEXT NOT NULL,
    outcome  TEXT NOT NULL,
    reason   TEXT NOT NULL DEFAULT '',
    detail   TEXT NOT NULL DEFAULT '',
    refs     TEXT NOT NULL DEFAULT '{}',
    at       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS warrant_prechecks (
    id       TEXT PRIMARY KEY,
    warrant  TEXT NOT NULL,
    executor TEXT NOT NULL,
    flags    TEXT NOT NULL DEFAULT '[]',
    at       TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_warrant_prechecks_warrant ON warrant_prechecks (warrant);

-- Append-only. A catalog row moves only its current flag.
CREATE TRIGGER IF NOT EXISTS warrant_catalogs_no_update
BEFORE UPDATE OF hash, name, executor, canonical, declared_at ON warrant_catalogs
BEGIN SELECT RAISE(ABORT, 'warrant_catalogs is append-only'); END;
CREATE TRIGGER IF NOT EXISTS warrant_catalogs_no_delete
BEFORE DELETE ON warrant_catalogs
BEGIN SELECT RAISE(ABORT, 'warrant_catalogs is append-only'); END;

-- A warrant moves only its state, its updated_at, its batch and its claim;
-- a final state never moves again, and a claim is never taken back.
CREATE TRIGGER IF NOT EXISTS warrants_no_update
BEFORE UPDATE OF id, hash, canonical, kind, catalog, action, executor, catalog_hash, tier, project,
    requester_account, requester_session, mission, chain, renews, reissue_of, cleared, created_at, expires_at ON warrants
BEGIN SELECT RAISE(ABORT, 'warrants is append-only: a warrant''s bytes and fields never change'); END;
CREATE TRIGGER IF NOT EXISTS warrants_final
BEFORE UPDATE ON warrants
WHEN OLD.state IN ('executed', 'refused', 'declined', 'withdrawn', 'revoked', 'expired', 'superseded')
BEGIN SELECT RAISE(ABORT, 'warrants: a final state never changes'); END;
CREATE TRIGGER IF NOT EXISTS warrants_claim_final
BEFORE UPDATE OF claimed_by, claimed_at ON warrants
WHEN OLD.claimed_by <> ''
BEGIN SELECT RAISE(ABORT, 'warrants: a claim is final'); END;
CREATE TRIGGER IF NOT EXISTS warrants_no_delete
BEFORE DELETE ON warrants
BEGIN SELECT RAISE(ABORT, 'warrants is append-only'); END;

CREATE TRIGGER IF NOT EXISTS warrant_batches_no_update
BEFORE UPDATE ON warrant_batches
BEGIN SELECT RAISE(ABORT, 'warrant_batches is append-only'); END;
CREATE TRIGGER IF NOT EXISTS warrant_batches_no_delete
BEFORE DELETE ON warrant_batches
BEGIN SELECT RAISE(ABORT, 'warrant_batches is append-only'); END;

CREATE TRIGGER IF NOT EXISTS warrant_proofs_no_update
BEFORE UPDATE ON warrant_proofs
BEGIN SELECT RAISE(ABORT, 'warrant_proofs is append-only'); END;
CREATE TRIGGER IF NOT EXISTS warrant_proofs_no_delete
BEFORE DELETE ON warrant_proofs
BEGIN SELECT RAISE(ABORT, 'warrant_proofs is append-only'); END;

CREATE TRIGGER IF NOT EXISTS warrant_transitions_no_update
BEFORE UPDATE ON warrant_transitions
BEGIN SELECT RAISE(ABORT, 'warrant_transitions is append-only'); END;
CREATE TRIGGER IF NOT EXISTS warrant_transitions_no_delete
BEFORE DELETE ON warrant_transitions
BEGIN SELECT RAISE(ABORT, 'warrant_transitions is append-only'); END;

CREATE TRIGGER IF NOT EXISTS warrant_receipts_no_update
BEFORE UPDATE ON warrant_receipts
BEGIN SELECT RAISE(ABORT, 'warrant_receipts is append-only'); END;
CREATE TRIGGER IF NOT EXISTS warrant_receipts_no_delete
BEFORE DELETE ON warrant_receipts
BEGIN SELECT RAISE(ABORT, 'warrant_receipts is append-only'); END;

CREATE TRIGGER IF NOT EXISTS warrant_prechecks_no_update
BEFORE UPDATE ON warrant_prechecks
BEGIN SELECT RAISE(ABORT, 'warrant_prechecks is append-only'); END;
CREATE TRIGGER IF NOT EXISTS warrant_prechecks_no_delete
BEFORE DELETE ON warrant_prechecks
BEGIN SELECT RAISE(ABORT, 'warrant_prechecks is append-only'); END;
