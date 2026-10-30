DROP TABLE IF EXISTS staff_reviews;
DROP TABLE IF EXISTS staff_leaves;

ALTER TABLE staff_members
    DROP COLUMN IF EXISTS gender,
    DROP COLUMN IF EXISTS date_of_birth,
    DROP COLUMN IF EXISTS blood_group,
    DROP COLUMN IF EXISTS joining_date,
    DROP COLUMN IF EXISTS qualification,
    DROP COLUMN IF EXISTS emergency_contact,
    DROP COLUMN IF EXISTS kyc_documents,
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS homeroom_section_id;
