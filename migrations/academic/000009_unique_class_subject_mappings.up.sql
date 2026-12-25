-- One mapping per school, class, section (none for the whole class), subject and teacher (none for no
-- teacher). A second identical mapping adds no access and no lesson, so the copies made before this key
-- existed go: the oldest of each group stays (earliest created_at, then lowest id) and every other row
-- of the group is removed. Mappings with any difference (another section, subject or teacher) all stay.
DELETE FROM class_subject_mappings m
USING class_subject_mappings keep
WHERE keep.school_id = m.school_id
  AND keep.class_id = m.class_id
  AND COALESCE(keep.section_id, '') = COALESCE(m.section_id, '')
  AND keep.subject_id = m.subject_id
  AND COALESCE(keep.teacher_id, '') = COALESCE(m.teacher_id, '')
  AND (keep.created_at, keep.id) < (m.created_at, m.id);

CREATE UNIQUE INDEX IF NOT EXISTS uq_class_subject_mappings
    ON class_subject_mappings (school_id, class_id, COALESCE(section_id, ''), subject_id, COALESCE(teacher_id, ''));
