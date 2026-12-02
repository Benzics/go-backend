CREATE TABLE settings (
    id         BIGSERIAL PRIMARY KEY,
    key        VARCHAR(255) NOT NULL UNIQUE,
    value      TEXT NOT NULL,
    created_at TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NULL DEFAULT NOW()
);
