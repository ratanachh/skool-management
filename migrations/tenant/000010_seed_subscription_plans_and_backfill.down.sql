DELETE FROM tenant_subscriptions WHERE id LIKE 'sub-%';
DELETE FROM tenants WHERE id IN ('tenant-angkorwat-uuid-003', 'tenant-ppmodel-uuid-004');
DELETE FROM subscription_plans WHERE id IN (
    'plan-starter-monthly',
    'plan-growth-monthly',
    'plan-enterprise-monthly',
    'plan-public-free',
    'plan-public-pro',
    'plan-public-flex'
);

