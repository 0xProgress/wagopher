CREATE INDEX idx_message_edits_lookup ON message_edits(account_id, chat_jid, msg_id, version);
