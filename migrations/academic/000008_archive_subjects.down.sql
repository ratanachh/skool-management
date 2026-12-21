-- Undoes M-arch: the four subject keys delete their rows with the subject again (CASCADE) and archived_at
-- goes, so every archived subject is visible and usable again. Run it by hand before starting an
-- academic-service image older than 000008 (ADR-006 section 9, O-2).
DO $$
DECLARE
    t TEXT;
    c TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['class_subject_mappings', 'timetable_slots', 'lesson_plans', 'study_materials'] LOOP
        SELECT con.conname INTO c
        FROM pg_constraint con
        JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = ANY (con.conkey)
        WHERE con.contype = 'f' AND con.conrelid = t::regclass AND con.confrelid = 'subjects'::regclass
          AND att.attname = 'subject_id';
        IF c IS NULL THEN
            RAISE EXCEPTION 'no subject foreign key on %', t;
        END IF;
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', t, c);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I FOREIGN KEY (subject_id) REFERENCES subjects(id) ON DELETE CASCADE', t, c);
    END LOOP;
END $$;

ALTER TABLE subjects DROP COLUMN IF EXISTS archived_at;
