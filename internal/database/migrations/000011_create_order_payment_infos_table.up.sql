CREATE TABLE order_payment_infos (
    id                BIGSERIAL PRIMARY KEY,
    order_id          BIGINT NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    payment_method    VARCHAR(255) NULL,
    payment_status    VARCHAR(255) NOT NULL DEFAULT 'pending',
    payment_reference VARCHAR(255) NULL,
    paid_at           TIMESTAMPTZ NULL,
    delivery_fee      NUMERIC(8, 2) NOT NULL DEFAULT 0,
    service_fee       NUMERIC(8, 2) NOT NULL DEFAULT 0,
    tax_amount        NUMERIC(8, 2) NOT NULL DEFAULT 0,
    discount_amount   NUMERIC(8, 2) NOT NULL DEFAULT 0,
    discount_code     VARCHAR(255) NULL,
    refund_amount     NUMERIC(10, 2) NULL,
    refunded_at       TIMESTAMPTZ NULL,
    refund_reason     TEXT NULL,
    created_at        TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NULL DEFAULT NOW()
);

CREATE INDEX order_payment_infos_order_id_index ON order_payment_infos (order_id);
CREATE INDEX order_payment_infos_payment_status_index ON order_payment_infos (payment_status);
CREATE INDEX order_payment_infos_payment_method_index ON order_payment_infos (payment_method);
CREATE INDEX order_payment_infos_paid_at_index ON order_payment_infos (paid_at);
