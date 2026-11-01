-- A school's phone becomes its support phone: the general.support_phone setting with its tenant_id, the
-- same setting the platform has globally. A school without one gets no row.
INSERT INTO platform_settings (tenant_id, section, field_name, field_value, value_type, updated_at)
SELECT id, 'general', 'support_phone', phone, 'string', updated_at
FROM tenants
WHERE phone IS NOT NULL AND phone <> '';

ALTER TABLE tenants DROP COLUMN phone;
