CREATE TABLE reminders (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    message TEXT NOT NULL,
    due_at INTEGER NOT NULL,
    sent_at INTEGER
);

CREATE INDEX idx_reminders_due ON reminders(account_id, due_at) WHERE sent_at IS NULL;
CREATE INDEX idx_reminders_sent ON reminders(account_id, sent_at) WHERE sent_at IS NOT NULL;
