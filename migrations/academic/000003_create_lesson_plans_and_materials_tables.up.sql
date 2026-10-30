CREATE TABLE IF NOT EXISTS lesson_plans (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    teacher_id VARCHAR(64) NOT NULL,
    academic_year_id VARCHAR(64) NOT NULL REFERENCES academic_years(id) ON DELETE CASCADE,
    class_id VARCHAR(64) NOT NULL REFERENCES classes(id) ON DELETE CASCADE,
    section_id VARCHAR(64) REFERENCES sections(id) ON DELETE CASCADE,
    subject_id VARCHAR(64) NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
    title VARCHAR(200) NOT NULL,
    unit_chapter VARCHAR(100),
    topic VARCHAR(100),
    learning_objectives TEXT,
    planned_activities TEXT,
    resources_needed TEXT,
    duration_periods INT NOT NULL DEFAULT 1,
    target_date DATE,
    completed_date DATE,
    status VARCHAR(50) NOT NULL DEFAULT 'PLANNED',
    completion_percentage INT NOT NULL DEFAULT 0,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_lesson_plans_school ON lesson_plans(school_id);
CREATE INDEX IF NOT EXISTS idx_lesson_plans_teacher ON lesson_plans(school_id, teacher_id);
CREATE INDEX IF NOT EXISTS idx_lesson_plans_class_subj ON lesson_plans(school_id, class_id, subject_id);
CREATE INDEX IF NOT EXISTS idx_lesson_plans_status ON lesson_plans(school_id, status);

CREATE TABLE IF NOT EXISTS study_materials (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    teacher_id VARCHAR(64) NOT NULL,
    class_id VARCHAR(64) REFERENCES classes(id) ON DELETE CASCADE,
    section_id VARCHAR(64) REFERENCES sections(id) ON DELETE CASCADE,
    subject_id VARCHAR(64) NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
    lesson_plan_id VARCHAR(64) REFERENCES lesson_plans(id) ON DELETE SET NULL,
    title VARCHAR(200) NOT NULL,
    description TEXT,
    material_type VARCHAR(50) NOT NULL DEFAULT 'DOCUMENT',
    file_url TEXT NOT NULL,
    file_size_bytes BIGINT NOT NULL DEFAULT 0,
    mime_type VARCHAR(100),
    unit_chapter VARCHAR(100),
    topic VARCHAR(100),
    status VARCHAR(50) NOT NULL DEFAULT 'PUBLISHED',
    publish_at TIMESTAMP WITH TIME ZONE,
    download_count INT NOT NULL DEFAULT 0,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_study_materials_school ON study_materials(school_id);
CREATE INDEX IF NOT EXISTS idx_study_materials_subj ON study_materials(school_id, subject_id);
CREATE INDEX IF NOT EXISTS idx_study_materials_teacher ON study_materials(school_id, teacher_id);
