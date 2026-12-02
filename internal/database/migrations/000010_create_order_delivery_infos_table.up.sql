CREATE TABLE order_delivery_infos (
    id                    BIGSERIAL PRIMARY KEY,
    order_id              BIGINT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    user_address_id       BIGINT NULL REFERENCES user_addresses (id) ON DELETE SET NULL,
    customer_name         VARCHAR(255) NOT NULL,
    customer_email        VARCHAR(255) NOT NULL,
    customer_phone        VARCHAR(255) NULL,
    delivery_address      TEXT NOT NULL,
    delivery_city         VARCHAR(255) NOT NULL,
    delivery_state        VARCHAR(255) NOT NULL,
    delivery_postal_code  VARCHAR(255) NULL,
    delivery_latitude     NUMERIC(10, 8) NULL,
    delivery_longitude    NUMERIC(11, 8) NULL,
    delivery_instructions TEXT NULL,
    scheduled_for         TIMESTAMPTZ NULL,
    is_urgent             BOOLEAN NOT NULL DEFAULT FALSE,
    rider_name            VARCHAR(255) NULL,
    rider_phone           VARCHAR(255) NULL,
    created_at            TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE INDEX order_delivery_infos_order_id_index ON order_delivery_infos (order_id);
CREATE INDEX order_delivery_infos_user_address_id_index ON order_delivery_infos (user_address_id);
CREATE INDEX order_delivery_infos_scheduled_for_index ON order_delivery_infos (scheduled_for);
CREATE INDEX order_delivery_infos_is_urgent_index ON order_delivery_infos (is_urgent);
