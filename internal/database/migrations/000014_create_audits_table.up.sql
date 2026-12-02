CREATE TABLE audits (
    id             BIGSERIAL PRIMARY KEY,
    user_type      VARCHAR(255) NULL,
    user_id        BIGINT NULL,
    event          VARCHAR(255) NOT NULL,
    auditable_type VARCHAR(255) NOT NULL,
    auditable_id   BIGINT NOT NULL,
    old_values     TEXT NULL,
    new_values     TEXT NULL,
    url            TEXT NULL,
    ip_address     VARCHAR(45) NULL,
    user_agent     VARCHAR(1023) NULL,
    tags           VARCHAR(255) NULL,
    created_at     TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE INDEX audits_user_id_user_type_index ON audits (user_id, user_type);
CREATE INDEX audits_auditable_type_auditable_id_index ON audits (auditable_type, auditable_id);
