CREATE TYPE resource_tier AS ENUM ('tier_a', 'tier_b', 'tier_c');
CREATE TYPE request_status AS ENUM ('pending', 'settled', 'failed', 'cancelled');

CREATE TABLE resources (
    code        VARCHAR(32)             PRIMARY KEY,
    name        TEXT NOT NULL,
    tier        resource_tier NOT NULL,
    available   INT NOT NULL            CHECK (available >= 0),
    unit_cents  BIGINT NOT NULL         CHECK (unit_cents > 0),
    discount    INT NOT NULL            DEFAULT 0 CHECK (discount BETWEEN 0 AND 100),
    created_at  TIMESTAMPTZ NOT NULL    DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL    DEFAULT now()
);
CREATE INDEX resources_tier_idx ON resources (tier);

CREATE TABLE requests (
    id              TEXT                        PRIMARY KEY,
    requester       TEXT NOT NULL,
    status          request_status NOT NULL,
    amount_cents    BIGINT NOT NULL             CHECK (amount_cents >= 0),
    currency        CHAR(3) NOT NULL,
    receipt_key     TEXT NOT NULL               DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL        DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL        DEFAULT now()
);
CREATE INDEX requests_requester_idx ON requests (requester DESC);
CREATE INDEX requests_created_at_idx ON requests (created_at DESC);
CREATE UNIQUE INDEX requests_receipt_key_uniq ON requests (receipt_key)
    WHERE receipt_key <> '';

CREATE TABLE request_lines (
    id              BIGSERIAL               PRIMARY KEY,
    request_id      TEXT NOT NULL           REFERENCES requests (id) ON DELETE CASCADE,
    resource_code   VARCHAR(32) NOT NULL    REFERENCES resources (code) ON DELETE RESTRICT,
    qty             INT NOT NULL            CHECK (qty > 0),
    unit_cents      BIGINT NOT NULL         CHECK (unit_cents > 0),
    discount        INT NOT NULL                DEFAULT 0 CHECK (discount BETWEEN 0 AND 100),
    total_cents     BIGINT NOT NULL         CHECK (total_cents >= 0),
    CONSTRAINT request_lines_total_not_above_gross
        CHECK (total_cents <= unit_cents * qty)
);
CREATE INDEX request_lines_request_id_idx ON request_lines (request_id);

