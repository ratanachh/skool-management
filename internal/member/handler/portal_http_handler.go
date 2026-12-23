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

// PortalHTTPHandler exposes self-service endpoints backing the Student & Parent Portals,
// plus the internal ownership-resolution endpoint consumed by other microservices.
type PortalHTTPHandler struct {
	svc *service.MemberService
}

func NewPortalHTTPHandler(svc *service.MemberService) *PortalHTTPHandler {
	return &PortalHTTPHandler{svc: svc}
}

func (h *PortalHTTPHandler) RegisterRoutes(router fiber.Router) {
	// Student Portal: self profile
	router.Get("/student/me", middleware.RequireRole(rbac.RoleStudent), h.GetMyStudentProfile)
	router.Get("/student/leave-requests", middleware.RequireRole(rbac.RoleStudent), h.ListMyLeaveRequestsAsStudent)

	// Parent Portal: multi-child switcher
	router.Get("/parent/children", middleware.RequireRole(rbac.RoleParent), h.ListMyChildren)
	router.Get("/parent/children/:studentId", middleware.RequireRole(rbac.RoleParent), h.GetMyChild)

	// Parent Portal: student leave / absence excuse requests
	router.Post("/parent/children/:studentId/leave-requests", middleware.RequireRole(rbac.RoleParent), h.ApplyStudentLeave)
	router.Get("/parent/children/:studentId/leave-requests", middleware.RequireRole(rbac.RoleParent), h.ListChildLeaveRequests)

	// School Admin / Teacher: leave request review queue
	router.Get("/leave-requests", middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin), h.ListLeaveRequestsForReview)
	router.Patch("/leave-requests/:id/status", middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin), h.ReviewStudentLeaveRequest)

	// Parent Portal: Parent-Teacher Meeting scheduling
	router.Post("/parent/children/:studentId/ptm-appointments", middleware.RequireRole(rbac.RoleParent), h.RequestPTMAppointment)
	router.Get("/parent/ptm-appointments", middleware.RequireRole(rbac.RoleParent), h.ListMyPTMAppointments)

	// Teacher / School Admin: PTM appointment management
	router.Get("/staff/ptm-appointments", middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin), h.ListStaffPTMAppointments)
	router.Patch("/ptm-appointments/:id/status", middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin), h.RespondPTMAppointment)
}

// RegisterInternalRoutes mounts the ownership resolver other services call through
// pkg/memberclient. router must already require a service token (middleware.RequireServiceToken),
// which also supplies the tenant. Register it before MemberHTTPHandler.RegisterInternalRoutes so
// "/students/authorized" isn't taken for a student ID.
func (h *PortalHTTPHandler) RegisterInternalRoutes(router fiber.Router) {
	router.Get("/students/authorized", onlyFrom(memberRecordCallers), h.GetAuthorizedStudents)
}

func callerContext(c *fiber.Ctx) (schoolID string, userID string) {
	schoolID = middleware.TenantID(c)
	userID = middleware.UserID(c)
	return schoolID, userID
}

// writeFailureStatus picks the status for a failed portal POST/PATCH. A caller
// that is not a linked guardian of the student (another family's child, a child in another
// school, or no guardian record at all) gets 403, as the matching GET handlers answer (C-02).
// A record or staff member that does not exist in the caller's school gets 404. A decided request
// or a write the database aborted as a concurrent conflict gets 409, so the client can retry.
// Anything else, such as a validation error, keeps the 400 default.
func writeFailureStatus(err error) int {
	switch {
	case errors.Is(err, domain.ErrNotAuthorizedForStudent), errors.Is(err, domain.ErrGuardianNotFound):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrStaffNotFound),
		errors.Is(err, domain.ErrLeaveRequestNotFound),
		errors.Is(err, domain.ErrPTMAppointmentNotFound):
		return fiber.StatusNotFound
	case errors.Is(err, domain.ErrLeaveRequestAlreadyDecided), errors.Is(err, domain.ErrConcurrentRequest):
		return fiber.StatusConflict
	case errors.Is(err, domain.ErrTeacherScopeUnavailable):
		return fiber.StatusServiceUnavailable
	default:
		return fiber.StatusBadRequest
	}
}

// -------------------------------------------------------------
// Student Portal
// -------------------------------------------------------------

// GetMyStudentProfile godoc
// @Summary      Get my student profile
// @Description  Returns the authenticated STUDENT's own profile as an allow-listed portal DTO (C-04)
// @Tags         student-portal
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.PortalStudent}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/me [get]
func (h *PortalHTTPHandler) GetMyStudentProfile(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	// Portal routes answer with the allow-listed DTO only (C-04), never domain.Student.
	var profile *domain.PortalStudent
	profile, err := h.svc.GetMyStudentProfile(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, profile)
}

// ListMyLeaveRequestsAsStudent godoc
// @Summary      List my leave requests
// @Description  Lists the authenticated STUDENT's own submitted leave/absence excuse requests
// @Tags         student-portal
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/leave-requests [get]
func (h *PortalHTTPHandler) ListMyLeaveRequestsAsStudent(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	student, err := h.svc.GetMyStudentProfile(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	requests, err := h.svc.ListStudentLeaveRequests(ctx, schoolID, student.ID, c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, requests)
}

// -------------------------------------------------------------
// Parent Portal: Multi-Child Overview
// -------------------------------------------------------------

// ListMyChildren godoc
// @Summary      List my children
// @Description  Multi-child switcher: lists every student linked to the authenticated PARENT/guardian as allow-listed portal DTOs (C-04); [] when none is linked
// @Tags         parent-portal
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.PortalStudent}
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children [get]
func (h *PortalHTTPHandler) ListMyChildren(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var children []domain.PortalStudent
	children, err := h.svc.ListMyChildren(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, children)
}

// GetMyChild godoc
// @Summary      Get one linked child's profile
// @Description  Returns a single child's allow-listed profile (C-04) after verifying the caller is a linked guardian
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.PortalStudent}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId} [get]
func (h *PortalHTTPHandler) GetMyChild(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var child *domain.PortalStudent
	child, err := h.svc.GetMyChild(ctx, schoolID, userID, c.Params("studentId"))
	if err != nil {
		return response.FromError(c, fiber.StatusForbidden, err)
	}
	return response.Success(c, child)
}

// -------------------------------------------------------------
// Parent Portal: Leave / Absence Excuse Requests
// -------------------------------------------------------------

// ApplyStudentLeave godoc
// @Summary      Submit student leave / absence excuse
// @Description  Guardian submits an advance leave request or absence excuse note for a linked child
// @Tags         parent-portal
// @Accept       json
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        request body service.ApplyStudentLeaveDTO true "Leave request payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse "Invalid payload or leave request"
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Caller is not a linked guardian of the student"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/leave-requests [post]
func (h *PortalHTTPHandler) ApplyStudentLeave(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.ApplyStudentLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	leave, err := h.svc.ApplyStudentLeave(ctx, schoolID, userID, c.Params("studentId"), dto)
	if err != nil {
		return response.FromError(c, writeFailureStatus(err), err)
	}
	return response.Created(c, leave)
}

// ListChildLeaveRequests godoc
// @Summary      List a child's leave requests
// @Description  Guardian lists all leave/absence excuse requests submitted for a linked child
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/leave-requests [get]
func (h *PortalHTTPHandler) ListChildLeaveRequests(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if _, err := h.svc.GetMyChild(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, fiber.StatusForbidden, err)
	}
	requests, err := h.svc.ListStudentLeaveRequests(ctx, schoolID, studentID, c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, requests)
}

// -------------------------------------------------------------
// School Admin / Teacher: Leave Request Review
// -------------------------------------------------------------

// ListLeaveRequestsForReview godoc
// @Summary      List student leave requests for review
// @Description  Queue of submitted student leave requests, optionally filtered by student and status. A school
// @Description  admin sees every request of the school; a teacher only those of students of their own classes
// @Description  (ADR-004 grants). 503 when a teacher's class assignments cannot be read.
// @Tags         academic-operations
// @Produce      json
// @Param        student_id query string false "Filter by student ID"
// @Param        status query string false "Filter by status (PENDING, APPROVED, REJECTED)"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /leave-requests [get]
func (h *PortalHTTPHandler) ListLeaveRequestsForReview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	requests, err := h.svc.LeaveRequestsForReview(ctx, callerOf(c), c.Query("student_id"), c.Query("status"))
	if err != nil {
		return response.FromError(c, failureStatus(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, requests)
}

// ReviewStudentLeaveRequest godoc
// @Summary      Approve or reject a student leave request
// @Description  Decides a PENDING student leave request; the reviewer is the caller. A teacher may decide only
// @Description  requests of students of their own classes (others are 404). A request already decided is 409.
// @Tags         academic-operations
// @Accept       json
// @Produce      json
// @Param        id path string true "Leave Request ID"
// @Param        request body service.ReviewStudentLeaveDTO true "Review decision payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "Leave request not found in this school"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /leave-requests/{id}/status [patch]
func (h *PortalHTTPHandler) ReviewStudentLeaveRequest(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.ReviewStudentLeaveDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	leave, err := h.svc.ReviewStudentLeaveRequest(ctx, callerOf(c), c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, writeFailureStatus(err), err)
	}
	return response.Success(c, leave)
}

// -------------------------------------------------------------
// Parent Portal: Parent-Teacher Meeting Appointments
// -------------------------------------------------------------

// RequestPTMAppointment godoc
// @Summary      Request a Parent-Teacher Meeting appointment
// @Description  Guardian requests a meeting slot with a teacher regarding a linked child
// @Tags         parent-portal
// @Accept       json
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        request body service.RequestPTMAppointmentDTO true "PTM appointment request payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse "Invalid payload or PTM request"
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Caller is not a linked guardian of the student"
// @Failure      404 {object} response.APIResponse "Staff member not found in this school"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/ptm-appointments [post]
func (h *PortalHTTPHandler) RequestPTMAppointment(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.RequestPTMAppointmentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	appointment, err := h.svc.RequestPTMAppointment(ctx, schoolID, userID, c.Params("studentId"), dto)
	if err != nil {
		return response.FromError(c, writeFailureStatus(err), err)
	}
	return response.Created(c, appointment)
}

// ListMyPTMAppointments godoc
// @Summary      List my requested PTM appointments
// @Description  Lists all Parent-Teacher Meeting appointments requested by the authenticated guardian
// @Tags         parent-portal
// @Produce      json
// @Param        status query string false "Filter by status"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/ptm-appointments [get]
func (h *PortalHTTPHandler) ListMyPTMAppointments(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	appointments, err := h.svc.ListMyPTMAppointments(ctx, schoolID, userID, c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, appointments)
}

// -------------------------------------------------------------
// Teacher / School Admin: PTM Appointment Management
// -------------------------------------------------------------

// ListStaffPTMAppointments godoc
// @Summary      List PTM appointments addressed to me
// @Description  Teacher lists Parent-Teacher Meeting appointments requested with them
// @Tags         academic-operations
// @Produce      json
// @Param        status query string false "Filter by status"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /staff/ptm-appointments [get]
func (h *PortalHTTPHandler) ListStaffPTMAppointments(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	appointments, err := h.svc.ListStaffPTMAppointments(ctx, schoolID, userID, c.Query("status"))
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, appointments)
}

// RespondPTMAppointment godoc
// @Summary      Respond to a PTM appointment request
// @Description  The teacher the appointment is addressed to, or a school admin, confirms, declines, or completes
// @Description  it. For any other teacher the appointment is 404.
// @Tags         academic-operations
// @Accept       json
// @Produce      json
// @Param        id path string true "PTM Appointment ID"
// @Param        request body service.RespondPTMAppointmentDTO true "Response payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "PTM appointment not found in this school"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /ptm-appointments/{id}/status [patch]
func (h *PortalHTTPHandler) RespondPTMAppointment(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	var dto service.RespondPTMAppointmentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	appointment, err := h.svc.RespondPTMAppointment(ctx, callerOf(c), c.Params("id"), dto)
	if err != nil {
		return response.FromError(c, writeFailureStatus(err), err)
	}
	return response.Success(c, appointment)
}

// -------------------------------------------------------------
// Internal Service-to-Service Ownership Resolution
// -------------------------------------------------------------

// GetAuthorizedStudents godoc
// @Summary      [Internal] Resolve authorized student IDs for a platform user
// @Description  Service-to-service endpoint used by other microservices (assessment, academic) to
// @Description  verify which student records a caller (identified by their verified JWT user_id) may access.
// @Description  Requires an X-Service-Token from another internal service; the school comes from that token.
// @Tags         internal
// @Produce      json
// @Security     ServiceToken
// @Param        X-Service-Token header string true "Internal service token (pkg/servicetoken)"
// @Param        user_id query string true "Platform User ID (JWT sub claim)"
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /internal/students/authorized [get]
func (h *PortalHTTPHandler) GetAuthorizedStudents(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	userID := c.Query("user_id")
	if schoolID == "" || userID == "" {
		return response.Error(c, fiber.StatusBadRequest, "tenant and user_id are required")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	authorized, err := h.svc.ResolveAuthorizedStudents(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, authorized)
}
