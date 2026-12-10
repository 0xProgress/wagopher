CREATE TABLE authorized_numbers (
    account_id TEXT NOT NULL,
    phone_number TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (account_id, phone_number)
);

CREATE INDEX idx_authorized_numbers_account ON authorized_numbers(account_id, phone_number);
