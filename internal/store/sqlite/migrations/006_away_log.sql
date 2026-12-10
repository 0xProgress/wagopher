CREATE TABLE away_log (
    account_id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    last_reply INTEGER NOT NULL,
    PRIMARY KEY (account_id, chat_jid)
);

CREATE INDEX idx_away_log_last_reply ON away_log(account_id, last_reply);
