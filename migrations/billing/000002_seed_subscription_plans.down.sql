DELETE FROM subscription_plans
WHERE id IN ('plan-starter-monthly', 'plan-growth-monthly', 'plan-enterprise-monthly', 'plan-public-free',
             'plan-public-pro', 'plan-public-flex')
  AND NOT EXISTS (SELECT 1 FROM tenant_subscriptions s WHERE s.plan_id = subscription_plans.id);
