CREATE TABLE IF NOT EXISTS student_leave_requests (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    student_id VARCHAR(64) NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    requested_by_user_id VARCHAR(64) NOT NULL,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    reason TEXT NOT NULL,
    attachment_url TEXT,
    status VARCHAR(20) NOT NULL DEFAULT 'PENDING',
    reviewed_by_user_id VARCHAR(64),
    rejection_reason TEXT,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_student_leave_requests_school ON student_leave_requests(school_id);
CREATE INDEX IF NOT EXISTS idx_student_leave_requests_student ON student_leave_requests(school_id, student_id);
CREATE INDEX IF NOT EXISTS idx_student_leave_requests_status ON student_leave_requests(school_id, status);

CREATE TABLE IF NOT EXISTS ptm_appointments (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    student_id VARCHAR(64) NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    guardian_id VARCHAR(64) NOT NULL REFERENCES guardians(id) ON DELETE CASCADE,
    staff_id VARCHAR(64) NOT NULL REFERENCES staff_members(id) ON DELETE CASCADE,
    requested_at TIMESTAMP WITH TIME ZONE NOT NULL,
    duration_minutes INT NOT NULL DEFAULT 15,
    agenda TEXT,
    status VARCHAR(20) NOT NULL DEFAULT 'REQUESTED',
    teacher_notes TEXT,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ptm_appointments_school ON ptm_appointments(school_id);
CREATE INDEX IF NOT EXISTS idx_ptm_appointments_guardian ON ptm_appointments(school_id, guardian_id);
CREATE INDEX IF NOT EXISTS idx_ptm_appointments_staff ON ptm_appointments(school_id, staff_id);
CREATE INDEX IF NOT EXISTS idx_ptm_appointments_status ON ptm_appointments(school_id, status);

CREATE INDEX IF NOT EXISTS idx_students_user_id ON students(school_id, user_id);
CREATE INDEX IF NOT EXISTS idx_guardians_user_id ON guardians(school_id, user_id);
CREATE INDEX IF NOT EXISTS idx_staff_user_id ON staff_members(school_id, user_id);
