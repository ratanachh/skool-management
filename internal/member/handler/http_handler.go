package handler

import (
	"context"
	"errors"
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
	router.Get("/students/:id/siblings", read, h.GetStudentSiblings)
	router.Post("/guardians", write, h.CreateGuardian)
	router.Get("/guardians", read, h.ListGuardians)
	router.Get("/guardians/:id", read, h.GetGuardian)

	// Student Progression & Promotions
	router.Post("/students/:id/promote", write, h.PromoteStudent)
	router.Post("/students/batch-promote", write, h.BatchPromoteStudents)
	router.Post("/students/:id/retain", write, h.RetainStudent)
	router.Post("/students/:id/withdraw", write, h.WithdrawStudent)
	router.Get("/students/:id/progressions", read, h.ListStudentProgressions)
}

// RegisterInternalRoutes mounts the student reads other services make through pkg/memberclient.
// router must already require a service token (middleware.RequireServiceToken), which also
// supplies the tenant.
func (h *MemberHTTPHandler) RegisterInternalRoutes(router fiber.Router) {
	router.Get("/students", h.ListStudents)
	router.Get("/students/:id", h.GetStudent)
	router.Post("/guardians/verify-claim", h.VerifyGuardianClaim)
	router.Post("/guardians/link-user", h.LinkGuardianUser)
	router.Get("/staff/by-user/:userId", h.GetStaffByUser)
	router.Post("/staff/exists", h.StaffExists)
}

// StaffByUserResponse is the allow-listed answer of the staff-by-user lookup: only the staff ID.
type StaffByUserResponse struct {
	StaffID string `json:"staff_id"`
}

// GetStaffByUser answers academic-service's staff lookup for the teacher-scope check (ADR-004).
// @Summary      [Internal] Resolve a platform user to their staff ID
// @Description  Returns the ID of the staff member of the token's school linked to the user, or an empty
// @Description  staff_id when the user has no staff row there (or is TERMINATED). The school comes from the
// @Description  service token. Not routed by the API gateway.
// @Tags         internal
// @Produce      json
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

	staffID, err := h.svc.StaffIDByUser(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, StaffByUserResponse{StaffID: staffID})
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
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        payload body LinkGuardianUserRequest true "Guardian and parent account"
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/guardians/link-user [post]
func (h *MemberHTTPHandler) LinkGuardianUser(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var body LinkGuardianUserRequest
	if err := c.BodyParser(&body); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.LinkGuardianUser(ctx, schoolID, body.StudentID, body.Email, body.UserID, body.FirstName, body.LastName); err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, fiber.Map{"linked": true})
}

// -------------------------------------------------------------
// Staff Handlers
// -------------------------------------------------------------

// ListStaff godoc
// @Summary      List faculty and staff members
// @Description  Get directory of school teachers and administrative staff with optional filtering
// @Tags         staff
// @Produce      json
// @Param        department query string false "Department filter (e.g. Science, Mathematics)"
// @Param        designation query string false "Designation filter (e.g. Head of Department, Senior Teacher)"
// @Param        role query string false "Role filter (e.g. TEACHER, SCHOOL_ADMIN)"
// @Param        status query string false "Status filter (e.g. ACTIVE, ON_LEAVE, TERMINATED)"
// @Param        q query string false "Search name, email or employee code"
// @Param        page query int false "Page number. Sending page, page_size or q returns a paginated response"
// @Param        page_size query int false "Page size (default 20, max 100)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff [get]
func (h *MemberHTTPHandler) ListStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	dept := c.Query("department")
	desig := c.Query("designation")
	role := c.Query("role")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if wantsPage(c) {
		page, pageSize, offset := pageParams(c)
		list, total, err := h.svc.SearchStaff(ctx, schoolID, domain.StaffFilter{
			Department: dept, Designation: desig, Role: role, Status: status, Query: c.Query("q"), Offset: offset, Limit: pageSize,
		})
		if err != nil {
			return response.FromError(c, fiber.StatusInternalServerError, err)
		}
		for _, member := range list {
			member.RedactBankDetails()
		}
		if list == nil {
			list = []*domain.StaffMember{}
		}
		return response.Paginated(c, list, total, page, pageSize)
	}

	list, err := h.svc.ListStaff(ctx, schoolID, dept, desig, role, status)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	// The directory is open to teachers (member:read) and has no use for bank details.
	for _, member := range list {
		member.RedactBankDetails()
	}
	return response.Success(c, list)
}

// GetStaffStats godoc
// @Summary      Get staff directory statistics
// @Description  Staff totals by status and role, plus the number of departments, without loading the directory
// @Tags         staff
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.StaffStats}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/stats [get]
func (h *MemberHTTPHandler) GetStaffStats(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	stats, err := h.svc.GetStaffStats(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, stats)
}

// GetStaff godoc
// @Summary      Get staff member profile
// @Description  Retrieve detailed employee profile and qualifications
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id} [get]
func (h *MemberHTTPHandler) GetStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.GetStaff(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	// Bank details are for payroll administrators, not everyone who can read the directory.
	if !middleware.HasPermission(c, rbac.PermMemberWrite) {
		staff.RedactBankDetails()
	}
	return response.Success(c, staff)
}

// wantsPage reports whether the caller asked for a page of a directory. Without any of these
// parameters the list stays complete and unpaged, which pkg/memberclient relies on.
func wantsPage(c *fiber.Ctx) bool {
	return c.Query("page") != "" || c.Query("page_size") != "" || c.Query("q") != ""
}

// pageParams reads and bounds the pagination parameters.
func pageParams(c *fiber.Ctx) (page int, pageSize int, offset int) {
	page, pageSize = c.QueryInt("page", 1), c.QueryInt("page_size", 20)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	return page, pageSize, (page - 1) * pageSize
}

// CreateStaff godoc
// @Summary      Onboard new staff member
// @Description  Register a new teacher or administrative officer with qualifications and contact info
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        request body service.CreateStaffDTO true "Staff onboarding payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff [post]
func (h *MemberHTTPHandler) CreateStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateStaffDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.CreateStaff(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, staff)
}

// UpdateStaff godoc
// @Summary      Update staff profile
// @Description  Modify employee profile, designation, emergency contacts, or status
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.UpdateStaffDTO true "Staff update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id} [put]
func (h *MemberHTTPHandler) UpdateStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateStaffDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	staff, err := h.svc.UpdateStaff(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, staff)
}

// DeleteStaff godoc
// @Summary      Deactivate staff member
// @Description  Remove or archive a faculty staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id} [delete]
func (h *MemberHTTPHandler) DeleteStaff(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteStaff(ctx, schoolID, id); err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, fiber.Map{"message": "Staff member deleted successfully"})
}

// GetStaffWorkload godoc
// @Summary      Get teacher workload summary
// @Description  Retrieve teaching hours and assigned subjects for a faculty teacher
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/workload [get]
func (h *MemberHTTPHandler) GetStaffWorkload(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	workload, err := h.svc.GetStaffWorkload(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, workload)
}

// -------------------------------------------------------------
// Staff Leaves Handlers
// -------------------------------------------------------------

// ApplyLeave godoc
// @Summary      Submit a staff leave request
// @Description  Employee applies for annual, sick, or casual time off
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.ApplyLeaveDTO true "Leave request payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/leaves [post]
func (h *MemberHTTPHandler) ApplyLeave(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")
	var dto service.ApplyLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	leave, err := h.svc.ApplyLeave(ctx, schoolID, staffID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, leave)
}

// ListLeaves godoc
// @Summary      List staff leave requests
// @Description  Get leave request history for a staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        status query string false "Filter by status (PENDING, APPROVED, REJECTED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/leaves [get]
func (h *MemberHTTPHandler) ListLeaves(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	leaves, err := h.svc.ListLeaves(ctx, schoolID, staffID, status)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, leaves)
}

// ReviewLeave godoc
// @Summary      Approve or reject a staff leave request
// @Description  Administrative officer reviews and approves/rejects a pending leave request
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        leaveId path string true "Leave Request ID"
// @Param        request body service.ReviewLeaveDTO true "Review payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/leaves/{leaveId} [patch]
func (h *MemberHTTPHandler) ReviewLeave(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	leaveID := c.Params("leaveId")
	var dto service.ReviewLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	leave, err := h.svc.ReviewLeave(ctx, schoolID, leaveID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, leave)
}

// -------------------------------------------------------------
// Performance Reviews Handlers
// -------------------------------------------------------------

// CreateReview godoc
// @Summary      Record staff performance appraisal
// @Description  Add an annual/periodic performance evaluation with 1-5 rating and goals
// @Tags         staff
// @Accept       json
// @Produce      json
// @Param        id path string true "Staff ID"
// @Param        request body service.CreateReviewDTO true "Performance review payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/reviews [post]
func (h *MemberHTTPHandler) CreateReview(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")
	var dto service.CreateReviewDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	review, err := h.svc.CreateReview(ctx, schoolID, staffID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, review)
}

// ListReviews godoc
// @Summary      List staff performance reviews
// @Description  Get historical evaluations and ratings for a staff member
// @Tags         staff
// @Produce      json
// @Param        id path string true "Staff ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/{id}/reviews [get]
func (h *MemberHTTPHandler) ListReviews(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	staffID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	reviews, err := h.svc.ListReviews(ctx, schoolID, staffID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, reviews)
}

// -------------------------------------------------------------
// Student Admissions & Directory Handlers
// -------------------------------------------------------------

// ListStudents godoc
// @Summary      List enrolled students
// @Description  Retrieve student directory filtered by class, section, or status
// @Tags         students
// @Produce      json
// @Param        class_id query string false "Class ID filter"
// @Param        section_id query string false "Section ID filter"
// @Param        status query string false "Enrollment status filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students [get]
func (h *MemberHTTPHandler) ListStudents(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	status := c.Query("status")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if wantsPage(c) {
		page, pageSize, offset := pageParams(c)
		students, total, err := h.svc.SearchStudents(ctx, schoolID, domain.StudentFilter{
			ClassID: classID, SectionID: sectionID, Status: status, Query: c.Query("q"), Offset: offset, Limit: pageSize,
		})
		if err != nil {
			return response.FromError(c, fiber.StatusInternalServerError, err)
		}
		if students == nil {
			students = []*domain.Student{}
		}
		return response.Paginated(c, students, total, page, pageSize)
	}

	students, err := h.svc.ListStudents(ctx, schoolID, classID, sectionID, status)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, students)
}

// GetStudentStats godoc
// @Summary      Get student directory statistics
// @Description  Student totals by status and active enrollment per class section, without loading the directory
// @Tags         students
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.StudentStats}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/stats [get]
func (h *MemberHTTPHandler) GetStudentStats(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	stats, err := h.svc.GetStudentStats(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, stats)
}

// GetStudent godoc
// @Summary      Get student by ID
// @Description  Retrieve complete profile and guardian details for a student
// @Tags         students
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id} [get]
func (h *MemberHTTPHandler) GetStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.GetStudent(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, student)
}

// UpdateStudent godoc
// @Summary      Update student profile
// @Description  Modify student demographics, address, medical notes, or status
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.UpdateStudentDTO true "Student update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id} [put]
func (h *MemberHTTPHandler) UpdateStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")
	var dto service.UpdateStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.UpdateStudent(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, student)
}

// AdmitStudent godoc
// @Summary      Admit new student
// @Description  Process student admission with guardians and KYC documents
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        request body service.AdmitStudentDTO true "Student admission payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /admissions [post]
func (h *MemberHTTPHandler) AdmitStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.AdmitStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.AdmitStudent(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, student)
}

// -------------------------------------------------------------
// Student Guardians & Siblings Handlers
// -------------------------------------------------------------

// ListStudentGuardians godoc
// @Summary      List guardians for a student
// @Description  Retrieve parent and guardian profiles mapped to a specific student
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/guardians [get]
func (h *MemberHTTPHandler) ListStudentGuardians(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.ListStudentGuardians(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, guardians)
}

// LinkGuardian godoc
// @Summary      Link guardian to student
// @Description  Associate an existing parent/guardian profile with a student
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.LinkGuardianDTO true "Link guardian payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/guardians [post]
func (h *MemberHTTPHandler) LinkGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.LinkGuardianDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.LinkGuardianToStudent(ctx, schoolID, studentID, dto); err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, fiber.Map{"message": "Guardian linked successfully"})
}

// GetStudentSiblings godoc
// @Summary      Get student siblings
// @Description  Find sibling pupils sharing parents/guardians with the student
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/siblings [get]
func (h *MemberHTTPHandler) GetStudentSiblings(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	siblings, err := h.svc.GetStudentSiblings(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, siblings)
}

// CreateGuardian godoc
// @Summary      Create guardian profile
// @Description  Register a parent/guardian in the school directory
// @Tags         guardians
// @Accept       json
// @Produce      json
// @Param        request body service.CreateGuardianDTO true "Guardian creation payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /guardians [post]
func (h *MemberHTTPHandler) CreateGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateGuardianDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.CreateGuardian(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, guardian)
}

// ListGuardians godoc
// @Summary      List guardians
// @Description  Search and list parents and guardians registered in the school
// @Tags         guardians
// @Produce      json
// @Param        search query string false "Search query (name, email, phone)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /guardians [get]
func (h *MemberHTTPHandler) ListGuardians(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	search := c.Query("search")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardians, err := h.svc.ListGuardians(ctx, schoolID, search)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, guardians)
}

// GetGuardian godoc
// @Summary      Get guardian by ID
// @Description  Retrieve guardian profile details
// @Tags         guardians
// @Produce      json
// @Param        id path string true "Guardian ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /guardians/{id} [get]
func (h *MemberHTTPHandler) GetGuardian(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	guardian, err := h.svc.GetGuardian(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, guardian)
}

// -------------------------------------------------------------
// Student Progression & Promotions Handlers
// -------------------------------------------------------------

// PromoteStudent godoc
// @Summary      Promote student to next class
// @Description  Advance student to next academic year and target class/section
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.PromoteStudentDTO true "Promotion payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/promote [post]
func (h *MemberHTTPHandler) PromoteStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.PromoteStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.PromoteStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, student)
}

// BatchPromoteStudents godoc
// @Summary      Batch promote entire class or section
// @Description  End-of-year batch promotion tool to advance students from source class/section to target class/section
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        request body service.BatchPromoteDTO true "Batch promotion payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/batch-promote [post]
func (h *MemberHTTPHandler) BatchPromoteStudents(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.BatchPromoteDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	count, err := h.svc.BatchPromoteStudents(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, fiber.Map{"promoted_count": count})
}

// RetainStudent godoc
// @Summary      Retain student in current grade
// @Description  Mark student to repeat grade for next academic year
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.RetainStudentDTO true "Retention payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/retain [post]
func (h *MemberHTTPHandler) RetainStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.RetainStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.RetainStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, student)
}

// WithdrawStudent godoc
// @Summary      Withdraw student and generate Transfer Certificate
// @Description  Process student withdrawal and assign Transfer Certificate number
// @Tags         students
// @Accept       json
// @Produce      json
// @Param        id path string true "Student ID"
// @Param        request body service.WithdrawStudentDTO true "Withdrawal payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/withdraw [post]
func (h *MemberHTTPHandler) WithdrawStudent(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")
	var dto service.WithdrawStudentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.WithdrawStudent(ctx, schoolID, studentID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Success(c, student)
}

// ListStudentProgressions godoc
// @Summary      Get student academic progression trail
// @Description  Retrieve history of promotions, retentions, and transfers
// @Tags         students
// @Produce      json
// @Param        id path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /students/{id}/progressions [get]
func (h *MemberHTTPHandler) ListStudentProgressions(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	studentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	progressions, err := h.svc.ListStudentProgressions(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, progressions)
}
