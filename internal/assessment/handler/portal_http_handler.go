package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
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
	router.Get("/student/exams", middleware.RequireRole(rbac.RoleStudent), h.ListMyExams)
	router.Get("/student/exams/:examId/results", middleware.RequireRole(rbac.RoleStudent), h.GetMyExamResults)
	router.Get("/student/report-cards/:examId", middleware.RequireRole(rbac.RoleStudent), h.GetMyReportCard)

	// Parent Portal: linked child records
	router.Get("/parent/children/:studentId/attendance", middleware.RequireRole(rbac.RoleParent), h.GetChildAttendance)
	router.Get("/parent/children/:studentId/homework", middleware.RequireRole(rbac.RoleParent), h.ListChildHomework)
	router.Get("/parent/children/:studentId/exams", middleware.RequireRole(rbac.RoleParent), h.ListChildExams)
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

// errStudentNotFound answers a student that member-service does not know in the caller's school.
var errStudentNotFound = apperr.New("student not found")

// studentClassID looks up the student's current class in the caller's school. Run it only after
// the access check. ErrUnavailable becomes 503; any other failure means the student is not in
// this school and becomes 404.
func (h *PortalHTTPHandler) studentClassID(ctx context.Context, schoolID string, studentID string) (string, int, error) {
	student, status, err := h.studentEnrolment(ctx, schoolID, studentID)
	if err != nil {
		return "", status, err
	}
	return student.ClassID, 0, nil
}

// studentEnrolment returns the student's member-service record (current class and section) in the
// caller's school, with the same status mapping as studentClassID.
func (h *PortalHTTPHandler) studentEnrolment(ctx context.Context, schoolID string, studentID string) (*memberclient.Student, int, error) {
	student, err := h.memberClient.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		if errors.Is(err, memberclient.ErrUnavailable) {
			return nil, fiber.StatusServiceUnavailable, err
		}
		return nil, fiber.StatusNotFound, errStudentNotFound
	}
	return student, 0, nil
}

// ensureExamVisible resolves the student's class and returns a non-zero status unless the exam is
// PUBLISHED and scheduled for that class.
func (h *PortalHTTPHandler) ensureExamVisible(ctx context.Context, schoolID string, studentID string, examID string) (int, error) {
	classID, status, err := h.studentClassID(ctx, schoolID, studentID)
	if err != nil {
		return status, err
	}
	if err := h.portalSvc.EnsureExamVisible(ctx, schoolID, examID, classID); err != nil {
		if errors.Is(err, domain.ErrExamNotFound) {
			return fiber.StatusNotFound, domain.ErrExamNotFound
		}
		return fiber.StatusInternalServerError, err
	}
	return 0, nil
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
// @Failure      401 {object} response.APIResponse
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
// @Failure      401 {object} response.APIResponse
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
// @Description  Lists the PUBLISHED homework of the authenticated STUDENT's own class and section (resolved from the enrolment record), each with the student's own submission status, grade and feedback. Always an array; empty when the student has no class. Marks, feedback and graded_at are present only when the submission is GRADED; a SUBMITTED or LATE submission has no such keys.
// @Tags         student-portal
// @Produce      json
// @Param        subject_id query string false "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.PortalHomeworkItem}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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
// @Description  Guardian lists the PUBLISHED homework of a linked child's own class and section (resolved from the enrolment record), each with the child's submission status, grade and feedback. Always an array; empty when the child has no class. Marks, feedback and graded_at are present only when the submission is GRADED; a SUBMITTED or LATE submission has no such keys.
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        subject_id query string false "Subject ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.PortalHomeworkItem}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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
	student, status, err := h.studentEnrolment(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, status, err)
	}
	items, err := h.portalSvc.ListStudentHomework(service.WithRequestID(ctx, c.Get(fiber.HeaderXRequestID)), schoolID, studentID, student.ClassID, student.SectionID, c.Query("subject_id"))
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, items)
}

// GetMySubmission godoc
// @Summary      Get my submission for an assignment
// @Description  Returns the authenticated STUDENT's own submission, grade and feedback for one assignment as an allow-listed view (no submission, school or student identifiers, grader or assignment title). 404 when the student has no submission for that assignment in the caller's school. Marks, feedback and graded_at are present only when the submission is GRADED; a SUBMITTED or LATE submission has no such keys.
// @Tags         student-portal
// @Produce      json
// @Param        assignmentId path string true "Assignment ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=domain.PortalSubmission}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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

	sub, err := h.portalSvc.GetStudentSubmission(ctx, schoolID, studentID, c.Params("assignmentId"))
	if err != nil {
		if errors.Is(err, domain.ErrSubmissionNotFound) {
			return response.FromError(c, fiber.StatusNotFound, domain.ErrSubmissionNotFound)
		}
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, sub)
}

// SubmitMyHomework godoc
// @Summary      Submit my homework
// @Description  Authenticated STUDENT submits (or resubmits) coursework for a PUBLISHED assignment of their own class and section, resolved from the enrolment record. An assignment that is missing, of another school, not PUBLISHED, or for another class or section answers 404 and writes nothing. Homework that stops being PUBLISHED, or stops being set for their class and section, while the request is handled answers 409 "this homework is closed" and writes nothing. 400 only for an invalid payload (malformed JSON, neither submission_text nor submission_file_url, or a submission_file_url that is not a plain https URL). A submission already GRADED cannot be resubmitted: 409, nothing written, the grade untouched. Returns the allow-listed submission view. Marks, feedback and graded_at are present only when the submission is GRADED; a SUBMITTED or LATE submission has no such keys.
// @Tags         student-portal
// @Accept       json
// @Produce      json
// @Param        assignmentId path string true "Assignment ID"
// @Param        request body service.SubmitHomeworkDTO true "Submission payload (the student is resolved from the caller's identity)"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse{data=domain.PortalSubmission}
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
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

	var body service.SubmitHomeworkDTO
	if err := c.BodyParser(&body); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	dto := service.SubmitAssignmentDTO{SubmissionText: body.SubmissionText, SubmissionFileURL: body.SubmissionFileURL}

	// Class and section come from the enrolment record, never from the request, exactly as the
	// homework list resolves them.
	student, status, err := h.studentEnrolment(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, status, err)
	}

	sub, err := h.portalSvc.SubmitStudentHomework(ctx, schoolID, studentID, student.ClassID, student.SectionID, c.Params("assignmentId"), dto)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrEmptySubmission):
			return response.FromError(c, fiber.StatusBadRequest, domain.ErrEmptySubmission)
		case errors.Is(err, domain.ErrInvalidSubmissionLink):
			return response.FromError(c, fiber.StatusBadRequest, domain.ErrInvalidSubmissionLink)
		case errors.Is(err, domain.ErrAssignmentNotFound):
			return response.FromError(c, fiber.StatusNotFound, domain.ErrAssignmentNotFound)
		case errors.Is(err, domain.ErrAssignmentClosed):
			return response.FromError(c, fiber.StatusConflict, domain.ErrAssignmentClosed)
		case errors.Is(err, domain.ErrSubmissionAlreadyGraded):
			return response.FromError(c, fiber.StatusConflict, domain.ErrSubmissionAlreadyGraded)
		default:
			return response.FromError(c, fiber.StatusInternalServerError, err)
		}
	}
	return response.Created(c, sub)
}

// -------------------------------------------------------------
// Exams, Exam Results & Report Cards
// -------------------------------------------------------------
//
// Only PUBLISHED exams scheduled for the student's current class are visible on the portal. An
// exam that is unpublished, of another class or of another school answers 404 "exam not found".

// ListMyExams godoc
// @Summary      List my published exams
// @Description  Lists the PUBLISHED exams scheduled for the authenticated STUDENT's current class, newest first. Always an array.
// @Tags         student-portal
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.PortalExam}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /student/exams [get]
func (h *PortalHTTPHandler) ListMyExams(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID, err := h.resolveOwnStudentID(ctx, schoolID, userID)
	if err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondExams(c, ctx, schoolID, studentID)
}

// ListChildExams godoc
// @Summary      List a child's published exams
// @Description  Guardian lists the PUBLISHED exams scheduled for a linked child's current class, newest first. Always an array.
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse{data=[]domain.PortalExam}
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /parent/children/{studentId}/exams [get]
func (h *PortalHTTPHandler) ListChildExams(c *fiber.Ctx) error {
	schoolID, userID := callerContext(c)
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	studentID := c.Params("studentId")
	if err := h.verifyChildAccess(ctx, schoolID, userID, studentID); err != nil {
		return response.FromError(c, accessErrorStatus(err), err)
	}
	return h.respondExams(c, ctx, schoolID, studentID)
}

func (h *PortalHTTPHandler) respondExams(c *fiber.Ctx, ctx context.Context, schoolID string, studentID string) error {
	classID, status, err := h.studentClassID(ctx, schoolID, studentID)
	if err != nil {
		return response.FromError(c, status, err)
	}
	exams, err := h.portalSvc.ListPublishedExamsForStudent(ctx, schoolID, classID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, exams)
}

// GetMyExamResults godoc
// @Summary      Get my exam results
// @Description  Returns the authenticated STUDENT's own recorded marks for a PUBLISHED exam of their class
// @Tags         student-portal
// @Produce      json
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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
	return h.respondExamResults(c, ctx, schoolID, studentID)
}

// GetChildExamResults godoc
// @Summary      Get a child's exam results
// @Description  Guardian views a linked child's recorded marks for a PUBLISHED exam of the child's class
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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
	return h.respondExamResults(c, ctx, schoolID, studentID)
}

func (h *PortalHTTPHandler) respondExamResults(c *fiber.Ctx, ctx context.Context, schoolID string, studentID string) error {
	examID := c.Params("examId")
	if status, err := h.ensureExamVisible(ctx, schoolID, studentID, examID); err != nil {
		return response.FromError(c, status, err)
	}
	results, err := h.portalSvc.ListStudentExamResults(service.WithRequestID(ctx, c.Get(fiber.HeaderXRequestID)), schoolID, examID, studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, results)
}

// GetMyReportCard godoc
// @Summary      Get my official report card
// @Description  Generates the authenticated STUDENT's own report card (subject breakdown, GPA, class rank) for a PUBLISHED exam of their class
// @Tags         student-portal
// @Produce      json
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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
	return h.respondReportCard(c, ctx, schoolID, studentID)
}

// GetChildReportCard godoc
// @Summary      Get a child's official report card
// @Description  Guardian generates a linked child's report card for a PUBLISHED exam of the child's class
// @Tags         parent-portal
// @Produce      json
// @Param        studentId path string true "Student ID"
// @Param        examId path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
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
	return h.respondReportCard(c, ctx, schoolID, studentID)
}

func (h *PortalHTTPHandler) respondReportCard(c *fiber.Ctx, ctx context.Context, schoolID string, studentID string) error {
	examID := c.Params("examId")
	if status, err := h.ensureExamVisible(ctx, schoolID, studentID, examID); err != nil {
		return response.FromError(c, status, err)
	}
	card, err := h.portalSvc.GetStudentReportCard(service.WithRequestID(ctx, c.Get(fiber.HeaderXRequestID)), schoolID, examID, studentID)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, card)
}
