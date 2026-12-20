-- Rollback for FU-I2-15: refuses (fails on CREATE UNIQUE INDEX, deleting nothing)
-- when any pupil has both DAILY and PERIOD rows under the same old key.
CREATE UNIQUE INDEX uq_attendance_student_date_period
    ON attendance_records (school_id, student_id, date, COALESCE(period_id, ''));

DROP INDEX IF EXISTS uq_attendance_student_date_mode_period;
