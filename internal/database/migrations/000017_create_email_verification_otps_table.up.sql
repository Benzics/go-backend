CREATE TABLE email_verification_otps (
    user_id     BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    email       VARCHAR(255) NOT NULL,
    otp_hash    VARCHAR(64) NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX email_verification_otps_expires_at_index ON email_verification_otps (expires_at);
