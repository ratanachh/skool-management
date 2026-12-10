-- Days are stored upper-case from now on (the service normalises them); fix rows stored as sent.
UPDATE timetable_periods SET day_of_week = upper(day_of_week) WHERE day_of_week <> upper(day_of_week);
UPDATE timetable_slots SET day_of_week = upper(day_of_week) WHERE day_of_week <> upper(day_of_week);

-- One booking per teacher, room and class (or section) in a period on a day, within one academic
-- year and term (each year and term has its own timetable). The service checks clashes by period
-- time, and a whole-year slot against every term, under a per-school, per-day lock; these indexes
-- are the database's guarantee for the same period, should any write bypass that check.
CREATE UNIQUE INDEX IF NOT EXISTS uq_timetable_slots_teacher
    ON timetable_slots (school_id, academic_year_id, COALESCE(academic_term_id, ''), teacher_id, day_of_week, period_id)
    WHERE teacher_id IS NOT NULL AND teacher_id <> '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_timetable_slots_room
    ON timetable_slots (school_id, academic_year_id, COALESCE(academic_term_id, ''), room_number, day_of_week, period_id)
    WHERE room_number IS NOT NULL AND room_number <> '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_timetable_slots_class
    ON timetable_slots (school_id, academic_year_id, COALESCE(academic_term_id, ''), class_id, COALESCE(section_id, ''), day_of_week, period_id);

-- An academic year's name is unique in its school, ignoring case and surrounding spaces.
CREATE UNIQUE INDEX IF NOT EXISTS uq_academic_years_school_name
    ON academic_years (school_id, lower(btrim(name)));
