-- The up migration's clean-up of stored custom domains (letter case, blanks, values without a dot)
-- is not undone: the original values are not kept.
ALTER TABLE tenants DROP CONSTRAINT IF EXISTS tenants_subdomain_is_one_label;
ALTER TABLE tenants DROP CONSTRAINT IF EXISTS tenants_custom_domain_is_host_name;
DROP INDEX IF EXISTS idx_tenants_custom_domain_unique;
