CREATE TABLE order_items (
    id                   BIGSERIAL PRIMARY KEY,
    order_id             BIGINT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    product_id           BIGINT NOT NULL REFERENCES products (id) ON DELETE CASCADE,
    product_name         VARCHAR(255) NOT NULL,
    product_description  TEXT NULL,
    unit_price           NUMERIC(8, 2) NOT NULL,
    quantity             INTEGER NOT NULL,
    total_price          NUMERIC(10, 2) NOT NULL,
    special_instructions TEXT NULL,
    created_at           TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE INDEX order_items_order_id_index ON order_items (order_id);
CREATE INDEX order_items_product_id_index ON order_items (product_id);
