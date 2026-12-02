CREATE TABLE menu_product (
    menu_id    BIGINT NOT NULL REFERENCES menus (id) ON DELETE CASCADE,
    product_id BIGINT NOT NULL REFERENCES products (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NULL DEFAULT NOW(),

    PRIMARY KEY (menu_id, product_id)
);

CREATE INDEX menu_product_product_id_index ON menu_product (product_id);
