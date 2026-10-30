-- 000002_enhance_communication_and_events_tables.up.sql

-- 1. School Announcements / Bulletins Noticeboard
CREATE TABLE IF NOT EXISTS announcements (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    title VARCHAR(255) NOT NULL,
    content TEXT NOT NULL,
    priority VARCHAR(20) NOT NULL DEFAULT 'NORMAL', -- NORMAL, IMPORTANT, URGENT
    target_audience VARCHAR(30) NOT NULL DEFAULT 'ALL', -- ALL, TEACHERS, PARENTS, STUDENTS, SPECIFIC_CLASSES
    class_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    attachment_urls JSONB NOT NULL DEFAULT '[]'::jsonb,
    published_by_user_id VARCHAR(64) NOT NULL,
    publisher_name VARCHAR(100),
    is_pinned BOOLEAN NOT NULL DEFAULT FALSE,
    expires_at TIMESTAMP WITH TIME ZONE,
    published_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_announcements_school ON announcements(school_id);
CREATE INDEX IF NOT EXISTS idx_announcements_published ON announcements(school_id, published_at DESC);
CREATE INDEX IF NOT EXISTS idx_announcements_priority ON announcements(school_id, priority);

-- 2. Events & Academic Calendar
CREATE TABLE IF NOT EXISTS calendar_events (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    title VARCHAR(255) NOT NULL,
    description TEXT,
    event_type VARCHAR(30) NOT NULL DEFAULT 'ACADEMIC', -- HOLIDAY, ACADEMIC, SPORTS, MEETING, EXAM, ACTIVITY
    start_datetime TIMESTAMP WITH TIME ZONE NOT NULL,
    end_datetime TIMESTAMP WITH TIME ZONE NOT NULL,
    location VARCHAR(255),
    is_all_day BOOLEAN NOT NULL DEFAULT FALSE,
    target_audience VARCHAR(30) NOT NULL DEFAULT 'ALL',
    created_by_user_id VARCHAR(64) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_events_school ON calendar_events(school_id);
CREATE INDEX IF NOT EXISTS idx_events_datetime ON calendar_events(school_id, start_datetime, end_datetime);

-- 3. Direct In-App Messages (Teacher <-> Parent)
CREATE TABLE IF NOT EXISTS direct_messages (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    sender_id VARCHAR(64) NOT NULL,
    sender_name VARCHAR(100),
    sender_role VARCHAR(30) NOT NULL,
    recipient_id VARCHAR(64) NOT NULL,
    recipient_name VARCHAR(100),
    recipient_role VARCHAR(30) NOT NULL,
    subject VARCHAR(255),
    content TEXT NOT NULL,
    attachment_url TEXT,
    is_read BOOLEAN NOT NULL DEFAULT FALSE,
    read_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_messages_conversation ON direct_messages(school_id, sender_id, recipient_id);
CREATE INDEX IF NOT EXISTS idx_messages_recipient ON direct_messages(school_id, recipient_id, is_read);
CREATE INDEX IF NOT EXISTS idx_messages_created ON direct_messages(school_id, created_at DESC);

-- 4. Class Announcements Stream
CREATE TABLE IF NOT EXISTS class_stream_posts (
    id VARCHAR(64) PRIMARY KEY,
    school_id VARCHAR(64) NOT NULL,
    class_id VARCHAR(64) NOT NULL,
    section_id VARCHAR(64),
    teacher_id VARCHAR(64) NOT NULL,
    teacher_name VARCHAR(100),
    title VARCHAR(255) NOT NULL,
    content TEXT NOT NULL,
    attachment_urls JSONB NOT NULL DEFAULT '[]'::jsonb,
    is_pinned BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_stream_posts_class ON class_stream_posts(school_id, class_id, section_id);
CREATE INDEX IF NOT EXISTS idx_stream_posts_created ON class_stream_posts(school_id, created_at DESC);
