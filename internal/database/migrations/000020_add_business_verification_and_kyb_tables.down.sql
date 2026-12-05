DROP TABLE IF EXISTS kitchen_kyb_submissions;

ALTER TABLE kitchens
    DROP CONSTRAINT IF EXISTS kitchens_business_verification_status_check;

ALTER TABLE kitchens
    DROP COLUMN IF EXISTS business_verified_at,
    DROP COLUMN IF EXISTS business_verification_completed_at,
    DROP COLUMN IF EXISTS business_verification_status,
    DROP COLUMN IF EXISTS is_business_registered;
