-- Subject archive (INC2-26, ADR-006 section 2, M-arch). A subject is archived, never deleted: archived_at
-- marks it, and the four tables that point to a subject now refuse a subject delete (RESTRICT) instead of
-- deleting their rows with it (CASCADE). Existing rows already satisfy the keys. One transaction
-- (the file is sent as one batch, so it is one implicit transaction); stop academic-service before running it (O-1).
ALTER TABLE subjects ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ NULL;

DO $$
DECLARE
    t TEXT;
    c TEXT;
BEGIN
    FOREACH t IN ARRAY ARRAY['class_subject_mappings', 'timetable_slots', 'lesson_plans', 'study_materials'] LOOP
        -- The key's name as stored (expected <table>_subject_id_fkey), found rather than assumed.
        SELECT con.conname INTO c
        FROM pg_constraint con
        JOIN pg_attribute att ON att.attrelid = con.conrelid AND att.attnum = ANY (con.conkey)
        WHERE con.contype = 'f' AND con.conrelid = t::regclass AND con.confrelid = 'subjects'::regclass
          AND att.attname = 'subject_id';
        IF c IS NULL THEN
            RAISE EXCEPTION 'no subject foreign key on %', t;
        END IF;
        EXECUTE format('ALTER TABLE %I DROP CONSTRAINT %I', t, c);
        EXECUTE format('ALTER TABLE %I ADD CONSTRAINT %I FOREIGN KEY (subject_id) REFERENCES subjects(id) ON DELETE RESTRICT', t, c);
    END LOOP;
END $$;
