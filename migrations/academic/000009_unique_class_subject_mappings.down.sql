-- Drops the mapping key; the copies the up migration removed are not restored (they were identical).
DROP INDEX IF EXISTS uq_class_subject_mappings;
