package domain

// StudentFilter selects a page of the student directory. Query matches name or admission number.
type StudentFilter struct {
	ClassID   string
	SectionID string
	Status    string
	Query     string
	Offset    int
	Limit     int
}

// StaffFilter selects a page of the staff directory. Query matches name, email or employee code.
type StaffFilter struct {
	Department  string
	Designation string
	Role        string
	Status      string
	Query       string
	Offset      int
	Limit       int
}

// SectionEnrollment counts the active students in one class section. SectionID is empty for students
// assigned to the class but no section yet.
type SectionEnrollment struct {
	ClassID   string `json:"class_id"`
	SectionID string `json:"section_id"`
	Count     int    `json:"count"`
}

// StudentStats summarizes a school's student directory. Active excludes graduated and withdrawn
// students, who no longer occupy a place in a class.
type StudentStats struct {
	Total    int                 `json:"total"`
	Active   int                 `json:"active"`
	ByStatus map[string]int      `json:"by_status"`
	Sections []SectionEnrollment `json:"sections"`
}

// StaffStats summarizes a school's staff directory.
type StaffStats struct {
	Total           int            `json:"total"`
	ByStatus        map[string]int `json:"by_status"`
	ByRole          map[string]int `json:"by_role"`
	DepartmentCount int            `json:"department_count"`
}
