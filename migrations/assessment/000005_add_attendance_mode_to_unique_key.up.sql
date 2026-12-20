-- Add normalized attendance_mode to the attendance uniqueness key (FU-I2-15, ADR-005 §12 K).
-- Preserves all existing rows; widens the key so DAILY and PERIOD records do not collide.
CREATE UNIQUE INDEX uq_attendance_student_date_mode_period
    ON attendance_records (school_id, student_id, date, UPPER(attendance_mode), COALESCE(period_id, ''));

DROP INDEX IF EXISTS uq_attendance_student_date_period;
