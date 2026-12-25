package domain

// ClassSubjectMapping is one curriculum mapping of the school, as the academic service lists it
// (GET /api/v1/academic/curriculum/mappings): a subject taught to a class, or to one of its sections,
// by a teacher. The list leaves the teacher's name empty; pages look it up in the teachers list.
// Mappings carry no academic year: they hold across years.
type ClassSubjectMapping struct {
	ID            string  `json:"id"`
	ClassID       string  `json:"class_id"`
	ClassName     string  `json:"class_name"`
	SectionID     *string `json:"section_id"`
	SectionName   string  `json:"section_name"`
	SubjectID     string  `json:"subject_id"`
	SubjectCode   string  `json:"subject_code"`
	SubjectName   string  `json:"subject_name"`
	SubjectNameKm string  `json:"subject_name_km"`
	TeacherID     *string `json:"teacher_id"`
}

// ClassSubjectMappingFilter narrows the mappings list to a class and, within it, a section; an empty
// field does not filter. The backend includes the class's whole-class mappings in a section's list.
type ClassSubjectMappingFilter struct {
	ClassID   string
	SectionID string
}

// ClassSubjectMappingRequest is the body of a mapping create: every field the page's form holds. No
// school or ID field: the school comes from the token. A nil section maps the whole class.
type ClassSubjectMappingRequest struct {
	ClassID   string  `json:"class_id"`
	SectionID *string `json:"section_id,omitempty"`
	SubjectID string  `json:"subject_id"`
	TeacherID string  `json:"teacher_id"`
}
