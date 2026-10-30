ALTER TABLE students
    ADD COLUMN IF NOT EXISTS academic_year_id VARCHAR(64),
    ADD COLUMN IF NOT EXISTS enrollment_date DATE,
    ADD COLUMN IF NOT EXISTS blood_group VARCHAR(10),
    ADD COLUMN IF NOT EXISTS nationality VARCHAR(100),
    ADD COLUMN IF NOT EXISTS native_language VARCHAR(100),
    ADD COLUMN IF NOT EXISTS photo_url TEXT,
    ADD COLUMN IF NOT EXISTS medical_notes TEXT,
    ADD COLUMN IF NOT EXISTS previous_school TEXT,
    ADD COLUMN IF NOT EXISTS kyc_documents JSONB DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS transfer_certificate_no VARCHAR(100),
    ADD COLUMN IF NOT EXISTS withdrawal_reason TEXT,
    ADD COLUMN IF NOT EXISTS withdrawn_at TIMESTAMP WITH TIME ZONE;

CREATE INDEX IF NOT EXISTS idx_students_year ON students(school_id, academic_year_id);
CREATE INDEX IF NOT EXISTS idx_students_status ON students(school_id, status);

CREATE TABLE IF NOT EXISTS guardians (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    user_id VARCHAR(64),
    first_name VARCHAR(100) NOT NULL,
    last_name VARCHAR(100) NOT NULL,
    relationship VARCHAR(50) NOT NULL DEFAULT 'LEGAL_GUARDIAN',
    email VARCHAR(255),
    phone VARCHAR(50),
    occupation VARCHAR(100),
    address TEXT,
    is_primary BOOLEAN NOT NULL DEFAULT FALSE,
    emergency_contact BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_guardians_school ON guardians(school_id);
CREATE INDEX IF NOT EXISTS idx_guardians_email ON guardians(school_id, email);
CREATE INDEX IF NOT EXISTS idx_guardians_phone ON guardians(school_id, phone);

CREATE TABLE IF NOT EXISTS student_guardians (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    student_id VARCHAR(64) NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    guardian_id VARCHAR(64) NOT NULL REFERENCES guardians(id) ON DELETE CASCADE,
    relationship VARCHAR(50) NOT NULL DEFAULT 'LEGAL_GUARDIAN',
    is_primary BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_student_guardian UNIQUE (student_id, guardian_id)
);

CREATE INDEX IF NOT EXISTS idx_student_guardians_student ON student_guardians(school_id, student_id);
CREATE INDEX IF NOT EXISTS idx_student_guardians_guardian ON student_guardians(school_id, guardian_id);

CREATE TABLE IF NOT EXISTS student_progressions (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    student_id VARCHAR(64) NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    from_academic_year_id VARCHAR(64),
    to_academic_year_id VARCHAR(64),
    from_class_id VARCHAR(64),
    to_class_id VARCHAR(64),
    from_section_id VARCHAR(64),
    to_section_id VARCHAR(64),
    action VARCHAR(50) NOT NULL, -- PROMOTED, RETAINED, TRANSFERRED, GRADUATED
    notes TEXT,
    processed_by VARCHAR(64),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_student_progressions_student ON student_progressions(school_id, student_id);
CREATE INDEX IF NOT EXISTS idx_student_progressions_action ON student_progressions(school_id, action);
