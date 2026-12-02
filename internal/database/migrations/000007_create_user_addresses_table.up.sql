CREATE TABLE user_addresses (
    id            BIGSERIAL PRIMARY KEY,
    user_id       BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    label         VARCHAR(255) NULL,
    contact_name  VARCHAR(255) NULL,
    contact_phone VARCHAR(255) NULL,
    address       TEXT NOT NULL,
    city          VARCHAR(255) NOT NULL,
    state         VARCHAR(255) NOT NULL,
    postal_code   VARCHAR(255) NULL,
    latitude      NUMERIC(10, 8) NULL,
    longitude     NUMERIC(11, 8) NULL,
    is_default    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE INDEX user_addresses_user_id_index ON user_addresses (user_id);
CREATE INDEX user_addresses_user_id_is_default_index ON user_addresses (user_id, is_default);
