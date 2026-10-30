-- 000002_enhance_attendance_records_table.up.sql

ALTER TABLE attendance_records
    ADD COLUMN IF NOT EXISTS attendance_mode VARCHAR(20) NOT NULL DEFAULT 'DAILY',
    ADD COLUMN IF NOT EXISTS period_id VARCHAR(64),
    ADD COLUMN IF NOT EXISTS subject_id VARCHAR(64),
    ADD COLUMN IF NOT EXISTS taken_by_teacher_id VARCHAR(64),
    ADD COLUMN IF NOT EXISTS arrival_time VARCHAR(10),
    ADD COLUMN IF NOT EXISTS excuse_reason TEXT,
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW();

-- Create unique index to ensure idempotency on student-date-period attendance marking
CREATE UNIQUE INDEX IF NOT EXISTS uq_attendance_student_date_period 
    ON attendance_records(school_id, student_id, date, COALESCE(period_id, ''));

CREATE INDEX IF NOT EXISTS idx_attendance_school_date_section 
    ON attendance_records(school_id, section_id, date);

CREATE INDEX IF NOT EXISTS idx_attendance_school_mode_date 
    ON attendance_records(school_id, attendance_mode, date);

CREATE INDEX IF NOT EXISTS idx_attendance_school_status 
    ON attendance_records(school_id, status);
