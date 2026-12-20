ALTER TABLE payroll_runs DROP CONSTRAINT IF EXISTS ex_payroll_run_active_period;
DROP INDEX IF EXISTS uq_payroll_run_active_label;
-- Restoring the old constraint fails if a cancelled period was run again under its label;
-- cancel or rename those runs first. btree_gist is left installed: other objects may use it.
ALTER TABLE payroll_runs ADD CONSTRAINT uq_payroll_run_period UNIQUE (school_id, period_label);
