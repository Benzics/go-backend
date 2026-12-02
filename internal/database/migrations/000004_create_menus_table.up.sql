CREATE TABLE menus (
    id          BIGSERIAL PRIMARY KEY,
    kitchen_id  BIGINT NOT NULL REFERENCES kitchens (id) ON DELETE CASCADE,
    name        VARCHAR(255) NOT NULL,
    slug        VARCHAR(255) NOT NULL,
    description TEXT NULL,
    is_active   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NULL DEFAULT NOW(),

    UNIQUE (kitchen_id, slug)
);
