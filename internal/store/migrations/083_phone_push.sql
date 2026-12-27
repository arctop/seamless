-- Where a paired phone is woken (plan:phone-app; the phones feature, off by
-- default): one push registration a phone, which the phone writes itself over
-- its session (POST /api/owner/v1/push).
--
--   device_id  the phone, a devices row of kind phone. Registering again
--              replaces the row's address and keys and keeps its cursor
--   id         the registration's own ULID, new with each address: what a push
--              service answered is written to the registration it was sent to,
--              and to none that replaced it
--   endpoint   the address a push to this phone is posted to. Whoever knows it
--              can send to it, and nobody but the push service reads it: it is
--              in no log line, no event and no page, which name its host alone
--   p256dh, auth
--              what a push to this phone is encrypted with, in base64url
--              without padding (RFC 8291): its public key and its 16 bytes
--   cursor     the last signal dealt with for this phone, an events id; ''
--              before the first
--   last_at, last_outcome, last_status, last_why
--              the newest push: when, what became of it and why in fixed words
--              (internal/push), and the push service's HTTP status, 0 when it
--              gave none
--
-- A row goes with its phone, in the transaction that revokes it
-- (endPhoneAccessTx). A restore on this server keeps today's rows with today's
-- devices (keptTables), a merge brings none, and a database restored anywhere
-- else has lost its phones and these rows with them (RevokeAllDevices). The
-- table is about no project and holds no corpus content.
CREATE TABLE IF NOT EXISTS phone_push (
    device_id    TEXT PRIMARY KEY,
    id           TEXT NOT NULL UNIQUE,
    kind         TEXT NOT NULL CHECK (kind IN ('fcm', 'unifiedpush')),
    endpoint     TEXT NOT NULL CHECK (length(endpoint) BETWEEN 1 AND 2048),
    p256dh       TEXT NOT NULL CHECK (length(p256dh) = 87),
    auth         TEXT NOT NULL CHECK (length(auth) = 22),
    cursor       TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    last_at      TEXT,
    last_outcome TEXT NOT NULL DEFAULT '',
    last_status  INTEGER NOT NULL DEFAULT 0,
    last_why     TEXT NOT NULL DEFAULT ''
);
