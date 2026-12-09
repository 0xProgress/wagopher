CREATE INDEX idx_messages_expires ON messages(expires_at);

CREATE TABLE message_edits (
    account_id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    msg_id TEXT NOT NULL,
    version INTEGER NOT NULL,
    body TEXT NOT NULL,
    ts INTEGER NOT NULL,
    PRIMARY KEY (account_id, chat_jid, msg_id, version)
);
