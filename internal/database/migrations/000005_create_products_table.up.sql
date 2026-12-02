CREATE TABLE products (
    id                    BIGSERIAL PRIMARY KEY,
    kitchen_id            BIGINT NOT NULL REFERENCES kitchens (id) ON DELETE CASCADE,
    name                  VARCHAR(255) NOT NULL,
    slug                  VARCHAR(255) NOT NULL,
    description           TEXT NULL,
    price                 NUMERIC(8, 2) NOT NULL,
    image_1_url           VARCHAR(255) NULL,
    image_2_url           VARCHAR(255) NULL,
    image_3_url           VARCHAR(255) NULL,
    is_available          BOOLEAN NOT NULL DEFAULT TRUE,
    is_pickup_available   BOOLEAN NOT NULL DEFAULT TRUE,
    is_delivery_available BOOLEAN NOT NULL DEFAULT TRUE,
    created_at            TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NULL DEFAULT NOW(),

    UNIQUE (kitchen_id, slug)
);
