ALTER TABLE staff_members
    ADD COLUMN IF NOT EXISTS gender VARCHAR(20),
    ADD COLUMN IF NOT EXISTS date_of_birth DATE,
    ADD COLUMN IF NOT EXISTS blood_group VARCHAR(10),
    ADD COLUMN IF NOT EXISTS joining_date DATE,
    ADD COLUMN IF NOT EXISTS qualification TEXT,
    ADD COLUMN IF NOT EXISTS emergency_contact JSONB DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS kyc_documents JSONB DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS status VARCHAR(50) NOT NULL DEFAULT 'ACTIVE',
    ADD COLUMN IF NOT EXISTS homeroom_section_id VARCHAR(64);

CREATE INDEX IF NOT EXISTS idx_staff_status ON staff_members(school_id, status);
CREATE INDEX IF NOT EXISTS idx_staff_department ON staff_members(school_id, department);

CREATE TABLE IF NOT EXISTS staff_leaves (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    staff_id VARCHAR(64) NOT NULL REFERENCES staff_members(id) ON DELETE CASCADE,
    leave_type VARCHAR(50) NOT NULL DEFAULT 'CASUAL',
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    total_days INT NOT NULL DEFAULT 1,
    reason TEXT,
    status VARCHAR(50) NOT NULL DEFAULT 'PENDING',
    applied_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    approved_by VARCHAR(64),
    rejection_reason TEXT,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_leave_dates CHECK (end_date >= start_date)
);

CREATE INDEX IF NOT EXISTS idx_staff_leaves_school ON staff_leaves(school_id);
CREATE INDEX IF NOT EXISTS idx_staff_leaves_staff ON staff_leaves(school_id, staff_id);
CREATE INDEX IF NOT EXISTS idx_staff_leaves_status ON staff_leaves(school_id, status);

CREATE TABLE IF NOT EXISTS staff_reviews (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    staff_id VARCHAR(64) NOT NULL REFERENCES staff_members(id) ON DELETE CASCADE,
    review_date DATE NOT NULL DEFAULT CURRENT_DATE,
    rating INT NOT NULL CHECK (rating >= 1 AND rating <= 5),
    reviewer_id VARCHAR(64),
    reviewer_name VARCHAR(100),
    comments TEXT,
    goals TEXT,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_staff_reviews_school ON staff_reviews(school_id);
CREATE INDEX IF NOT EXISTS idx_staff_reviews_staff ON staff_reviews(school_id, staff_id);
