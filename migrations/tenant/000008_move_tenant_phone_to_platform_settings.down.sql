ALTER TABLE tenants ADD COLUMN phone VARCHAR(50);

-- The setting has no length limit, unlike the column.
UPDATE tenants t SET phone = LEFT(s.field_value, 50)
FROM platform_settings s
WHERE s.tenant_id = t.id AND s.section = 'general' AND s.field_name = 'support_phone';

DELETE FROM platform_settings WHERE tenant_id IS NOT NULL AND section = 'general' AND field_name = 'support_phone';
