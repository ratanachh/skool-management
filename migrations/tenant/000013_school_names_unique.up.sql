-- Every name a school answers to belongs to that school alone. A subdomain is one label (no dot) and
-- a custom domain is a full host name (at least one dot), so no name can be both a subdomain and a
-- custom domain; custom domains are unique in any letter case.

-- Custom domains are stored trimmed, lower case, without a trailing dot; a blank one is NULL.
UPDATE tenants
SET custom_domain = NULLIF(rtrim(lower(btrim(custom_domain)), '.'), '')
WHERE custom_domain IS NOT NULL;

-- A value without a dot is no host name a browser can reach; its only effect was to answer for a
-- subdomain. It is cleared.
UPDATE tenants
SET custom_domain = NULL
WHERE custom_domain IS NOT NULL AND position('.' IN custom_domain) = 0;

-- Two schools with one custom domain need a person to decide which keeps it.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM tenants
        WHERE custom_domain IS NOT NULL
        GROUP BY custom_domain
        HAVING count(*) > 1
    ) THEN
        RAISE EXCEPTION 'two or more schools share a custom domain: clear the duplicates, then run this migration again';
    END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS idx_tenants_custom_domain_unique
    ON tenants (lower(custom_domain))
    WHERE custom_domain IS NOT NULL;

ALTER TABLE tenants
    ADD CONSTRAINT tenants_custom_domain_is_host_name
    CHECK (custom_domain IS NULL OR (custom_domain = lower(custom_domain) AND position('.' IN custom_domain) > 0));

ALTER TABLE tenants
    ADD CONSTRAINT tenants_subdomain_is_one_label
    CHECK (position('.' IN subdomain) = 0);
