CREATE TABLE kitchens (
    id            BIGSERIAL PRIMARY KEY,
    user_id       BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name          VARCHAR(255) NOT NULL,
    slug          VARCHAR(255) NULL UNIQUE,
    description   TEXT NULL,
    address       VARCHAR(255) NOT NULL,
    city          VARCHAR(255) NULL,
    state         VARCHAR(255) NULL,
    latitude      NUMERIC(10, 8) NULL,
    longitude     NUMERIC(11, 8) NULL,
    cover_photo   VARCHAR(255) NULL,
    profile_photo VARCHAR(255) NULL,
    is_active     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE INDEX kitchens_user_id_index ON kitchens (user_id);
