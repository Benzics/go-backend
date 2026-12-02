CREATE TABLE orders (
    id                   BIGSERIAL PRIMARY KEY,
    order_number         VARCHAR(255) NOT NULL UNIQUE,
    status               VARCHAR(255) NOT NULL DEFAULT 'pending',
    customer_id          BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kitchen_id           BIGINT NOT NULL REFERENCES kitchens (id) ON DELETE CASCADE,
    rider_id             BIGINT NULL REFERENCES users (id) ON DELETE SET NULL,
    subtotal             NUMERIC(10, 2) NOT NULL,
    total_amount         NUMERIC(10, 2) NOT NULL,
    order_placed_at      TIMESTAMPTZ NOT NULL,
    delivered_at         TIMESTAMPTZ NULL,
    is_scheduled         BOOLEAN NOT NULL DEFAULT FALSE,
    is_urgent            BOOLEAN NOT NULL DEFAULT FALSE,
    tracking_code        VARCHAR(255) NULL,
    special_instructions TEXT NULL,
    admin_notes          TEXT NULL,
    created_at           TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE INDEX orders_status_created_at_index ON orders (status, created_at);
CREATE INDEX orders_customer_id_created_at_index ON orders (customer_id, created_at);
CREATE INDEX orders_kitchen_id_created_at_index ON orders (kitchen_id, created_at);
CREATE INDEX orders_rider_id_created_at_index ON orders (rider_id, created_at);
CREATE INDEX orders_order_placed_at_index ON orders (order_placed_at);
