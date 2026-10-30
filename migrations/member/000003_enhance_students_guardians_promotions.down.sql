DROP TABLE IF EXISTS student_progressions;
DROP TABLE IF EXISTS student_guardians;
DROP TABLE IF EXISTS guardians;

ALTER TABLE students
    DROP COLUMN IF EXISTS academic_year_id,
    DROP COLUMN IF EXISTS enrollment_date,
    DROP COLUMN IF EXISTS blood_group,
    DROP COLUMN IF EXISTS nationality,
    DROP COLUMN IF EXISTS native_language,
    DROP COLUMN IF EXISTS photo_url,
    DROP COLUMN IF EXISTS medical_notes,
    DROP COLUMN IF EXISTS previous_school,
    DROP COLUMN IF EXISTS kyc_documents,
    DROP COLUMN IF EXISTS transfer_certificate_no,
    DROP COLUMN IF EXISTS withdrawal_reason,
    DROP COLUMN IF EXISTS withdrawn_at;
