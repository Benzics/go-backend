ALTER TABLE kitchens
    ADD COLUMN IF NOT EXISTS profile_completed_at TIMESTAMPTZ NULL;

UPDATE kitchens
SET profile_completed_at = COALESCE(updated_at, created_at, NOW())
WHERE profile_completed_at IS NULL
  AND BTRIM(address) <> '';
