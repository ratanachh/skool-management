-- Line items of one invoice are inserted in one transaction, so they share created_at and
-- ORDER BY created_at gave no defined order. position records each line's place on its invoice.
-- Existing rows are numbered by created_at, then id (the best order still recoverable).
ALTER TABLE platform_invoice_line_items ADD COLUMN IF NOT EXISTS position INT;

UPDATE platform_invoice_line_items li
SET position = ordered.position
FROM (
    SELECT id, ROW_NUMBER() OVER (PARTITION BY invoice_id ORDER BY created_at, id) - 1 AS position
    FROM platform_invoice_line_items
) ordered
WHERE li.id = ordered.id;

ALTER TABLE platform_invoice_line_items ALTER COLUMN position SET NOT NULL;

CREATE UNIQUE INDEX IF NOT EXISTS uq_platform_invoice_line_items_position
    ON platform_invoice_line_items(invoice_id, position);
