CREATE TABLE messages (
    account_id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    msg_id TEXT NOT NULL,
    sender_jid TEXT NOT NULL,
    from_me INTEGER NOT NULL,
    ts INTEGER NOT NULL,
    kind TEXT NOT NULL,
    body TEXT NOT NULL,
    media_path TEXT NOT NULL DEFAULT '',
    media_mime TEXT NOT NULL DEFAULT '',
    view_once INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL,
    PRIMARY KEY (account_id, chat_jid, msg_id)
);
