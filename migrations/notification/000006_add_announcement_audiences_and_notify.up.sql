-- Noticeboard: a notice names any mix of the reader groups (parents, students, teachers) and
-- whether its posting sent a push. target_audience stays for older rows and clients; audiences is
-- what readers are matched on.
ALTER TABLE announcements
    ADD COLUMN IF NOT EXISTS audiences TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS notify BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE announcements
    ADD CONSTRAINT announcements_audiences_known
    CHECK (audiences <@ ARRAY['PARENTS', 'STUDENTS', 'TEACHERS']::TEXT[]);

UPDATE announcements SET audiences = CASE target_audience
    WHEN 'ALL' THEN ARRAY['PARENTS', 'STUDENTS', 'TEACHERS']::TEXT[]
    WHEN 'PARENTS' THEN ARRAY['PARENTS']::TEXT[]
    WHEN 'STUDENTS' THEN ARRAY['STUDENTS']::TEXT[]
    WHEN 'TEACHERS' THEN ARRAY['TEACHERS']::TEXT[]
    ELSE '{}'::TEXT[]
END
WHERE audiences = '{}';
