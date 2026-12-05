INSERT INTO settings (key, value, created_at, updated_at)
VALUES ('unregistered_sales_limit', '500000', NOW(), NOW())
ON CONFLICT (key) DO NOTHING;
