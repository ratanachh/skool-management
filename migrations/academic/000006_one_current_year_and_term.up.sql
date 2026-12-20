-- One current academic year per school, and one current term per academic year (ADR-005 section 3).
--
-- golang-migrate sends this file as one multi-statement query, so the clean-up, the kept list and
-- both indexes are one implicit transaction: if any statement fails, every flag stays as it was and
-- the version is left dirty (see docs/ops runbook for M1).
--
-- Schools that already have more than one current row keep exactly one:
--   years: the greatest (updated_at, created_at, id) per school. Only create-as-current and
--          set-active stamp a current year, so updated_at is the school's last choice.
--   terms: the greatest (created_at, id) per (school, year). Terms have no set-active, so the last
--          term created as current is the last choice; updated_at is not used.
-- Clearing stamps nothing.
--
-- Every cleared row is recorded by ID (no names) in academic_current_flags_cleared, in the same
-- transaction, so the flags can be restored by hand even when an ordinary service start applied
-- this migration. The down migration keeps that table.

CREATE TABLE IF NOT EXISTS academic_current_flags_cleared (
    id BIGSERIAL PRIMARY KEY,
    row_kind VARCHAR(8) NOT NULL CHECK (row_kind IN ('year', 'term')),
    school_id VARCHAR(64) NOT NULL,
    row_id VARCHAR(64) NOT NULL,
    kept_id VARCHAR(64) NOT NULL,
    cleared_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_academic_current_flags_cleared_school
    ON academic_current_flags_cleared (school_id, row_kind);

WITH ranked AS (
    SELECT id, school_id,
           first_value(id) OVER w AS kept_id,
           row_number() OVER w AS rank
    FROM academic_years
    WHERE is_current
    WINDOW w AS (PARTITION BY school_id ORDER BY updated_at DESC, created_at DESC, id DESC)
), cleared AS (
    UPDATE academic_years y
    SET is_current = FALSE
    FROM ranked r
    WHERE y.id = r.id AND y.school_id = r.school_id AND r.rank > 1
    RETURNING y.id, y.school_id, r.kept_id
)
INSERT INTO academic_current_flags_cleared (row_kind, school_id, row_id, kept_id)
SELECT 'year', school_id, id, kept_id FROM cleared;

WITH ranked AS (
    SELECT id, school_id,
           first_value(id) OVER w AS kept_id,
           row_number() OVER w AS rank
    FROM academic_terms
    WHERE is_current
    WINDOW w AS (PARTITION BY school_id, academic_year_id ORDER BY created_at DESC, id DESC)
), cleared AS (
    UPDATE academic_terms t
    SET is_current = FALSE
    FROM ranked r
    WHERE t.id = r.id AND t.school_id = r.school_id AND r.rank > 1
    RETURNING t.id, t.school_id, r.kept_id
)
INSERT INTO academic_current_flags_cleared (row_kind, school_id, row_id, kept_id)
SELECT 'term', school_id, id, kept_id FROM cleared;

-- No IF NOT EXISTS: an object already holding either name is a fault, and must stop the migration
-- (and so roll back the clean-up above) instead of being skipped.
CREATE UNIQUE INDEX uq_academic_years_one_current
    ON academic_years (school_id) WHERE is_current;

CREATE UNIQUE INDEX uq_academic_terms_one_current
    ON academic_terms (school_id, academic_year_id) WHERE is_current;
