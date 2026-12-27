-- A third device kind, phone, and the approver kind of a phone's key
-- (plan:phone-app; the phones feature, off by default). A phone begins its
-- own pairing: it posts two public keys, a transport key that opens short
-- sessions and an approver key that signs the owner's decisions, and waits
-- until one terminal step on the server (`seamlessd devices phone`) makes it
-- active and enrolls its approver key, in one transaction.
--
-- Both kind columns carry a CHECK, and SQLite cannot widen one in place, so
-- the two tables are recreated and their rows copied over (as migrations 063
-- and 079 did). Every column the tables had keeps its name, type, default and
-- CHECK, in its place, so the previous release's statements, which name their
-- columns, read and write this schema exactly as before; the columns added
-- here come last and have defaults. Nothing references either table (no
-- foreign key, trigger or view), and neither had a trigger of its own.
--
-- Both tables stay empty of phones unless the feature is on. They hold
-- metadata about a device, about no project, and no corpus content.
--
-- devices: every column of migrations 042, 050 and 059, then
--
--   approver_key       a phone's approver key, the raw uncompressed P-256
--                      point (65 bytes), kept from its pairing request so the
--                      terminal step can enroll it; NULL for a computer
--   approver_key_hash  hex SHA-256 of that point: one live phone per key;
--                      NULL for a computer
--   code_hash          hex SHA-256, under its own prefix, of the short code a
--                      waiting phone shows. The code only names the row for
--                      the terminal step; '' once the phone is active, and
--                      for a computer
--   remote_addr        the address the pairing request came from (printable
--                      ASCII): what the caps count by, and what the terminal
--                      step shows; '' for a computer
--   app_id, app_version, app_security
--                      what the app said of itself, shown as reported and
--                      trusted for nothing: its application id, its version,
--                      and where its keys live (strongbox or tee)
--
-- For a phone the columns of 042 hold: public_key the transport key (DER
-- SubjectPublicKeyInfo), key_hash and fingerprint that key's (as a relay's),
-- secret_hash a value no pairing secret hashes to (a phone has none),
-- code_id '', and approved_by 'terminal' once active.
--
-- A waiting phone holds no name: anyone who reaches the listener can post a
-- pairing, so a waiting phone must neither block a computer's pairing under
-- its name nor tell its sender that a name is taken. idx_devices_name
-- therefore leaves waiting phones out; for every other row it is the index
-- of migration 042, and the terminal step takes the name when it makes the
-- phone active. Two waiting phones may share a name: the code and the
-- fingerprints tell them apart.
CREATE TABLE devices_new (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL CHECK (kind IN ('relay', 'key', 'phone')),
    name          TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 253),
    status        TEXT NOT NULL CHECK (status IN ('pending', 'active', 'denied', 'expired', 'revoked')),
    fingerprint   TEXT NOT NULL,
    public_key    BLOB,
    key_hash      TEXT CHECK (key_hash IS NULL OR length(key_hash) = 64),
    key_prefix    TEXT NOT NULL DEFAULT '',
    secret_hash   TEXT NOT NULL CHECK (length(secret_hash) = 64),
    code_id       TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    pending_until TEXT NOT NULL,
    enrolled_at   TEXT,
    approved_by   TEXT NOT NULL DEFAULT '',
    last_used_at  TEXT,
    revoked_at    TEXT,
    revoked_by    TEXT NOT NULL DEFAULT '',
    owner_uid     INTEGER NOT NULL DEFAULT 0 CHECK (owner_uid BETWEEN 0 AND 4294967295),
    relay_build   TEXT NOT NULL DEFAULT '' CHECK (length(relay_build) <= 32),
    relay_build_seen_at TEXT,
    seam_build    TEXT NOT NULL DEFAULT '' CHECK (length(seam_build) <= 32),
    seam_build_seen_at TEXT,
    approver_key      BLOB CHECK (approver_key IS NULL OR length(approver_key) = 65),
    approver_key_hash TEXT CHECK (approver_key_hash IS NULL OR length(approver_key_hash) = 64),
    code_hash     TEXT NOT NULL DEFAULT '' CHECK (length(code_hash) IN (0, 64)),
    remote_addr   TEXT NOT NULL DEFAULT '' CHECK (length(remote_addr) <= 64),
    app_id        TEXT NOT NULL DEFAULT '' CHECK (length(app_id) <= 128),
    app_version   TEXT NOT NULL DEFAULT '' CHECK (length(app_version) <= 64),
    app_security  TEXT NOT NULL DEFAULT '' CHECK (app_security IN ('', 'strongbox', 'tee')),
    -- A phone has both keys, no key prefix and no pairing code; a computer
    -- has nothing of a phone's. These checks name columns of migration 042
    -- and of this one only, never one a later migration added (owner_uid, the
    -- builds): SQLite refuses to drop a column a check names, and a snapshot
    -- taken back to an earlier schema drops those.
    CHECK ((kind = 'phone') = (approver_key IS NOT NULL)),
    CHECK ((approver_key IS NULL) = (approver_key_hash IS NULL)),
    CHECK (kind <> 'phone' OR (public_key IS NOT NULL AND key_hash IS NOT NULL AND key_prefix = '' AND code_id = '')),
    CHECK (kind = 'phone' OR (code_hash = '' AND remote_addr = '' AND app_id = '' AND app_version = '' AND app_security = ''))
);
INSERT INTO devices_new (id, kind, name, status, fingerprint, public_key, key_hash, key_prefix, secret_hash, code_id, created_at,
    pending_until, enrolled_at, approved_by, last_used_at, revoked_at, revoked_by, owner_uid, relay_build, relay_build_seen_at,
    seam_build, seam_build_seen_at)
    SELECT id, kind, name, status, fingerprint, public_key, key_hash, key_prefix, secret_hash, code_id, created_at,
        pending_until, enrolled_at, approved_by, last_used_at, revoked_at, revoked_by, owner_uid, relay_build, relay_build_seen_at,
        seam_build, seam_build_seen_at
    FROM devices ORDER BY rowid;
DROP TABLE devices;
ALTER TABLE devices_new RENAME TO devices;

-- The indexes of migration 042. idx_devices_name alone changes, and only for
-- a waiting phone (above).
CREATE UNIQUE INDEX idx_devices_key ON devices (key_hash) WHERE key_hash IS NOT NULL AND status IN ('pending', 'active');
CREATE UNIQUE INDEX idx_devices_name ON devices (name) WHERE status = 'active' OR (status = 'pending' AND kind <> 'phone');
CREATE UNIQUE INDEX idx_devices_secret ON devices (secret_hash);
CREATE INDEX idx_devices_status ON devices (status, pending_until);
-- One live phone per approver key, and one waiting phone per code.
CREATE UNIQUE INDEX idx_devices_approver_key ON devices (approver_key_hash)
    WHERE approver_key_hash IS NOT NULL AND status IN ('pending', 'active');
CREATE UNIQUE INDEX idx_devices_phone_code ON devices (code_hash) WHERE code_hash <> '' AND status = 'pending';

-- approver_credentials: every column of migrations 032 and 038, then
--
--   device_id  the phone (devices.id) a credential of kind phone belongs to:
--              it is enrolled in the transaction that makes that phone
--              active, and removed in the one that revokes it. '' for a
--              passkey and a Touch ID key.
--
-- A phone's row holds: credential_id the SHA-256 of its key (as a Touch ID
-- key's), public_key the raw uncompressed P-256 point, alg -7, name the
-- phone's name, and added_by 'terminal'.
--
-- approver_enroll_codes does not change: no enrollment code enrolls a
-- phone's key.
CREATE TABLE approver_credentials_new (
    id                 TEXT PRIMARY KEY,
    kind               TEXT NOT NULL CHECK (kind IN ('passkey', 'touchid', 'phone')),
    credential_id      BLOB NOT NULL CHECK (length(credential_id) BETWEEN 1 AND 1023),
    public_key         BLOB NOT NULL CHECK (length(public_key) > 0),
    alg                INTEGER NOT NULL,
    sign_count         INTEGER NOT NULL DEFAULT 0 CHECK (sign_count >= 0),
    backup_eligible    INTEGER NOT NULL DEFAULT 0,
    backup_state       INTEGER NOT NULL DEFAULT 0,
    aaguid             BLOB,
    transports         TEXT NOT NULL DEFAULT '',
    attachment         TEXT NOT NULL DEFAULT '',
    attestation_format TEXT NOT NULL DEFAULT '',
    user_handle        BLOB,
    name               TEXT NOT NULL,
    added_at           TEXT NOT NULL,
    added_by           TEXT NOT NULL,
    last_used_at       TEXT,
    rp_id              TEXT NOT NULL DEFAULT '',
    device_id          TEXT NOT NULL DEFAULT '',
    UNIQUE (kind, credential_id),
    CHECK ((kind = 'phone') = (device_id <> '')),
    CHECK (kind <> 'phone' OR length(public_key) = 65)
);
INSERT INTO approver_credentials_new (id, kind, credential_id, public_key, alg, sign_count, backup_eligible, backup_state, aaguid,
    transports, attachment, attestation_format, user_handle, name, added_at, added_by, last_used_at, rp_id)
    SELECT id, kind, credential_id, public_key, alg, sign_count, backup_eligible, backup_state, aaguid,
        transports, attachment, attestation_format, user_handle, name, added_at, added_by, last_used_at, rp_id
    FROM approver_credentials ORDER BY rowid;
DROP TABLE approver_credentials;
ALTER TABLE approver_credentials_new RENAME TO approver_credentials;
-- One credential per phone.
CREATE UNIQUE INDEX idx_approver_credentials_device ON approver_credentials (device_id) WHERE device_id <> '';

-- RESTORE AND ROLLBACK. A restore keeps today's devices and approver
-- credentials, these columns with them (store.keptTables, over the columns
-- both databases have). An update rollback to the previous release leaves
-- both tables as they are: that release matches a request's credential by
-- kind relay or key, so a phone's row is no credential to it, and it takes an
-- approver's proof from a passkey or a Touch ID key alone. It knows no phone,
-- though, so revoke every phone before going back: that release revokes a
-- phone without its approver key and what the key approved, resets the
-- approver keys without their phones, and lets a passkey approve a phone that
-- waits. This release then takes none of those rows for a paired phone: paired
-- means approved by the terminal step, with its approver key enrolled.
--
-- ARCHIVE MERGE AND IMPORT. Neither table is ever merged
-- (internal/archive/merge.go). A fresh import revokes every device the
-- snapshot holds, phones and their approver credentials included
-- (store.RevokeAllDevices).
