-- One login maps to at most one staff record and at most one guardian record per school.
-- Records without a login (user_id NULL) are not limited.
--
-- This fails if a school already has two staff or two guardian records with the same login. Find
-- them first, and unlink or merge the extra records:
--   SELECT 'staff_members' AS tbl, school_id, user_id, COUNT(*) FROM staff_members
--    WHERE user_id IS NOT NULL GROUP BY school_id, user_id HAVING COUNT(*) > 1
--   UNION ALL
--   SELECT 'guardians', school_id, user_id, COUNT(*) FROM guardians
--    WHERE user_id IS NOT NULL GROUP BY school_id, user_id HAVING COUNT(*) > 1;
CREATE UNIQUE INDEX IF NOT EXISTS uq_staff_members_school_user
    ON staff_members (school_id, user_id) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_guardians_school_user
    ON guardians (school_id, user_id) WHERE user_id IS NOT NULL;
