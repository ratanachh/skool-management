ALTER TABLE announcements DROP CONSTRAINT IF EXISTS announcements_audiences_known;
ALTER TABLE announcements DROP COLUMN IF EXISTS notify;
ALTER TABLE announcements DROP COLUMN IF EXISTS audiences;
