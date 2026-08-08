CREATE TABLE examples (
    id          VARCHAR(20) PRIMARY KEY,
    username    TEXT        NOT NULL UNIQUE,
    ava_key     TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);