-- TRUE once an admin has unlinked a guardian from the student. The guardian contact on the student
-- record then no longer lets a parent register themselves as a guardian: only an admin links again.
ALTER TABLE students ADD COLUMN IF NOT EXISTS guardian_claim_closed BOOLEAN NOT NULL DEFAULT FALSE;
