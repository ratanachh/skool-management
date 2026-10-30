-- 000002_enhance_attendance_records_table.down.sql

DROP INDEX IF EXISTS idx_attendance_school_status;
DROP INDEX IF EXISTS idx_attendance_school_mode_date;
DROP INDEX IF EXISTS idx_attendance_school_date_section;
DROP INDEX IF EXISTS uq_attendance_student_date_period;

ALTER TABLE attendance_records
    DROP COLUMN IF EXISTS updated_at,
    DROP COLUMN IF EXISTS excuse_reason,
    DROP COLUMN IF EXISTS arrival_time,
    DROP COLUMN IF EXISTS taken_by_teacher_id,
    DROP COLUMN IF EXISTS subject_id,
    DROP COLUMN IF EXISTS period_id,
    DROP COLUMN IF EXISTS attendance_mode;
