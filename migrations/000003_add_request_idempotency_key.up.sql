ALTER TABLE requests ADD COLUMN idempotency_key TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX requests_requester_idempotency_key_uniq ON requests (requester, idempotency_key)
    WHERE idempotency_key <> '';

