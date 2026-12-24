package domain

import "strings"

// Guardian is a pupil's guardian as member-service returns it to a school admin. On a student's
// guardian list, Relationship and IsPrimary are those of the link to that student.
type Guardian struct {
	ID               string `json:"id"`
	UserID           string `json:"user_id,omitempty"`
	FirstName        string `json:"first_name"`
	LastName         string `json:"last_name"`
	Relationship     string `json:"relationship"`
	Email            string `json:"email,omitempty"`
	Phone            string `json:"phone,omitempty"`
	Occupation       string `json:"occupation,omitempty"`
	Address          string `json:"address,omitempty"`
	IsPrimary        bool   `json:"is_primary"`
	EmergencyContact bool   `json:"emergency_contact"`
}

// FullName is the guardian's first and last name.
func (g Guardian) FullName() string {
	return strings.TrimSpace(g.FirstName + " " + g.LastName)
}

// HasLogin says a parent account is linked to the guardian: the parent registered themselves
// (owner decision 017 Q6 (a): self-registration only).
func (g Guardian) HasLogin() bool {
	return g.UserID != ""
}

// GuardianDetails are the editable details of a guardian, for creating one (POST /guardians) and
// editing one (PUT /guardians/:id).
type GuardianDetails struct {
	FirstName        string `json:"first_name"`
	LastName         string `json:"last_name"`
	Relationship     string `json:"relationship"`
	Email            string `json:"email,omitempty"`
	Phone            string `json:"phone,omitempty"`
	Occupation       string `json:"occupation,omitempty"`
	Address          string `json:"address,omitempty"`
	EmergencyContact bool   `json:"emergency_contact"`
}

// LinkGuardianRequest links a guardian to a student, or changes the link's relationship and primary
// flag (POST /students/:id/guardians).
type LinkGuardianRequest struct {
	GuardianID   string `json:"guardian_id"`
	Relationship string `json:"relationship"`
	IsPrimary    bool   `json:"is_primary"`
}
