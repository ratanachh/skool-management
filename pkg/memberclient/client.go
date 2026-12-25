// Package memberclient provides a lightweight internal HTTP client that other microservices
// (assessment-service, academic-service, ...) use to resolve which student records a calling
// platform user (STUDENT or PARENT role) is authorized to access. Ownership data (Student.UserID /
// Guardian.UserID links) lives exclusively in member-service, so cross-domain portal endpoints in
// other services must verify ownership through this client rather than trusting client-supplied IDs.
//
// Every call goes to member-service's /api/v1/internal routes and carries a service token (see
// pkg/servicetoken) naming the calling service and the tenant, so member-service can tell a
// genuine internal call from anyone else on the network.
package memberclient

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/circuitbreaker"
	"github.com/ratanachh/skool-management/pkg/internalhttp"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
)

// ErrAccessDenied is returned when the requested student ID is not among the caller's authorized set.
var ErrAccessDenied = apperr.New("caller is not authorized to access this student's records")

// ErrUnavailable means member-service couldn't be reached or kept failing: the request failed
// after its retries, or the circuit breaker is open and the call wasn't attempted.
var ErrUnavailable = internalhttp.ErrUnavailable

// AuthorizedStudents mirrors member-service's domain.AuthorizedStudents response shape.
type AuthorizedStudents struct {
	Role       string   `json:"role"`
	StudentIDs []string `json:"student_ids"`
}

// Contains reports whether studentID is present in the resolved authorized set.
func (a *AuthorizedStudents) Contains(studentID string) bool {
	if a == nil {
		return false
	}
	return slices.Contains(a.StudentIDs, studentID)
}

// Student mirrors the subset of member-service's domain.Student fields other services need for
// cross-domain composition (e.g. batch fee-invoice generation, guardian-contact denormalization).
type Student struct {
	ID              string `json:"id"`
	SchoolID        string `json:"school_id"`
	AdmissionNumber string `json:"admission_number"`
	FirstName       string `json:"first_name"`
	LastName        string `json:"last_name"`
	ClassID         string `json:"class_id"`
	ClassName       string `json:"class_name"`
	SectionID       string `json:"section_id"`
	SectionName     string `json:"section_name"`
	GuardianName    string `json:"guardian_name"`
	GuardianEmail   string `json:"guardian_email"`
	GuardianPhone   string `json:"guardian_phone"`
	Status          string `json:"status"`
	// RollNumber is the pupil's roll number in their section, 0 when none is assigned.
	RollNumber int `json:"roll_number,omitempty"`
}

// FullName returns the student's display name ("First Last").
func (s Student) FullName() string {
	name := strings.TrimSpace(s.FirstName + " " + s.LastName)
	if name == "" {
		return s.ID
	}
	return name
}

// memberServiceAudience is the audience member-service verifies service tokens against.
const memberServiceAudience = "member-service"

// Client is a minimal HTTP client for member-service's internal endpoints. Retries, timeouts and
// the circuit breaker come from pkg/internalhttp: GETs are retried and POSTs aren't.
type Client struct {
	http *internalhttp.Client
}

// Option customizes a Client.
type Option = internalhttp.Option

// WithRetryDelays sets the waits between GET attempts; see internalhttp.WithRetryDelays.
func WithRetryDelays(delays ...time.Duration) Option {
	return internalhttp.WithRetryDelays(delays...)
}

// WithBreakerSettings configures the circuit breaker; see internalhttp.WithBreakerSettings.
func WithBreakerSettings(settings circuitbreaker.Settings) Option {
	return internalhttp.WithBreakerSettings(settings)
}

// NewClient builds a memberclient.Client targeting member-service's base URL (e.g.
// "http://member-service:8084"). signer mints the service token sent with every call; with a
// nil or unconfigured signer every call fails rather than going out unauthenticated.
func NewClient(baseURL string, signer *servicetoken.Signer, opts ...Option) *Client {
	return &Client{http: internalhttp.New(memberServiceAudience, baseURL, signer, opts...)}
}

// GetAuthorizedStudents resolves the set of student IDs the given platform user (identified by their
// verified JWT user_id) is entitled to access, along with whether they are acting as STUDENT or PARENT.
func (c *Client) GetAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*AuthorizedStudents, error) {
	if schoolID == "" || userID == "" {
		return nil, fmt.Errorf("school_id and user_id are required")
	}

	resp, err := c.http.Get(ctx, schoolID, "/students/authorized", url.Values{"user_id": {userID}})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrAccessDenied
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("member-service authorized-students endpoint returned status %d", resp.StatusCode)
	}

	var authorized AuthorizedStudents
	if err := resp.DecodeData(&authorized); err != nil {
		return nil, fmt.Errorf("member-service authorized-students lookup failed: %w", err)
	}
	return &authorized, nil
}

// VerifyStudentAccess resolves the caller's authorized students and confirms studentID is included.
// It returns ErrAccessDenied if the caller is not permitted to view that student's records.
func (c *Client) VerifyStudentAccess(ctx context.Context, schoolID string, userID string, studentID string) (*AuthorizedStudents, error) {
	authorized, err := c.GetAuthorizedStudents(ctx, schoolID, userID)
	if err != nil {
		return nil, err
	}
	if !authorized.Contains(studentID) {
		return nil, ErrAccessDenied
	}
	return authorized, nil
}

// ListStudents fetches the roster for a class/section (or the whole school if both are blank).
// Used by other services (e.g. finance-service) to compose cross-domain workflows, such as
// batch-generating fee invoices for every enrolled student in a class, without duplicating
// student/guardian data ownership.
func (c *Client) ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]Student, error) {
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}

	resp, err := c.http.Get(ctx, schoolID, "/students", url.Values{"class_id": {classID}, "section_id": {sectionID}, "status": {status}})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("member-service list-students endpoint returned status %d", resp.StatusCode)
	}

	var students []Student
	if err := resp.DecodeData(&students); err != nil {
		return nil, fmt.Errorf("member-service list-students lookup failed: %w", err)
	}
	return students, nil
}

// GetStudent fetches a single student's profile (including denormalized guardian contact fields)
// from member-service.
func (c *Client) GetStudent(ctx context.Context, schoolID string, studentID string) (*Student, error) {
	if schoolID == "" || studentID == "" {
		return nil, fmt.Errorf("school_id and student_id are required")
	}

	resp, err := c.http.Get(ctx, schoolID, "/students/"+url.PathEscape(studentID), nil)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("student %s not found", studentID)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("member-service get-student endpoint returned status %d", resp.StatusCode)
	}

	var student Student
	if err := resp.DecodeData(&student); err != nil {
		return nil, fmt.Errorf("member-service get-student lookup failed: %w", err)
	}
	return &student, nil
}

// StaffByUser returns the ID of the school's staff member linked to the platform user userID, or ""
// when the user has no staff row in that school (or is no longer employed there). The user ID must
// come from a verified token, never from a request, with one exception: academic-service's section
// create passes a requested head teacher here as an existence check only, and must not use the answer
// to authorize anything. Every failure is returned as an error: callers
// that authorize with the answer (teacher scope, docs/arch/adr/004-teacher-scope.md) fail closed.
func (c *Client) StaffByUser(ctx context.Context, schoolID string, userID string) (string, error) {
	if schoolID == "" || userID == "" {
		return "", fmt.Errorf("school_id and user_id are required")
	}

	resp, err := c.http.Get(ctx, schoolID, "/staff/by-user/"+url.PathEscape(userID), nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("member-service staff-by-user endpoint returned status %d", resp.StatusCode)
	}

	var staff struct {
		StaffID string `json:"staff_id"`
	}
	if err := resp.DecodeData(&staff); err != nil {
		return "", fmt.Errorf("member-service staff-by-user lookup failed: %w", err)
	}
	return staff.StaffID, nil
}

// PayrollStaffByUser returns, for payroll-service, the ID of the school's staff member linked to the
// platform user userID whatever their status (TERMINATED included, so a former employee still reads
// their own payslips), or "" when the user has no staff row in that school. The user ID must come
// from a verified token. Every failure is an error, so payroll fails closed.
func (c *Client) PayrollStaffByUser(ctx context.Context, schoolID string, userID string) (string, error) {
	if schoolID == "" || userID == "" {
		return "", fmt.Errorf("school_id and user_id are required")
	}
	resp, err := c.http.Get(ctx, schoolID, "/staff/payroll-by-user/"+url.PathEscape(userID), nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("member-service payroll staff-by-user endpoint returned status %d", resp.StatusCode)
	}
	var staff struct {
		StaffID string `json:"staff_id"`
	}
	if err := resp.DecodeData(&staff); err != nil {
		return "", fmt.Errorf("member-service payroll staff-by-user lookup failed: %w", err)
	}
	return staff.StaffID, nil
}

// StaffProfile is a staff member's ID, staff role (TEACHER, SCHOOL_ADMIN, ...) and display name, all
// empty when the user is not staff of the school.
type StaffProfile struct {
	StaffID string `json:"staff_id"`
	Role    string `json:"role"`
	Name    string `json:"name"`
}

// StaffProfileByUser is StaffByUser with the staff role and display name, for services that must know
// who a user is (notification-service checks a message recipient with it). The same route and rules as
// StaffByUser apply: every failure is an error, so callers fail closed.
func (c *Client) StaffProfileByUser(ctx context.Context, schoolID string, userID string) (StaffProfile, error) {
	if schoolID == "" || userID == "" {
		return StaffProfile{}, fmt.Errorf("school_id and user_id are required")
	}
	resp, err := c.http.Get(ctx, schoolID, "/staff/by-user/"+url.PathEscape(userID), nil)
	if err != nil {
		return StaffProfile{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return StaffProfile{}, fmt.Errorf("member-service staff-by-user endpoint returned status %d", resp.StatusCode)
	}
	var profile StaffProfile
	if err := resp.DecodeData(&profile); err != nil {
		return StaffProfile{}, fmt.Errorf("member-service staff-by-user lookup failed: %w", err)
	}
	return profile, nil
}

// ExistingStaff returns which of staffIDs (1 to 20) are staff members of the school, whatever their
// employment status. Every failure is an error, so callers that check IDs with it fail closed.
func (c *Client) ExistingStaff(ctx context.Context, schoolID string, staffIDs []string) ([]string, error) {
	if schoolID == "" || len(staffIDs) == 0 {
		return nil, fmt.Errorf("school_id and staff_ids are required")
	}
	var result struct {
		Existing []string `json:"existing"`
	}
	if err := c.post(ctx, schoolID, "/staff/exists", map[string][]string{"staff_ids": staffIDs}, &result); err != nil {
		return nil, err
	}
	if result.Existing == nil {
		return nil, fmt.Errorf("member-service staff-exists answered without a list")
	}
	return result.Existing, nil
}

// ActiveTeachers returns which of staffIDs (1 to 20) are ACTIVE teachers of the school. Only
// academic-service may ask. Every failure is an error, so callers that check IDs with it fail closed.
func (c *Client) ActiveTeachers(ctx context.Context, schoolID string, staffIDs []string) ([]string, error) {
	if schoolID == "" || len(staffIDs) == 0 {
		return nil, fmt.Errorf("school_id and staff_ids are required")
	}
	var result struct {
		ActiveTeachers []string `json:"active_teachers"`
	}
	if err := c.post(ctx, schoolID, "/staff/active-teachers", map[string][]string{"staff_ids": staffIDs}, &result); err != nil {
		return nil, err
	}
	if result.ActiveTeachers == nil {
		return nil, fmt.Errorf("member-service active-teachers answered without a list")
	}
	return result.ActiveTeachers, nil
}

// post sends an authenticated POST to member-service's internal path and decodes the response's
// data into out, which may be nil.
func (c *Client) post(ctx context.Context, schoolID string, path string, body any, out any) error {
	resp, err := c.http.Post(ctx, schoolID, path, body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("member-service %s returned status %d", path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := resp.DecodeData(out); err != nil {
		return fmt.Errorf("member-service %s failed: %w", path, err)
	}
	return nil
}

// VerifyGuardianClaim asks member-service whether the details identify a student whose guardian email
// on file is email, returning that student.
func (c *Client) VerifyGuardianClaim(ctx context.Context, schoolID string, admissionNumber string, dateOfBirth string, email string) (string, bool, error) {
	var result struct {
		Matched   bool   `json:"matched"`
		StudentID string `json:"student_id"`
	}
	request := map[string]string{"admission_number": admissionNumber, "date_of_birth": dateOfBirth, "email": email}
	if err := c.post(ctx, schoolID, "/guardians/verify-claim", request, &result); err != nil {
		return "", false, err
	}
	return result.StudentID, result.Matched, nil
}

// LinkGuardianUser records a new parent account on the student's guardian record.
func (c *Client) LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, firstName string, lastName string) error {
	request := map[string]string{"student_id": studentID, "email": email, "user_id": userID, "first_name": firstName, "last_name": lastName}
	return c.post(ctx, schoolID, "/guardians/link-user", request, nil)
}

// MaxStudentsPerLinkLookup is how many student IDs member-service accepts in one
// /guardians/by-students call; GuardianUsersByStudents splits longer lists.
const MaxStudentsPerLinkLookup = 500

// StudentUsers names the platform users linked to one student: its own user ("" when it has none) and
// its guardians' users. IDs only.
type StudentUsers struct {
	StudentID       string   `json:"student_id"`
	StudentUserID   string   `json:"student_user_id"`
	GuardianUserIDs []string `json:"guardian_user_ids"`
}

// GuardianUsersByStudents returns, for the students of schoolID among studentIDs, the user IDs linked
// to each. Unknown IDs and students with no linked user are left out. The list is sent in calls of at
// most MaxStudentsPerLinkLookup IDs; any failed call fails the whole lookup.
func (c *Client) GuardianUsersByStudents(ctx context.Context, schoolID string, studentIDs []string) ([]StudentUsers, error) {
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}
	all := []StudentUsers{}
	for chunk := range slices.Chunk(studentIDs, MaxStudentsPerLinkLookup) {
		var result struct {
			Students []StudentUsers `json:"students"`
		}
		if err := c.post(ctx, schoolID, "/guardians/by-students", map[string][]string{"student_ids": chunk}, &result); err != nil {
			return nil, err
		}
		all = append(all, result.Students...)
	}
	return all, nil
}

// MaxStaffPerPayrollLookup is how many staff IDs member-service accepts in one payroll-profiles or
// approved-leaves call; PayrollProfiles and ApprovedLeaves split longer lists.
const MaxStaffPerPayrollLookup = 500

// PayrollProfile is what payroll may learn about one staff member: the payslip header fields and the
// bank account. Bank fields are sensitive: never log a PayrollProfile.
type PayrollProfile struct {
	ID                    string `json:"id"`
	FirstName             string `json:"first_name"`
	LastName              string `json:"last_name"`
	EmployeeCode          string `json:"employee_code"`
	Department            string `json:"department"`
	Designation           string `json:"designation"`
	BankAccountHolderName string `json:"bank_account_holder_name"`
	BankAccountNumber     string `json:"bank_account_number"`
	BankName              string `json:"bank_name"`
}

// PayrollProfiles returns the payroll profiles of the staff members of schoolID among staffIDs,
// whatever their status, or of every ACTIVE staff member when staffIDs is empty. Unknown IDs and IDs
// of another school are left out. The list is sent in calls of at most MaxStaffPerPayrollLookup IDs;
// any failed call fails the whole lookup, so callers fail closed. Only payroll-service may call it.
func (c *Client) PayrollProfiles(ctx context.Context, schoolID string, staffIDs []string) ([]PayrollProfile, error) {
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}
	chunks := [][]string{{}}
	if len(staffIDs) > 0 {
		chunks = slices.Collect(slices.Chunk(staffIDs, MaxStaffPerPayrollLookup))
	}
	all := []PayrollProfile{}
	for _, chunk := range chunks {
		var result struct {
			Staff []PayrollProfile `json:"staff"`
		}
		if err := c.post(ctx, schoolID, "/staff/payroll-profiles", map[string][]string{"staff_ids": chunk}, &result); err != nil {
			return nil, err
		}
		if result.Staff == nil {
			return nil, fmt.Errorf("member-service payroll-profiles answered without a list")
		}
		all = append(all, result.Staff...)
	}
	return all, nil
}

// ApprovedLeave is one APPROVED leave of a staff member: who, which type and which days (dates at
// midnight UTC, both inclusive).
type ApprovedLeave struct {
	StaffID   string
	LeaveType string
	StartDate time.Time
	EndDate   time.Time
}

// ApprovedLeaves returns the APPROVED leaves of schoolID's staff members among staffIDs that overlap
// from..to (calendar dates, inclusive), only of leaveType unless it is empty. Unknown IDs and IDs of
// another school have no leaves. The list is sent in calls of at most MaxStaffPerPayrollLookup IDs;
// any failed call fails the whole lookup. Only payroll-service may call it.
func (c *Client) ApprovedLeaves(ctx context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType string) ([]ApprovedLeave, error) {
	if schoolID == "" {
		return nil, fmt.Errorf("school_id is required")
	}
	all := []ApprovedLeave{}
	for chunk := range slices.Chunk(staffIDs, MaxStaffPerPayrollLookup) {
		request := map[string]any{
			"staff_ids": chunk, "from": from.Format(time.DateOnly), "to": to.Format(time.DateOnly), "leave_type": leaveType,
		}
		var result struct {
			Leaves []struct {
				StaffID   string `json:"staff_id"`
				LeaveType string `json:"leave_type"`
				StartDate string `json:"start_date"`
				EndDate   string `json:"end_date"`
			} `json:"leaves"`
		}
		if err := c.post(ctx, schoolID, "/staff/approved-leaves", request, &result); err != nil {
			return nil, err
		}
		if result.Leaves == nil {
			return nil, fmt.Errorf("member-service approved-leaves answered without a list")
		}
		for _, l := range result.Leaves {
			start, startErr := time.Parse(time.DateOnly, l.StartDate)
			end, endErr := time.Parse(time.DateOnly, l.EndDate)
			if startErr != nil || endErr != nil {
				return nil, fmt.Errorf("member-service approved-leaves answered a leave with bad dates")
			}
			all = append(all, ApprovedLeave{StaffID: l.StaffID, LeaveType: l.LeaveType, StartDate: start, EndDate: end})
		}
	}
	return all, nil
}
