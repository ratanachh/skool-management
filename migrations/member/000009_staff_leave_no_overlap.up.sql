-- A staff member must never hold two active (PENDING or APPROVED) leaves on the same day. The
-- service checks this first; this constraint is the guarantee when two requests race past it.
--
-- This fails if a school already has overlapping active leaves for one staff member. Find them
-- first, and reject or shorten the extra leave:
--   SELECT a.school_id, a.staff_id, a.id, b.id FROM staff_leaves a
--     JOIN staff_leaves b ON a.school_id = b.school_id AND a.staff_id = b.staff_id AND a.id < b.id
--    WHERE a.status IN ('PENDING', 'APPROVED') AND b.status IN ('PENDING', 'APPROVED')
--      AND daterange(a.start_date, a.end_date, '[]') && daterange(b.start_date, b.end_date, '[]');
CREATE EXTENSION IF NOT EXISTS btree_gist;
ALTER TABLE staff_leaves
    ADD CONSTRAINT ex_staff_leave_active_dates
    EXCLUDE USING gist (
        school_id WITH =,
        staff_id WITH =,
        daterange(start_date, end_date, '[]') WITH &&
    )
    WHERE (status IN ('PENDING', 'APPROVED'));
