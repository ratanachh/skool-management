-- These settings are now enforced, so values that were harmless while nothing read them need correcting.
-- Only the original seeded values change: anything a super admin chose is left alone.

-- New schools take this plan, and the platform's plans are named starter, not standard.
UPDATE platform_settings SET field_value = 'starter'
WHERE tenant_id IS NULL AND section = 'subscription' AND field_name = 'default_plan_id' AND field_value = 'standard';

-- Matches the quota new schools have always had.
UPDATE platform_settings SET field_value = '10000'
WHERE tenant_id IS NULL AND section = 'subscription' AND field_name = 'default_storage_mb' AND field_value = '10240';

-- Would let anyone browsing from the web server's own machine, and in development everyone, through
-- maintenance. Super admins always get through, so nobody needs these.
DELETE FROM platform_settings
WHERE tenant_id IS NULL AND section = 'maintenance' AND field_name = 'allowed_ips'
  AND field_value::jsonb = '["127.0.0.1", "::1"]'::jsonb;

-- Pages now show these, and no such files were ever published.
DELETE FROM platform_settings
WHERE tenant_id IS NULL AND section = 'general'
  AND ((field_name = 'logo_url' AND field_value = '/branding/platform-logo.png')
    OR (field_name = 'favicon_url' AND field_value = '/branding/favicon.ico'));
