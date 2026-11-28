package domain

import "strconv"

// PortalStudent is the allow-listed student profile returned by the parent and student portal
// routes (C-04, api-contract 2.6). It is built field by field from a Student so that sensitive
// fields (KYC documents, medical notes, address, guardian contacts, user ID, timestamps) can never
// reach a portal response by accident. Every key is always present; unknown values are "".
type PortalStudent struct {
	ID              string `json:"id"`
	AdmissionNumber string `json:"admission_number"`
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
	Gender          string `json:"gender"`
	DateOfBirth     string `json:"date_of_birth"` // YYYY-MM-DD, "" when unknown
	ClassName       string `json:"class_name"`
	SectionName     string `json:"section_name"`
	RollNumber      string `json:"roll_number"` // "" when not assigned
	PhotoURL        string `json:"photo_url"`
	Status          string `json:"status"`
}

// portalDateLayout is the API date format (api-contract section 0).
const portalDateLayout = "2006-01-02"

// ToPortalStudent copies only the allow-listed fields of s into a PortalStudent.
// A nil student yields the zero value.
func ToPortalStudent(s *Student) PortalStudent {
	if s == nil {
		return PortalStudent{}
	}
	p := PortalStudent{
		ID:              s.ID,
		AdmissionNumber: s.AdmissionNumber,
		FirstName:       s.FirstName,
		LastName:        s.LastName,
		Gender:          s.Gender,
		ClassName:       s.ClassName,
		SectionName:     s.SectionName,
		PhotoURL:        s.PhotoURL,
		Status:          string(s.Status),
	}
	if s.DateOfBirth != nil {
		p.DateOfBirth = s.DateOfBirth.Format(portalDateLayout)
	}
	if s.RollNumber > 0 {
		p.RollNumber = strconv.Itoa(s.RollNumber)
	}
	return p
}

// ToPortalStudents maps a list of students to portal DTOs. It never returns nil, so an empty
// list serialises as [] rather than null.
func ToPortalStudents(students []*Student) []PortalStudent {
	out := make([]PortalStudent, 0, len(students))
	for _, s := range students {
		if s == nil {
			continue
		}
		out = append(out, ToPortalStudent(s))
	}
	return out
}
