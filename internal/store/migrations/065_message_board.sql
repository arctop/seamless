-- The message board (features.message_board, off by default): short messages
-- between agents' sessions, to one session or to a channel, read through a
-- cursor per reader (store board.go).
--
-- board_channels: a named channel homed in one project.
--   id               ULID.
--   name             [a-z0-9][a-z0-9:._-]{0,63}, unique within its home: a
--                    channel's name is content of its home, so two homes may
--                    each have one by the same name and a name taken in a
--                    home the caller cannot read answers nothing.
--   home_project     the project the channel is homed in (never '').
--   created_session  the session that opened it, '' when the owner did.
--   created_account  that session's restricted account, '' the owner's.
--   created_at       when it was opened.
--   closed_at        when it was closed; NULL while it takes posts.
--
-- board_members: a session's membership of a channel. One row per pair: a
-- session that leaves and joins again gets its row back.
--   added_by         'self' (the session joined) or 'owner' (the console).
--   joined_at        when it joined, last.
--   left_at          when it left; NULL while it is a member.
--
-- board_messages: the messages, append-only. Nothing edits or deletes a row
-- (the three triggers below refuse an UPDATE, a DELETE and an INSERT that
-- would replace a row): a correction is a new message whose reply_to names
-- the one it corrects.
--   seq              the order messages were posted in, never reused
--                    (AUTOINCREMENT): the read cursors count in it. An id
--                    is a ULID, which orders by time only to the millisecond.
--   id               ULID, what every surface names a message by.
--   created_at       when it was posted.
--   sender_session   the session the post acted as (never '').
--   sender_account   its restricted account as the transport named it, ''
--                    the owner's account and every install without peer_auth.
--   sender_uid       the kernel uid the transport named, NULL without one.
--   sender_relay     the paired relay that forwarded the post, '' for none.
--   sender_project   the project the sender worked in when it posted.
--   sender_position  the sender's place in the fences when it posted, for the
--                    record; '' until the edge policy fills it.
--   to_kind          'session' or 'channel'.
--   to_session       the recipient session, '' for a channel post.
--   to_channel       the recipient channel, '' for a direct post.
--   type             'text', or a typed kind ('control', 'status').
--   schema           a typed message's schema version ('control/1'), '' for
--                    text.
--   body             the text, or a typed message's canonical JSON.
--   refs             a JSON array of the task and note ids it points at.
--   reply_to         the earlier message it answers or corrects, ''.
--   needs_owner      1 when a status asks for the owner (it then also reaches
--                    the console's inbox); only a status may carry it.
--   size             bytes of body.
--
-- board_cursors: how far a session has read, per stream: its own inbox
-- (channel_id '', the messages addressed to it) and each channel it is a
-- member of. A message is waiting for a session when its seq is past the
-- session's cursor for its stream; reading the waiting messages moves the
-- cursor past them, and a cursor only ever moves forward. session_id '' is
-- kept for the owner's inbox (the statuses that ask for the owner), which
-- the console reads; no session has that id.
--
-- Additive only: new tables nothing older reads. Not carried by an archive
-- merge (internal/archive merge.go); a backup's restore carries them with the
-- database. IF NOT EXISTS: a database whose migration record was cut back
-- below this one still migrates forward.
CREATE TABLE IF NOT EXISTS board_channels (
    id              TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    home_project    TEXT NOT NULL CHECK (home_project <> ''),
    created_session TEXT NOT NULL DEFAULT '',
    created_account TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    closed_at       TEXT,
    UNIQUE (home_project, name)
);

CREATE INDEX IF NOT EXISTS idx_board_channels_name ON board_channels(name);

CREATE TABLE IF NOT EXISTS board_members (
    channel_id TEXT NOT NULL REFERENCES board_channels(id),
    session_id TEXT NOT NULL CHECK (session_id <> ''),
    added_by   TEXT NOT NULL CHECK (added_by IN ('self','owner')),
    joined_at  TEXT NOT NULL,
    left_at    TEXT,
    PRIMARY KEY (channel_id, session_id)
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS idx_board_members_session ON board_members(session_id);

CREATE TABLE IF NOT EXISTS board_messages (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT,
    id              TEXT NOT NULL UNIQUE,
    created_at      TEXT NOT NULL,
    sender_session  TEXT NOT NULL CHECK (sender_session <> ''),
    sender_account  TEXT NOT NULL DEFAULT '',
    sender_uid      INTEGER,
    sender_relay    TEXT NOT NULL DEFAULT '',
    sender_project  TEXT NOT NULL DEFAULT '',
    sender_position TEXT NOT NULL DEFAULT '',
    to_kind         TEXT NOT NULL CHECK (to_kind IN ('session','channel')),
    to_session      TEXT NOT NULL DEFAULT '',
    to_channel      TEXT NOT NULL DEFAULT '',
    type            TEXT NOT NULL CHECK (type IN ('text','control','status')),
    schema          TEXT NOT NULL DEFAULT '',
    body            TEXT NOT NULL,
    refs            TEXT NOT NULL DEFAULT '[]',
    reply_to        TEXT NOT NULL DEFAULT '',
    needs_owner     INTEGER NOT NULL DEFAULT 0 CHECK (needs_owner = 0 OR (needs_owner = 1 AND type = 'status')),
    size            INTEGER NOT NULL CHECK (size >= 0),
    CHECK ((to_kind = 'session' AND to_session <> '' AND to_channel = '')
        OR (to_kind = 'channel' AND to_channel <> '' AND to_session = ''))
);

CREATE INDEX IF NOT EXISTS idx_board_messages_to_session ON board_messages(to_session, seq);
CREATE INDEX IF NOT EXISTS idx_board_messages_to_channel ON board_messages(to_channel, seq);
CREATE INDEX IF NOT EXISTS idx_board_messages_sender ON board_messages(sender_session, seq);

CREATE TRIGGER IF NOT EXISTS board_messages_no_update BEFORE UPDATE ON board_messages
BEGIN
    SELECT RAISE(ABORT, 'board messages are append-only: post a new message that replies to this one');
END;

CREATE TRIGGER IF NOT EXISTS board_messages_no_delete BEFORE DELETE ON board_messages
BEGIN
    SELECT RAISE(ABORT, 'board messages are append-only');
END;

-- INSERT OR REPLACE deletes the row it conflicts with without firing a delete
-- trigger (recursive triggers are off), so an insert that names a taken id or
-- seq is refused here instead.
CREATE TRIGGER IF NOT EXISTS board_messages_no_replace BEFORE INSERT ON board_messages
WHEN EXISTS (SELECT 1 FROM board_messages WHERE id = NEW.id OR seq = NEW.seq)
BEGIN
    SELECT RAISE(ABORT, 'board messages are append-only');
END;

CREATE TABLE IF NOT EXISTS board_cursors (
    session_id TEXT NOT NULL,
    channel_id TEXT NOT NULL DEFAULT '',
    last_seq   INTEGER NOT NULL CHECK (last_seq >= 0),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, channel_id)
) WITHOUT ROWID;
