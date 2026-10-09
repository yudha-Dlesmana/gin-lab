DROP INDEX IF EXISTS requests_requester_idempotency_key_uniq;
ALTER TABLE requests DROP COLUMN IF EXISTS idempotency_key;
