ALTER TABLE kitchens
    DROP COLUMN IF EXISTS payout_completed_at,
    DROP COLUMN IF EXISTS bank_account_number,
    DROP COLUMN IF EXISTS bank_account_name,
    DROP COLUMN IF EXISTS bank_name;
