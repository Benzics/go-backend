ALTER TABLE kitchens
    ADD COLUMN IF NOT EXISTS is_business_registered BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS business_verification_status VARCHAR(32) NOT NULL DEFAULT 'not_started',
    ADD COLUMN IF NOT EXISTS business_verification_completed_at TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS business_verified_at TIMESTAMPTZ NULL;

ALTER TABLE kitchens
    DROP CONSTRAINT IF EXISTS kitchens_business_verification_status_check;

ALTER TABLE kitchens
    ADD CONSTRAINT kitchens_business_verification_status_check
        CHECK (business_verification_status IN ('not_started', 'unregistered', 'pending', 'approved', 'rejected'));

CREATE TABLE IF NOT EXISTS kitchen_kyb_submissions (
    id                BIGSERIAL PRIMARY KEY,
    kitchen_id        BIGINT NOT NULL REFERENCES kitchens (id) ON DELETE CASCADE,
    registration_type VARCHAR(50) NOT NULL,
    bn_number         VARCHAR(100) NOT NULL,
    tin               VARCHAR(100) NOT NULL,
    cac_document      VARCHAR(255) NOT NULL,
    status            VARCHAR(32) NOT NULL DEFAULT 'pending',
    rejection_reason  TEXT NULL,
    reviewed_by       BIGINT NULL REFERENCES users (id) ON DELETE SET NULL,
    reviewed_at       TIMESTAMPTZ NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT kitchen_kyb_submissions_registration_type_check
        CHECK (registration_type IN ('sole_proprietorship', 'limited_liability_company')),
    CONSTRAINT kitchen_kyb_submissions_status_check
        CHECK (status IN ('pending', 'approved', 'rejected'))
);

CREATE INDEX IF NOT EXISTS kitchen_kyb_submissions_kitchen_id_index
    ON kitchen_kyb_submissions (kitchen_id);
CREATE INDEX IF NOT EXISTS kitchen_kyb_submissions_status_index
    ON kitchen_kyb_submissions (status);
CREATE INDEX IF NOT EXISTS kitchen_kyb_submissions_created_at_index
    ON kitchen_kyb_submissions (created_at DESC);
