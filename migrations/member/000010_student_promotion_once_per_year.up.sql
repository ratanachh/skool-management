-- A student is promoted at most once into a given academic year. The service checks this first;
-- this index is the guarantee when two promotions of one student race past the check.
--
-- This fails if a student already has two promotions into one academic year. Find them first,
-- and delete the extra history row:
--   SELECT school_id, student_id, to_academic_year_id, COUNT(*) FROM student_progressions
--    WHERE action = 'PROMOTED' AND to_academic_year_id IS NOT NULL
--    GROUP BY school_id, student_id, to_academic_year_id HAVING COUNT(*) > 1;
CREATE UNIQUE INDEX IF NOT EXISTS uq_student_progression_promoted_year
    ON student_progressions (school_id, student_id, to_academic_year_id)
    WHERE action = 'PROMOTED';
