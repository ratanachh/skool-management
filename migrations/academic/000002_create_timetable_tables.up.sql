CREATE TABLE IF NOT EXISTS timetable_periods (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    name VARCHAR(100) NOT NULL,
    period_number INT NOT NULL,
    start_time VARCHAR(10) NOT NULL,
    end_time VARCHAR(10) NOT NULL,
    type VARCHAR(50) NOT NULL DEFAULT 'LESSON',
    day_of_week VARCHAR(20) NOT NULL DEFAULT 'ALL',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_timetable_periods_school ON timetable_periods(school_id);
CREATE INDEX IF NOT EXISTS idx_timetable_periods_day ON timetable_periods(school_id, day_of_week);

CREATE TABLE IF NOT EXISTS timetable_slots (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    academic_year_id VARCHAR(64) NOT NULL REFERENCES academic_years(id) ON DELETE CASCADE,
    academic_term_id VARCHAR(64) REFERENCES academic_terms(id) ON DELETE CASCADE,
    class_id VARCHAR(64) NOT NULL REFERENCES classes(id) ON DELETE CASCADE,
    section_id VARCHAR(64) REFERENCES sections(id) ON DELETE CASCADE,
    subject_id VARCHAR(64) NOT NULL REFERENCES subjects(id) ON DELETE CASCADE,
    teacher_id VARCHAR(64),
    period_id VARCHAR(64) NOT NULL REFERENCES timetable_periods(id) ON DELETE CASCADE,
    day_of_week VARCHAR(20) NOT NULL,
    room_number VARCHAR(50),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_timetable_slots_school ON timetable_slots(school_id);
CREATE INDEX IF NOT EXISTS idx_timetable_slots_class_sec ON timetable_slots(school_id, class_id, section_id, day_of_week);
CREATE INDEX IF NOT EXISTS idx_timetable_slots_teacher ON timetable_slots(school_id, teacher_id, day_of_week, period_id);
CREATE INDEX IF NOT EXISTS idx_timetable_slots_room ON timetable_slots(school_id, room_number, day_of_week, period_id);
CREATE INDEX IF NOT EXISTS idx_timetable_slots_period ON timetable_slots(period_id);
