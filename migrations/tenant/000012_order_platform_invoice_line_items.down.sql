DROP INDEX IF EXISTS uq_platform_invoice_line_items_position;
ALTER TABLE platform_invoice_line_items DROP COLUMN IF EXISTS position;
