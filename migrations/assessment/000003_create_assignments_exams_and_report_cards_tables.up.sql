-- 000003_create_assignments_exams_and_report_cards_tables.up.sql

-- 1. Homework Assignments
CREATE TABLE IF NOT EXISTS assignments (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    class_id VARCHAR(64) NOT NULL,
    section_id VARCHAR(64),
    subject_id VARCHAR(64) NOT NULL,
    teacher_id VARCHAR(64) NOT NULL,
    title VARCHAR(255) NOT NULL,
    description TEXT,
    due_date TIMESTAMP WITH TIME ZONE NOT NULL,
    max_marks NUMERIC(5,2) NOT NULL DEFAULT 100.00,
    attachment_url TEXT,
    status VARCHAR(20) NOT NULL DEFAULT 'PUBLISHED',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_assignments_school_class ON assignments(school_id, class_id, section_id);
CREATE INDEX IF NOT EXISTS idx_assignments_teacher ON assignments(school_id, teacher_id);

-- 2. Assignment Submissions
CREATE TABLE IF NOT EXISTS assignment_submissions (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    assignment_id VARCHAR(64) NOT NULL REFERENCES assignments(id) ON DELETE CASCADE,
    student_id VARCHAR(64) NOT NULL,
    submitted_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    submission_file_url TEXT,
    submission_text TEXT,
    status VARCHAR(20) NOT NULL DEFAULT 'SUBMITTED', -- SUBMITTED, GRADED, LATE, RESUBMITTED
    marks_obtained NUMERIC(5,2),
    feedback TEXT,
    graded_by VARCHAR(64),
    graded_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_student_assignment UNIQUE (school_id, assignment_id, student_id)
);

CREATE INDEX IF NOT EXISTS idx_submissions_assignment ON assignment_submissions(school_id, assignment_id);
CREATE INDEX IF NOT EXISTS idx_submissions_student ON assignment_submissions(school_id, student_id);

-- 3. Grading Scales
CREATE TABLE IF NOT EXISTS grading_scales (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    name VARCHAR(100) NOT NULL,
    scale_type VARCHAR(20) NOT NULL DEFAULT 'LETTER', -- LETTER, GPA, PERCENTAGE
    description TEXT,
    rules JSONB NOT NULL DEFAULT '[]'::jsonb,
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_grading_scales_school ON grading_scales(school_id);

-- 4. Exams
CREATE TABLE IF NOT EXISTS exams (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    academic_year_id VARCHAR(64) NOT NULL,
    term_id VARCHAR(64),
    name VARCHAR(150) NOT NULL,
    exam_type VARCHAR(30) NOT NULL DEFAULT 'MID_TERM', -- MID_TERM, FINAL, QUIZ, UNIT_TEST
    start_date DATE NOT NULL,
    end_date DATE NOT NULL,
    grading_scale_id VARCHAR(64),
    status VARCHAR(20) NOT NULL DEFAULT 'SCHEDULED', -- SCHEDULED, ONGOING, COMPLETED, PUBLISHED
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_exams_school_year ON exams(school_id, academic_year_id);

-- 5. Exam Schedules / Papers
CREATE TABLE IF NOT EXISTS exam_schedules (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    exam_id VARCHAR(64) NOT NULL REFERENCES exams(id) ON DELETE CASCADE,
    class_id VARCHAR(64) NOT NULL,
    subject_id VARCHAR(64) NOT NULL,
    exam_date DATE NOT NULL,
    start_time VARCHAR(10) NOT NULL,
    end_time VARCHAR(10) NOT NULL,
    max_marks NUMERIC(5,2) NOT NULL DEFAULT 100.00,
    pass_marks NUMERIC(5,2) NOT NULL DEFAULT 40.00,
    weightage_percentage NUMERIC(5,2) NOT NULL DEFAULT 100.00,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_exam_class_subject UNIQUE (school_id, exam_id, class_id, subject_id)
);

CREATE INDEX IF NOT EXISTS idx_exam_schedules_exam ON exam_schedules(school_id, exam_id, class_id);

-- 6. Exam Results / Marks Entries
CREATE TABLE IF NOT EXISTS exam_results (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    exam_id VARCHAR(64) NOT NULL REFERENCES exams(id) ON DELETE CASCADE,
    exam_schedule_id VARCHAR(64) NOT NULL REFERENCES exam_schedules(id) ON DELETE CASCADE,
    student_id VARCHAR(64) NOT NULL,
    marks_obtained NUMERIC(5,2) NOT NULL DEFAULT 0.00,
    max_marks NUMERIC(5,2) NOT NULL DEFAULT 100.00,
    grade VARCHAR(10),
    gpa_point NUMERIC(3,2),
    is_absent BOOLEAN NOT NULL DEFAULT FALSE,
    remarks TEXT,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_student_exam_schedule UNIQUE (school_id, exam_schedule_id, student_id)
);

CREATE INDEX IF NOT EXISTS idx_exam_results_student ON exam_results(school_id, student_id);
CREATE INDEX IF NOT EXISTS idx_exam_results_schedule ON exam_results(school_id, exam_schedule_id);
