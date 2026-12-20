-- A school must never have two active (not CANCELLED) payroll runs for the same days: each run
-- pays every staff member for its date range, so an overlap pays those days twice. The service
-- checks this under a lock; these constraints are the database guarantee.

-- The label stays unique per school, but only among active runs, so a CANCELLED period can be
-- run again under its own label.
ALTER TABLE payroll_runs DROP CONSTRAINT IF EXISTS uq_payroll_run_period;
CREATE UNIQUE INDEX IF NOT EXISTS uq_payroll_run_active_label
    ON payroll_runs (school_id, period_label)
    WHERE status <> 'CANCELLED';

-- No two active runs of one school may share a day (inclusive ranges, so Sep 1-30 and
-- Sep 30-Oct 30 overlap). btree_gist provides the equality operator class for school_id.
CREATE EXTENSION IF NOT EXISTS btree_gist;
ALTER TABLE payroll_runs
    ADD CONSTRAINT ex_payroll_run_active_period
    EXCLUDE USING gist (
        school_id WITH =,
        daterange(period_start, period_end, '[]') WITH &&
    )
    WHERE (status <> 'CANCELLED');
