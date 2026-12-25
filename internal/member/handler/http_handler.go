package handler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

type MemberHTTPHandler struct {
	svc *service.MemberService
}

func NewMemberHTTPHandler(svc *service.MemberService) *MemberHTTPHandler {
	return &MemberHTTPHandler{svc: svc}
}

func (h *MemberHTTPHandler) RegisterRoutes(router fiber.Router) {
	// Directory reads are open to teachers and school admins (member:read); every change, and
	// performance reviews, are school-admin only (member:write). Students and parents use the
	// portal routes instead (see PortalHTTPHandler).
	read := middleware.RequirePermission(rbac.PermMemberRead)
	write := middleware.RequirePermission(rbac.PermMemberWrite)
	// Staff submit their own leave and see its history.
	staff := middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin)

	// Staff Management
	router.Get("/staff", read, h.ListStaff)
	router.Get("/staff/stats", read, h.GetStaffStats)
	router.Get("/staff/:id", read, h.GetStaff)
	router.Post("/staff", write, h.CreateStaff)
	router.Put("/staff/:id", write, h.UpdateStaff)
	router.Delete("/staff/:id", write, h.DeleteStaff)
	router.Get("/staff/:id/workload", read, h.GetStaffWorkload)

	// Staff Leaves
	router.Post("/staff/:id/leaves", staff, h.ApplyLeave)
	router.Get("/staff/:id/leaves", staff, h.ListLeaves)
	router.Patch("/staff/leaves/:leaveId", write, h.ReviewLeave)

	// Performance Reviews
	router.Post("/staff/:id/reviews", write, h.CreateReview)
	router.Get("/staff/:id/reviews", write, h.ListReviews)

	// Student Admissions & Directory
	router.Get("/students", read, h.ListStudents)
	router.Get("/students/stats", read, h.GetStudentStats)
	router.Get("/students/:id", read, h.GetStudent)
	router.Put("/students/:id", write, h.UpdateStudent)
	router.Post("/admissions", write, h.AdmitStudent)

	// Student Guardians & Sibling Associations
	router.Get("/students/:id/guardians", read, h.ListStudentGuardians)
	router.Post("/students/:id/guardians", write, h.LinkGuardian)
	router.Delete("/students/:id/guardians/:guardianId", write, h.UnlinkGuardian)
	router.Get("/students/:id/siblings", read, h.GetStudentSiblings)
	router.Post("/guardians", write, h.CreateGuardian)
	router.Get("/guardians", read, h.ListGuardians)
	router.Get("/guardians/:id", read, h.GetGuardian)
	router.Put("/guardians/:id", write, h.UpdateGuardian)

	// Student Progression & Promotions
	router.Post("/students/:id/promote", write, h.PromoteStudent)
	router.Post("/students/batch-promote", write, h.BatchPromoteStudents)
	router.Post("/students/:id/retain", write, h.RetainStudent)
	router.Post("/students/:id/withdraw", write, h.WithdrawStudent)
	router.Get("/students/:id/progressions", read, h.ListStudentProgressions)
}

// callerOf is the verified identity of the request, from the token (pkg/middleware accessors).
func callerOf(c *fiber.Ctx) service.Caller {
	return service.Caller{
		SchoolID:  middleware.TenantID(c),
		UserID:    middleware.UserID(c),
		Role:      middleware.UserRole(c),
		CanManage: middleware.HasPermission(c, rbac.PermMemberWrite),
	}
}

// failureStatus picks the status for a failed member request: a record that does not exist in the
// caller's school, or that the caller may not see, is 404; deciding on one's own record is 403; a
// decision on a record already decided, a duplicate or a concurrent clash is 409; unreadable
// teacher assignments are 503 (fail closed). Anything else keeps fallback, which
// response.FromError raises to a generic 500 unless the error is a pkg/apperr message.
func failureStatus(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrTeacherScopeUnavailable):
		return fiber.StatusServiceUnavailable
	case errors.Is(err, domain.ErrStaffNotFound), errors.Is(err, domain.ErrStudentNotFound),
		errors.Is(err, domain.ErrGuardianNotFound), errors.Is(err, domain.ErrLeaveNotFound),
		errors.Is(err, domain.ErrLeaveRequestNotFound), errors.Is(err, domain.ErrPTMAppointmentNotFound):
		return fiber.StatusNotFound
	case errors.Is(err, domain.ErrSelfDecision):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrLeaveAlreadyDecided), errors.Is(err, domain.ErrLeaveRequestAlreadyDecided),
		errors.Is(err, domain.ErrLeaveOverlap), errors.Is(err, domain.ErrConcurrentRequest), errors.Is(err, domain.ErrStudentNotActive),
		errors.Is(err, domain.ErrAlreadyPromoted), errors.Is(err, domain.ErrGuardianLoginTaken),
		errors.Is(err, domain.ErrDuplicateEmployeeCode):
		return fiber.StatusConflict
	default:
		return fallback
	}
}

// RegisterInternalRoutes mounts the student reads other services make through pkg/memberclient.
// router must already require a service token (middleware.RequireServiceToken), which also
// supplies the tenant.
func (h *MemberHTTPHandler) RegisterInternalRoutes(router fiber.Router) {
	router.Get("/students", onlyFrom(studentListCallers), h.ListStudentsInternal)
	router.Get("/students/:id", onlyFrom(memberRecordCallers), h.GetStudentInternal)
	router.Post("/guardians/verify-claim", onlyFrom(memberRecordCallers), h.VerifyGuardianClaim)
	router.Post("/guardians/link-user", onlyFrom(memberRecordCallers), h.LinkGuardianUser)
	router.Post("/guardians/by-students", onlyFrom(studentUserLinkReaders), h.GuardiansByStudents)
	router.Get("/staff/by-user/:userId", onlyFrom(memberRecordCallers), h.GetStaffByUser)
	router.Get("/staff/payroll-by-user/:userId", onlyFrom(payrollReaders), h.GetPayrollStaffByUser)
	router.Post("/staff/exists", onlyFrom(memberRecordCallers), h.StaffExists)
	router.Post("/staff/active-teachers", onlyFrom(teacherRoleReaders), h.ActiveTeachers)
	router.Post("/staff/payroll-profiles", onlyFrom(payrollReaders), h.PayrollProfiles)
	router.Post("/staff/approved-leaves", onlyFrom(payrollReaders), h.ApprovedLeaves)
}

// StaffByUserResponse is the allow-listed answer of the staff-by-user lookup: the staff ID, the staff
// role and the display name, all empty when the user is not (or no longer) staff of the school.
type StaffByUserResponse struct {
	StaffID string `json:"staff_id"`
	Role    string `json:"role"`
	Name    string `json:"name"`
}

// GetStaffByUser answers academic-service's staff lookup for the teacher-scope check (ADR-004).
// @Summary      [Internal] Resolve a platform user to their staff ID, role and name
// @Description  Returns the ID, role and name of the staff member of the token's school linked to the user, or an empty
// @Description  staff_id when the user has no staff row there (or is TERMINATED). The school comes from the
// @Description  service token. Not routed by the API gateway.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        userId path string true "Platform user ID (from a verified user token)"
// @Success      200 {object} response.APIResponse{data=StaffByUserResponse}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/staff/by-user/{userId} [get]
func (h *MemberHTTPHandler) GetStaffByUser(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := c.Params("userId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	profile, err := h.svc.StaffProfileByUser(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, StaffByUserResponse{StaffID: profile.StaffID, Role: profile.Role, Name: profile.Name})
}

// StaffExistsRequest names the staff IDs to look up.
type StaffExistsRequest struct {
	StaffIDs []string `json:"staff_ids"`
}

// StaffExistsResponse is the allow-listed answer of the staff-exists lookup: only IDs.
type StaffExistsResponse struct {
	Existing []string `json:"existing"`
}

// StaffExists answers which staff IDs belong to the token's school.
// @Summary      [Internal] Check which staff IDs exist in the school
// @Description  Returns those of the 1 to 20 given IDs that are staff members of the token's school, with any
// @Description  status. An ID of another school is answered like an unknown one. Not routed by the API gateway.
// @Tags         internal
// @Accept       json
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        request body StaffExistsRequest true "Staff IDs"
// @Success      200 {object} response.APIResponse{data=StaffExistsResponse}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/staff/exists [post]
func (h *MemberHTTPHandler) StaffExists(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var req StaffExistsRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	existing, err := h.svc.ExistingStaffIDs(ctx, schoolID, req.StaffIDs)
	if errors.Is(err, service.ErrStaffExistsIDs) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, StaffExistsResponse{Existing: existing})
}

// ActiveTeachersResponse is the allow-listed answer of the active-teachers lookup: only IDs.
type ActiveTeachersResponse struct {
	ActiveTeachers []string `json:"active_teachers"`
}

// ActiveTeachers answers which staff IDs are active teachers of the token's school.
// @Summary      [Internal] Check which staff IDs are active teachers of the school
// @Description  Returns those of the 1 to 20 given IDs that are staff members of the token's school with the
// @Description  TEACHER role and ACTIVE status. Another role, another status and an ID of another school are
// @Description  answered like an unknown one. Only academic-service may call it. Not routed by the API gateway.
// @Tags         internal
// @Accept       json
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        request body StaffExistsRequest true "Staff IDs"
// @Success      200 {object} response.APIResponse{data=ActiveTeachersResponse}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/staff/active-teachers [post]
func (h *MemberHTTPHandler) ActiveTeachers(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var req StaffExistsRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	teachers, err := h.svc.ActiveTeacherIDs(ctx, schoolID, req.StaffIDs)
	if errors.Is(err, service.ErrStaffExistsIDs) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, ActiveTeachersResponse{ActiveTeachers: teachers})
}

// VerifyGuardianClaimRequest is what a parent signing up gives to prove they are a student's guardian.
type VerifyGuardianClaimRequest struct {
	AdmissionNumber string `json:"admission_number"`
	DateOfBirth     string `json:"date_of_birth"`
	Email           string `json:"email"`
}

// VerifyGuardianClaimResponse says whether the claim matches a guardian on record, and for which student.
type VerifyGuardianClaimResponse struct {
	Matched   bool   `json:"matched"`
	StudentID string `json:"student_id"`
}

// VerifyGuardianClaim answers auth-service's parent registration check.
// @Summary      [Internal] Check a parent's claim to be a student's guardian
// @Description  Matches the admission number, date of birth and guardian email against the school's records.
// @Description  Used by auth-service for parent self-registration. The school comes from the service token.
// @Tags         internal
// @Accept       json
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        payload body VerifyGuardianClaimRequest true "The parent's claim"
// @Success      200 {object} response.APIResponse{data=VerifyGuardianClaimResponse}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/guardians/verify-claim [post]
func (h *MemberHTTPHandler) VerifyGuardianClaim(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var body VerifyGuardianClaimRequest
	if err := c.BodyParser(&body); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, matched, err := h.svc.VerifyGuardianClaim(ctx, schoolID, body.AdmissionNumber, body.DateOfBirth, body.Email)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, VerifyGuardianClaimResponse{Matched: matched, StudentID: studentID})
}

// LinkGuardianUserRequest names the guardian (by student and email) and the parent account to link.
type LinkGuardianUserRequest struct {
	StudentID string `json:"student_id"`
	Email     string `json:"email"`
	UserID    string `json:"user_id"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

// LinkGuardianUser records a new parent account on their guardian record.
// @Summary      [Internal] Link a new parent account to its guardian record
// @Description  Records the platform user created for a parent on the matching guardian record.
// @Description  Used by auth-service after parent self-registration. The school comes from the service token.
// @Tags         internal
// @Accept       json
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        payload body LinkGuardianUserRequest true "Guardian and parent account"
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse "The account is already linked to another guardian"
// @Failure      500 {object} response.APIResponse
// @Router       /internal/guardians/link-user [post]
func (h *MemberHTTPHandler) LinkGuardianUser(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var body LinkGuardianUserRequest
	if err := c.BodyParser(&body); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	// A request missing the student, the email or the account is the caller's mistake, not ours.
	if strings.TrimSpace(body.StudentID) == "" || strings.TrimSpace(body.Email) == "" || strings.TrimSpace(body.UserID) == "" {
		return response.Error(c, fiber.StatusBadRequest, "student_id, email and user_id are required")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.LinkGuardianUser(ctx, schoolID, body.StudentID, body.Email, body.UserID, body.FirstName, body.LastName); err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, fiber.Map{"linked": true})
}

// memberRecordCallers are the services that may use the student, guardian-claim and staff-lookup
// routes. Every internal route names its callers with onlyFrom: a service trusted by member-service
// (servicetoken.AllowedCallers) reaches only the routes that list it.
var memberRecordCallers = []string{
	"auth-service", "assessment-service", "finance-service", "academic-service", "notification-service",
}

// studentListCallers may list a school's students: the record callers, and billing-service, which
// counts them for a per-student plan's usage and nothing else (ADR-007).
var studentListCallers = append(slices.Clone(memberRecordCallers), "billing-service")

// teacherRoleReaders may learn which staff are active teachers: only academic-service, which names a
// teacher on a class-subject mapping.
var teacherRoleReaders = []string{"academic-service"}

// studentUserLinkReaders are the services that may resolve students to their linked users: only
// notification-service, which pushes to those users.
var studentUserLinkReaders = []string{"notification-service"}

// onlyFrom limits an internal route to the named calling services. The router's service-token check
// has already verified who the caller is.
func onlyFrom(services []string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !slices.Contains(services, middleware.ServiceCaller(c)) {
			return response.Error(c, fiber.StatusForbidden, "This service may not use this route")
		}
		return c.Next()
	}
}

// GuardiansByStudentsRequest names the students whose linked users are wanted (1 to 500 IDs).
type GuardiansByStudentsRequest struct {
	StudentIDs []string `json:"student_ids"`
}

// GuardiansByStudentsResponse lists, per known student of the school, its linked user IDs.
type GuardiansByStudentsResponse struct {
	Students []domain.StudentUserLinks `json:"students"`
}

// GuardiansByStudents answers notification-service's recipient lookup for push notifications.
// @Summary      [Internal] Users linked to students
// @Description  For each of the 1 to 500 given student IDs of the token's school, the student's own user ID and
// @Description  its guardians' user IDs. Unknown IDs, IDs of another school and students with no linked user are
// @Description  omitted. IDs only, no names or contact data. Only notification-service may call it. Not routed
// @Description  by the API gateway.
// @Tags         internal
// @Accept       json
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        request body GuardiansByStudentsRequest true "Student IDs"
// @Success      200 {object} response.APIResponse{data=GuardiansByStudentsResponse}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/guardians/by-students [post]
func (h *MemberHTTPHandler) GuardiansByStudents(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var req GuardiansByStudentsRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	links, err := h.svc.StudentUserLinks(ctx, schoolID, req.StudentIDs)
	if errors.Is(err, service.ErrStudentUserLinkIDs) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, GuardiansByStudentsResponse{Students: links})
}

// payrollReaders are the services that may read staff payroll data (bank details, leaves): only
// payroll-service (ADR-007).
var payrollReaders = []string{"payroll-service"}

// PayrollStaffByUserResponse is the answer of payroll's staff-by-user lookup: only the staff ID, empty
// when the user has no staff row in the school.
type PayrollStaffByUserResponse struct {
	StaffID string `json:"staff_id"`
}

// GetPayrollStaffByUser answers payroll-service's lookup of a staff member's own payslips (ADR-007).
// Unlike GetStaffByUser it keeps TERMINATED staff, who still read the payslips they were paid.
// @Summary      [Internal] Resolve a platform user to their staff ID for payroll, any status
// @Description  Returns the ID of the staff member of the token's school linked to the user, whatever their status
// @Description  (TERMINATED included), or an empty staff_id when the user has no staff row there. The school comes
// @Description  from the service token. Only payroll-service may call it. Not routed by the API gateway.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        userId path string true "Platform user ID (from a verified user token)"
// @Success      200 {object} response.APIResponse{data=PayrollStaffByUserResponse}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/staff/payroll-by-user/{userId} [get]
func (h *MemberHTTPHandler) GetPayrollStaffByUser(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := c.Params("userId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staffID, err := h.svc.PayrollStaffIDByUser(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, PayrollStaffByUserResponse{StaffID: staffID})
}

// PayrollProfilesRequest names the staff whose payroll profiles are wanted: up to 500 IDs, or none
// for every ACTIVE staff member.
type PayrollProfilesRequest struct {
	StaffIDs []string `json:"staff_ids"`
}

// PayrollProfilesResponse lists the payroll profiles of the known staff of the token's school.
type PayrollProfilesResponse struct {
	Staff []domain.PayrollProfile `json:"staff"`
}

// PayrollProfiles answers payroll-service's staff lookup for salary structures and payslips.
// @Summary      [Internal] Payroll profiles of staff members
// @Description  The payslip header fields and bank account of the given staff of the token's school (up to 500 IDs,
// @Description  any status), or of every ACTIVE staff member when staff_ids is empty or left out. Unknown IDs and IDs
// @Description  of another school are omitted. Holds bank details: only payroll-service may call it, and the answer
// @Description  is never logged. Not routed by the API gateway.
// @Tags         internal
// @Accept       json
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        request body PayrollProfilesRequest false "Staff IDs; empty for all active staff"
// @Success      200 {object} response.APIResponse{data=PayrollProfilesResponse}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/staff/payroll-profiles [post]
func (h *MemberHTTPHandler) PayrollProfiles(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var req PayrollProfilesRequest
	if len(c.Body()) > 0 {
		if err := c.BodyParser(&req); err != nil {
			return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
		}
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	profiles, err := h.svc.PayrollProfiles(ctx, schoolID, req.StaffIDs)
	if errors.Is(err, service.ErrPayrollProfileIDs) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, PayrollProfilesResponse{Staff: profiles})
}

// ApprovedLeavesRequest names the staff (1 to 500 IDs), the date range (YYYY-MM-DD, inclusive) and
// optionally one leave type.
type ApprovedLeavesRequest struct {
	StaffIDs  []string `json:"staff_ids"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	LeaveType string   `json:"leave_type,omitempty"`
}

// ApprovedLeaveItem is one approved leave: who, which type and which days (YYYY-MM-DD, inclusive).
type ApprovedLeaveItem struct {
	StaffID   string `json:"staff_id"`
	LeaveType string `json:"leave_type"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
}

// ApprovedLeavesResponse lists the approved leaves found.
type ApprovedLeavesResponse struct {
	Leaves []ApprovedLeaveItem `json:"leaves"`
}

// ApprovedLeaves answers payroll-service's unpaid-leave lookup for a payroll period.
// @Summary      [Internal] Approved leaves of staff members in a date range
// @Description  The APPROVED leaves of the given staff of the token's school (1 to 500 IDs) that overlap from..to
// @Description  (YYYY-MM-DD, inclusive), of leave_type only when given. Unknown IDs and IDs of another school have
// @Description  no leaves in the answer. Only payroll-service may call it. Not routed by the API gateway.
// @Tags         internal
// @Accept       json
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        request body ApprovedLeavesRequest true "Staff IDs, date range and optional leave type"
// @Success      200 {object} response.APIResponse{data=ApprovedLeavesResponse}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/staff/approved-leaves [post]
func (h *MemberHTTPHandler) ApprovedLeaves(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var req ApprovedLeavesRequest
	if err := c.BodyParser(&req); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	leaves, err := h.svc.ApprovedLeaves(ctx, schoolID, req.StaffIDs, req.From, req.To, req.LeaveType)
	if errors.Is(err, service.ErrApprovedLeaveIDs) || errors.Is(err, service.ErrApprovedLeaveRange) || errors.Is(err, domain.ErrInvalidLeaveType) {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	items := make([]ApprovedLeaveItem, 0, len(leaves))
	for _, l := range leaves {
		items = append(items, ApprovedLeaveItem{
			StaffID: l.StaffID, LeaveType: string(l.LeaveType),
			StartDate: l.StartDate.Format(time.DateOnly), EndDate: l.EndDate.Format(time.DateOnly),
		})
	}
	return response.Success(c, ApprovedLeavesResponse{Leaves: items})
}
