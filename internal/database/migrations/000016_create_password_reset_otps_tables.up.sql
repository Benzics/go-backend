CREATE TABLE password_reset_otps (
    identifier_type VARCHAR(20) NOT NULL CHECK (identifier_type IN ('email', 'phone')),
    identifier      VARCHAR(255) NOT NULL,
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    otp_hash        VARCHAR(64) NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (identifier_type, identifier)
);

CREATE INDEX password_reset_otps_expires_at_index ON password_reset_otps (expires_at);

CREATE TABLE password_reset_sessions (
    token_hash      VARCHAR(64) PRIMARY KEY,
    user_id         BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    identifier_type VARCHAR(20) NOT NULL CHECK (identifier_type IN ('email', 'phone')),
    identifier      VARCHAR(255) NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX password_reset_sessions_user_id_index ON password_reset_sessions (user_id);
CREATE INDEX password_reset_sessions_expires_at_index ON password_reset_sessions (expires_at);
