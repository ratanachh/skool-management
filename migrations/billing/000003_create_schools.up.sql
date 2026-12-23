-- billing-service's copy of each school's name and subdomain, which subscriptions answer with (the
-- tenants join of tenant-service days). Fed by tenant-service's tenant.school.registered and
-- settings_updated events; filled from tenants by the copy tool (I4-D1). source_event_at is the time
-- of the event the row came from, so an older event never overwrites a newer one.
CREATE TABLE IF NOT EXISTS schools (
    tenant_id       VARCHAR(64) PRIMARY KEY,
    name            VARCHAR(255) NOT NULL,
    subdomain       VARCHAR(63) NOT NULL,
    source_event_at TIMESTAMP WITH TIME ZONE NOT NULL
);
