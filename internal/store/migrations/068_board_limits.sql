-- The message board's limits and retention (plan
-- family-fences-board-warrants, MB5; store board_limits.go and
-- board_retention.go).
--
-- board_drops: a channel post a member was not handed because that member
-- already had board.max_pending messages waiting (a direct post is refused
-- instead). The member's waiting messages leave the dropped post out, and its
-- next delivery says how many posts of which channel it missed, once.
--   message_id  the dropped post.
--   session_id  the member it was not handed to.
--   channel_id  the post's channel, for the notice.
--   dropped_at  when the post was written.
--   told_at     when a delivery said so; NULL until then.
--
-- board_retention: one row, and only inside the retention pass's own
-- transaction (store.PruneBoardMessages writes it, deletes the messages older
-- than its cutoff, and removes it before it commits), so no other connection
-- ever reads it. The delete trigger below lets a message go only while a row
-- whose cutoff is past the message's time is there: the retention pass is the
-- one path that deletes a message.
--
-- The indexes serve the rate limits (a sender session's and a principal's
-- posts in the window) and the owner's inbox (the statuses that ask for the
-- owner).
--
-- Additive but for the trigger it replaces. IF NOT EXISTS: a database whose
-- migration record was cut back below this one still migrates forward. A
-- previous release keeps the new trigger, which refuses every delete as the
-- old one did, since that release never writes board_retention.
CREATE TABLE IF NOT EXISTS board_drops (
    message_id TEXT NOT NULL,
    session_id TEXT NOT NULL CHECK (session_id <> ''),
    channel_id TEXT NOT NULL CHECK (channel_id <> ''),
    dropped_at TEXT NOT NULL,
    told_at    TEXT,
    PRIMARY KEY (message_id, session_id)
) WITHOUT ROWID;

CREATE INDEX IF NOT EXISTS idx_board_drops_session ON board_drops(session_id, told_at);

CREATE TABLE IF NOT EXISTS board_retention (
    id     INTEGER PRIMARY KEY CHECK (id = 1),
    cutoff TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_board_messages_sender_time ON board_messages(sender_session, created_at);
CREATE INDEX IF NOT EXISTS idx_board_messages_account_time ON board_messages(sender_account, created_at);
CREATE INDEX IF NOT EXISTS idx_board_messages_needs_owner ON board_messages(needs_owner, seq);

DROP TRIGGER IF EXISTS board_messages_no_delete;

CREATE TRIGGER board_messages_no_delete BEFORE DELETE ON board_messages
WHEN NOT EXISTS (SELECT 1 FROM board_retention r WHERE OLD.created_at < r.cutoff)
BEGIN
    SELECT RAISE(ABORT, 'board messages are append-only: only the retention pass deletes one');
END;
