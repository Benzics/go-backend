CREATE TABLE users (
    id                  BIGSERIAL PRIMARY KEY,
    name                VARCHAR(255) NOT NULL,
    email               VARCHAR(255) NOT NULL UNIQUE,
    phone               VARCHAR(255) NULL,
    email_verified_at   TIMESTAMPTZ NULL,
    password            VARCHAR(255) NOT NULL,
    role                VARCHAR(255) NOT NULL DEFAULT 'customer'
                        CHECK (role IN ('customer', 'admin', 'kitchen', 'rider', 'shareholder')),
    status              VARCHAR(255) NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active', 'inactive')),
    delivery_status     VARCHAR(255) NULL
                        CHECK (delivery_status IN ('online', 'busy', 'offline')),
    onboarding_complete BOOLEAN NOT NULL DEFAULT FALSE,
    remember_token      VARCHAR(100) NULL,
    created_at          TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE TABLE password_reset_tokens (
    email      VARCHAR(255) PRIMARY KEY,
    token      VARCHAR(255) NOT NULL,
    created_at TIMESTAMPTZ NULL
);

CREATE TABLE sessions (
    id            VARCHAR(255) PRIMARY KEY,
    user_id       BIGINT NULL,
    ip_address    VARCHAR(45) NULL,
    user_agent    TEXT NULL,
    payload       TEXT NOT NULL,
    last_activity INTEGER NOT NULL
);

CREATE INDEX sessions_user_id_index ON sessions (user_id);
CREATE INDEX sessions_last_activity_index ON sessions (last_activity);
