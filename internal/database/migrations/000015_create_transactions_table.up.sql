CREATE TABLE transactions (
    id                 BIGSERIAL PRIMARY KEY,
    uuid               UUID NOT NULL UNIQUE,
    reference_type     VARCHAR(255) NULL,
    reference_id       BIGINT NULL,
    customer_id        BIGINT NULL REFERENCES users (id) ON DELETE SET NULL,
    kitchen_id         BIGINT NULL REFERENCES kitchens (id) ON DELETE SET NULL,
    rider_id           BIGINT NULL REFERENCES users (id) ON DELETE SET NULL,
    type               VARCHAR(255) NOT NULL,
    direction          VARCHAR(255) NOT NULL,
    status             VARCHAR(255) NOT NULL DEFAULT 'pending',
    payment_provider   VARCHAR(255) NULL,
    payment_method     VARCHAR(255) NULL,
    provider_reference VARCHAR(255) NULL,
    provider_payload   JSONB NULL,
    amount             NUMERIC(12, 2) NOT NULL,
    fee_amount         NUMERIC(12, 2) NOT NULL DEFAULT 0,
    tax_amount         NUMERIC(12, 2) NOT NULL DEFAULT 0,
    tip_amount         NUMERIC(12, 2) NOT NULL DEFAULT 0,
    discount_amount    NUMERIC(12, 2) NOT NULL DEFAULT 0,
    net_amount         NUMERIC(12, 2) NOT NULL,
    currency           VARCHAR(3) NOT NULL DEFAULT 'NGN',
    initiated_at       TIMESTAMPTZ NULL,
    processed_at       TIMESTAMPTZ NULL,
    failed_at          TIMESTAMPTZ NULL,
    failure_code       VARCHAR(255) NULL,
    failure_reason     TEXT NULL,
    metadata           JSONB NULL,
    created_at         TIMESTAMPTZ NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NULL DEFAULT NOW(),
    deleted_at         TIMESTAMPTZ NULL
);

CREATE INDEX transactions_reference_type_reference_id_index
    ON transactions (reference_type, reference_id);
CREATE INDEX transactions_status_processed_at_index
    ON transactions (status, processed_at);
CREATE INDEX transactions_payment_provider_provider_reference_index
    ON transactions (payment_provider, provider_reference);
CREATE INDEX transactions_customer_id_created_at_index
    ON transactions (customer_id, created_at);
CREATE INDEX transactions_kitchen_id_created_at_index
    ON transactions (kitchen_id, created_at);
CREATE INDEX transactions_rider_id_created_at_index
    ON transactions (rider_id, created_at);
CREATE INDEX transactions_type_status_index
    ON transactions (type, status);
CREATE INDEX transactions_initiated_at_index
    ON transactions (initiated_at);
