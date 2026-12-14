-- Board conversations (plan dispatcher-hub, DA-T4; store
-- board_conversations.go): the owner opens, by one act of their own, a
-- conversation between exactly two named sessions, which carries free text
-- both ways across the fence between their two homes, and nothing else. An
-- agent asks (board_conversation action=request); only the owner's proof
-- opens it; it lasts at most peer_auth.max_lease, or until either session
-- ends, and nothing extends it.
--
-- board_conversations: one row per request, from requested to ended.
--   id                   ULID.
--   state                requested (waiting for the owner), open, ended,
--                        denied (the owner said no) or lapsed (no decision
--                        before request_expires_at, or the requester ended
--                        first).
--   project              the project the requester asked to talk into.
--   reason               the requester's own words, capped in Go.
--   duration             what the requester asked: session, 1h or 4h.
--   suggested_session    the session the requester named, '' for none: a
--                        suggestion the owner confirms or replaces.
--   challenge            32 random bytes, bound into the owner's proof.
--   requested_at, request_expires_at
--                        when it was asked, and until when it may be opened.
--   requester_*          the asking session, its restricted account ('' the
--                        owner's) and its home at the request; requester_process
--                        the process key of its agent under peer_auth.
--   counterpart_*        the session the owner picked, its account and home,
--                        set when it opens.
--   release              1 when the owner's approval also lets what the
--                        requester hears flow into its home's unit (the
--                        owner's Q5 option), 0 otherwise.
--   approved_proof, approved_by
--                        how it was opened: daemon (the owner's terminal) or
--                        passkey, and the credential (daemon-account, or the
--                        passkey's id).
--   decided_at           when the owner opened or denied it.
--   opened_at, expires_at
--                        when it opened, and when it ends at the latest.
--   ended_at, end_reason, ended_by
--                        when it ended or lapsed and why: expired,
--                        session_ended, closed (by one of its sessions),
--                        owner, reset (a restore), denied or lapsed; and the
--                        session or credential that ended it, '' for none.
--   end_recorded_at      when its end event was recorded, NULL until then:
--                        the marker that records it once, by whichever comes
--                        first of the end's own path and the upkeep's sweep.
--   max_messages, max_bytes, max_text_bytes
--                        its limits, fixed when it opened.
--   messages, bytes      what was posted into it.
--
-- board_messages gains conversation (the conversation a message was posted
-- into, '' for every other message) and held (the label entries the sender's
-- conversation held when it posted, a JSON array, '' for every other
-- message): delivering it adds them to the recipient's label.
--
-- held_labels: label entries a holder received outside a read, by way of a
-- conversation (via 'conversation', ref its id), once per entry: the
-- clearance reads them beside the holder's grants, moves and sessions. A
-- label never shrinks: nothing deletes a row.
--   holder      store.Holder.Key of the recipient: its agent process under
--               peer_auth, its conversation, its session.
--   entry       a label entry: a fenced project's slug, or family:<name>.
--   session_id  the session the message was delivered to.
--
-- held_flows: the flows a conversation's release cleared for its requester:
-- each entry it heard into each project of its home's unit, stamped with the
-- conversation.
--
-- Additive only: new tables, two new columns with defaults which the
-- previous release never reads (its statements name their columns), and
-- indexes. ADD COLUMN cannot run twice: a database whose migration record was
-- cut back below this one finds the columns there (Present) and moves on.
CREATE TABLE IF NOT EXISTS board_conversations (
    id                  TEXT PRIMARY KEY,
    state               TEXT NOT NULL CHECK (state IN ('requested','open','ended','denied','lapsed')),
    project             TEXT NOT NULL CHECK (project <> ''),
    reason              TEXT NOT NULL DEFAULT '',
    duration            TEXT NOT NULL,
    suggested_session   TEXT NOT NULL DEFAULT '',
    challenge           BLOB NOT NULL CHECK (length(challenge) = 32),
    requested_at        TEXT NOT NULL,
    request_expires_at  TEXT NOT NULL,
    requester_session   TEXT NOT NULL CHECK (requester_session <> ''),
    requester_account   TEXT NOT NULL DEFAULT '',
    requester_home      TEXT NOT NULL DEFAULT '',
    requester_process   TEXT NOT NULL DEFAULT '',
    counterpart_session TEXT NOT NULL DEFAULT '',
    counterpart_account TEXT NOT NULL DEFAULT '',
    counterpart_home    TEXT NOT NULL DEFAULT '',
    release             INTEGER NOT NULL DEFAULT 0 CHECK (release IN (0, 1)),
    approved_proof      TEXT NOT NULL DEFAULT '',
    approved_by         TEXT NOT NULL DEFAULT '',
    decided_at          TEXT,
    opened_at           TEXT,
    expires_at          TEXT,
    ended_at            TEXT,
    end_reason          TEXT NOT NULL DEFAULT '',
    ended_by            TEXT NOT NULL DEFAULT '',
    end_recorded_at     TEXT,
    max_messages        INTEGER NOT NULL DEFAULT 0 CHECK (max_messages >= 0),
    max_bytes           INTEGER NOT NULL DEFAULT 0 CHECK (max_bytes >= 0),
    max_text_bytes      INTEGER NOT NULL DEFAULT 0 CHECK (max_text_bytes >= 0),
    messages            INTEGER NOT NULL DEFAULT 0 CHECK (messages >= 0),
    bytes               INTEGER NOT NULL DEFAULT 0 CHECK (bytes >= 0),
    CHECK (state <> 'open' OR (counterpart_session <> '' AND counterpart_session <> requester_session
        AND opened_at IS NOT NULL AND expires_at IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS idx_board_conversations_requester ON board_conversations(requester_session, state);
CREATE INDEX IF NOT EXISTS idx_board_conversations_counterpart ON board_conversations(counterpart_session, state)
 WHERE counterpart_session <> '';
CREATE INDEX IF NOT EXISTS idx_board_conversations_live ON board_conversations(state, expires_at)
 WHERE state IN ('requested', 'open');
CREATE INDEX IF NOT EXISTS idx_board_conversations_unrecorded ON board_conversations(state)
 WHERE end_recorded_at IS NULL AND state IN ('ended', 'denied', 'lapsed');

ALTER TABLE board_messages ADD COLUMN conversation TEXT NOT NULL DEFAULT '';
ALTER TABLE board_messages ADD COLUMN held TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_board_messages_conversation ON board_messages(conversation, seq)
 WHERE conversation <> '';

CREATE TABLE IF NOT EXISTS held_labels (
    holder     TEXT NOT NULL CHECK (holder <> ''),
    entry      TEXT NOT NULL CHECK (entry <> ''),
    via        TEXT NOT NULL CHECK (via IN ('conversation')),
    ref        TEXT NOT NULL CHECK (ref <> ''),
    session_id TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    PRIMARY KEY (holder, entry, via, ref)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS held_flows (
    holder     TEXT NOT NULL CHECK (holder <> ''),
    from_entry TEXT NOT NULL CHECK (from_entry <> ''),
    to_project TEXT NOT NULL CHECK (to_project <> ''),
    via        TEXT NOT NULL CHECK (via IN ('conversation')),
    ref        TEXT NOT NULL CHECK (ref <> ''),
    created_at TEXT NOT NULL,
    CHECK (from_entry <> to_project),
    PRIMARY KEY (holder, from_entry, to_project, via, ref)
) WITHOUT ROWID;
