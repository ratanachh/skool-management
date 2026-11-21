-- Restores the legacy default plan name and column default. Schools keep their real plan IDs: the
-- legacy names named no plan, so changing them back would only break their subscriptions again.
UPDATE platform_settings SET field_value = 'starter'
WHERE tenant_id IS NULL AND section = 'subscription' AND field_name = 'default_plan_id'
  AND field_value = 'plan-starter-monthly';

ALTER TABLE tenants ALTER COLUMN plan_id SET DEFAULT 'standard';
