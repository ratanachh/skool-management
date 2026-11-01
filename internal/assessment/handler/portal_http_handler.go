package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PortalHTTPHandler exposes self-scoped Student & Parent Portal endpoints for attendance, homework,
// exam results, and report cards. It is a thin adapter: request parsing, role/ownership guards, and
// response shaping only — the actual multi-service composition lives in service.PortalService, and
// single-entity pass-throughs call service.AssessmentService directly. Ownership of a given student
// is verified via member-service's internal identity resolver (pkg/memberclient) before any data
// leaves this service.
type PortalHTTPHandler struct {
	assessmentSvc *service.AssessmentService
	portalSvc     *service.PortalService
	memberClient  *memberclient.Client
}

func NewPortalHTTPHandler(assessmentSvc *service.AssessmentService, portalSvc *service.PortalService, memberClient *memberclient.Client) *PortalHTTPHandler {
	return &PortalHTTPHandler{
		assessmentSvc: assessmentSvc,
		portalSvc:     portalSvc,
		memberClient:  memberClient,
	}
}

func (h *PortalHTTPHandler) RegisterRoutes(router fiber.Router) {
	// Student Portal: own records
	router.Get("/student/attendance", middleware.RequireRole(rbac.RoleStudent), h.GetMyAttendance)
	router.Get("/student/homework", middleware.RequireRole(rbac.RoleStudent), h.ListMyHomework)
	router.Get("/student/homework/:assignmentId/submission", middleware.RequireRole(rbac.RoleStudent), h.GetMySubmission)
	router.Post("/student/homework/:assignmentId/submissions", middleware.RequireRole(rbac.RoleStudent), h.SubmitMyHomework)
	router.Get("/student/exams/:examId/results", middleware.RequireRole(rbac.RoleStudent), h.GetMyExamResults)
	router.Get("/student/report-cards/:examId", middleware.RequireRole(rbac.RoleStudent), h.GetMyReportCard)

	// Parent Portal: linked child records
	router.Get("/parent/children/:studentId/attendance", middleware.RequireRole(rbac.RoleParent), h.GetChildAttendance)
	router.Get("/parent/children/:studentId/homework", middleware.RequireRole(rbac.RoleParent), h.ListChildHomework)
	router.Get("/parent/children/:studentId/exams/:examId/results", middleware.RequireRole(rbac.RoleParent), h.GetChildExamResults)
	router.Get("/parent/children/:studentId/report-cards/:examId", middleware.RequireRole(rbac.RoleParent), h.GetChildReportCard)
}

func callerContext(c *fiber.Ctx) (schoolID string, userID string) {
	schoolID = middleware.TenantID(c)
	userID = middleware.UserID(c)
	return schoolID, userID
}

// resolveOwnStudentID confirms the caller is authorized as a STUDENT and returns their own student ID.
func (h *PortalHTTPHandler) resolveOwnStudentID(ctx context.Context, schoolID string, userID string) (string, error) {
	authorized, err := h.memberClient.GetAuthorizedStudents(ctx, schoolID, userID)
	if err != nil {
		return "", err
	}
	if authorized.Role != string(rbac.RoleStudent) || len(authorized.StudentIDs) == 0 {
		return "", memberclient.ErrAccessDenied
	}
	return authorized.StudentIDs[0], nil
}

// verifyChildAccess confirms the calling guardian is linked to studentID.
func (h *PortalHTTPHandler) verifyChildAccess(ctx context.Context, schoolID string, userID string, studentID string) error {
	_, err := h.memberClient.VerifyStudentAccess(ctx, schoolID, userID, studentID)
	return err
}

func accessErrorStatus(err error) int {
	switch {
	case errors.Is(err, memberclient.ErrAccessDenied):
		return fiber.StatusForbidden
	case errors.Is(err, memberclient.ErrUnavailable):
		return fiber.StatusServiceUnavailable
	default:
		return fiber.StatusBadGateway
	}
}

// -------------------------------------------------------------
// Attendance
// -------------------------------------------------------------

// GetMyAttendance godoc
// @Summary      Get my attendance history & stats
// @Description  Resolves the authenticated STUDENT's own attendance stats and detailed history for a date range
// @Tags         student-portal
// @Produce      json
// @Param        start_date query string false "Start date YYYY-MM-DD"
// @Param        end_date query string false "End date YYYY-MM-DD"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/attendance [get]
func (h *PortalHTTPHandler) GetMyAttendance(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondAttendance(c, ctx, schoolID, studentID)
}

// GetChildAttendance godoc
// @Summary      Get a child's attendance history & stats
// @Description  Guardian views a linked child's attendance stats and detailed history for a date range
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        start_date query string false "Start date YYYY-MM-DD"
// @Param        end_date query string false "End date YYYY-MM-DD"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/attendance [get]
func (h *PortalHTTPHandler) GetChildAttendance(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if err := h.verifyChildAccess(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondAttendance(c, ctx, schoolID, studentID)
}

func (h *PortalHTTPHandler) respondAttendance(c *fiber.Ctx, ctx context.Context, schoolID string, studentID string) error {
	view, err := h.portalSvc.GetStudentAttendanceView(ctx, schoolID, studentID, c.Query("start_date"), c.Query("end_date"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, view)
}

// -------------------------------------------------------------
// Homework
// -------------------------------------------------------------

// ListMyHomework godoc
// @Summary      List my assigned homework
// @Description  Lists homework assigned to the authenticated STUDENT's class/section, merged with their own submission status
// @Tags         student-portal
// @Produce      json
// @Param        class_id query string true "Class ID"
// @Param        section_id query string false "Section ID"
// @Param        subject_id query string false "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/homework [get]
func (h *PortalHTTPHandler) ListMyHomework(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondHomework(c, ctx, schoolID, studentID)
}

// ListChildHomework godoc
// @Summary      List a child's assigned homework
// @Description  Guardian views homework assigned to a linked child's class/section, merged with submission status
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        class_id query string true "Class ID"
// @Param        section_id query string false "Section ID"
// @Param        subject_id query string false "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/homework [get]
func (h *PortalHTTPHandler) ListChildHomework(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if err := h.verifyChildAccess(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondHomework(c, ctx, schoolID, studentID)
}

func (h *PortalHTTPHandler) respondHomework(c *fiber.Ctx, ctx context.Context, schoolID string, studentID string) error {
	classID := c.Query("class_id")
	if classID == "" {
		return response.Error(c, fiber.StatusBadRequest, "class_id is required")
	}

	items, err := h.portalSvc.ListStudentHomework(ctx, schoolID, studentID, classID, c.Query("section_id"), c.Query("subject_id"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, items)
}

// GetMySubmission godoc
// @Summary      Get my submission for an assignment
// @Description  Returns the authenticated STUDENT's own submission, grading, and feedback for one assignment
// @Tags         student-portal
// @Produce      json
// @Param        assignmentId path string true "Assignment ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/homework/{assignmentId}/submission [get]
func (h *PortalHTTPHandler) GetMySubmission(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}

	sub, err := h.assessmentSvc.GetSubmissionByStudent(ctx, schoolID, c.Params("assignmentId"), studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, sub)
}

// SubmitMyHomework godoc
// @Summary      Submit my homework
// @Description  Authenticated STUDENT uploads/submits completed coursework for an assignment
// @Tags         student-portal
// @Accept       json
// @Produce      json
// @Param        assignmentId path string true "Assignment ID"
// @Param        request body service.SubmitAssignmentDTO true "Submission payload (student_id is ignored; resolved from the caller's identity)"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/homework/{assignmentId}/submissions [post]
func (h *PortalHTTPHandler) SubmitMyHomework(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}

	var dto service.SubmitAssignmentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}
	// The submitting student's identity is always resolved server-side from the verified JWT,
	// never trusted from the request body, to prevent a student from submitting on another's behalf.
	dto.StudentID = studentID

	sub, err := h.assessmentSvc.SubmitAssignment(ctx, schoolID, c.Params("assignmentId"), dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, sub)
}

// -------------------------------------------------------------
// Exam Results & Report Cards
// -------------------------------------------------------------

// GetMyExamResults godoc
// @Summary      Get my exam results
// @Description  Returns the authenticated STUDENT's own recorded marks for a given exam
// @Tags         student-portal
// @Produce      json
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/exams/{examId}/results [get]
func (h *PortalHTTPHandler) GetMyExamResults(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	results, err := h.assessmentSvc.ListExamResults(ctx, schoolID, c.Params("examId"), "", studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, results)
}

// GetChildExamResults godoc
// @Summary      Get a child's exam results
// @Description  Guardian views a linked child's recorded marks for a given exam
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/exams/{examId}/results [get]
func (h *PortalHTTPHandler) GetChildExamResults(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if err := h.verifyChildAccess(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	results, err := h.assessmentSvc.ListExamResults(ctx, schoolID, c.Params("examId"), "", studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, results)
}

// GetMyReportCard godoc
// @Summary      Get my official report card
// @Description  Generates the authenticated STUDENT's own term report card with subject breakdown, GPA, and class rank
// @Tags         student-portal
// @Produce      json
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/report-cards/{examId} [get]
func (h *PortalHTTPHandler) GetMyReportCard(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	card, err := h.assessmentSvc.GenerateStudentReportCard(ctx, schoolID, c.Params("examId"), studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, card)
}

// GetChildReportCard godoc
// @Summary      Get a child's official report card
// @Description  Guardian generates and downloads a linked child's term report card
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/report-cards/{examId} [get]
func (h *PortalHTTPHandler) GetChildReportCard(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if err := h.verifyChildAccess(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	card, err := h.assessmentSvc.GenerateStudentReportCard(ctx, schoolID, c.Params("examId"), studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, card)
}
