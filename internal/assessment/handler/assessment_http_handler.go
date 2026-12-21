package handler

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
)

type AssessmentHTTPHandler struct {
	svc *service.AssessmentService
}

func NewAssessmentHTTPHandler(svc *service.AssessmentService) *AssessmentHTTPHandler {
	return &AssessmentHTTPHandler{svc: svc}
}

func (h *AssessmentHTTPHandler) RegisterRoutes(router fiber.Router) {
	// Coursework and exam administration is staff only. Students and parents read and submit through
	// the portal routes, which verify the student is theirs (see PortalHTTPHandler).
	staff := middleware.RequireRole(rbac.RoleTeacher, rbac.RoleSchoolAdmin)
	// Exam setup writes are SCHOOL_ADMIN only: a teacher adding a schedule for a
	// foreign class or subject would change who may publish. Reads stay staff.
	adminOnly := middleware.RequireRole(rbac.RoleSchoolAdmin)

	// 1. Homework Assignments
	assignments := router.Group("/assignments", staff)
	assignments.Post("", h.CreateAssignment)
	assignments.Get("", h.ListAssignments)
	assignments.Get("/:id", h.GetAssignment)
	assignments.Put("/:id", h.UpdateAssignment)
	assignments.Delete("/:id", h.DeleteAssignment)

	// Submissions & Grading
	assignments.Post("/:id/submissions", h.SubmitAssignment)
	assignments.Get("/:id/submissions", h.ListSubmissions)
	assignments.Put("/submissions/:submissionId/grade", h.GradeSubmission)

	// 2. Exams & Grading Schemes
	exams := router.Group("/exams", staff)
	exams.Post("/grading-scales", adminOnly, h.CreateGradingScale)
	exams.Get("/grading-scales", h.ListGradingScales)
	exams.Get("/grading-scales/:id", h.GetGradingScale)

	exams.Post("", adminOnly, h.CreateExam)
	exams.Get("", h.ListExams)
	exams.Get("/mine", h.ListMyExams)
	exams.Get("/:id", h.GetExam)
	exams.Put("/:id", adminOnly, h.UpdateExam)
	exams.Post("/:id/publish", h.PublishExam)

	exams.Post("/:id/schedules", adminOnly, h.CreateExamSchedule)
	exams.Delete("/:id/schedules/:scheduleId", adminOnly, h.DeleteExamSchedule)
	exams.Get("/:id/schedules", h.ListExamSchedules)

	// 3. Marksheet & Report Cards
	exams.Get("/:id/marksheet", h.GetExamMarksheet)
	exams.Post("/:id/marksheet", h.RecordBatchMarksheet)
	exams.Get("/:id/results", h.ListExamResults)
	exams.Get("/:id/students/:studentId/report-card", h.GenerateStudentReportCard)
	exams.Get("/:id/classes/:classId/report-cards", h.GenerateClassReportCards)
}

// -------------------------------------------------------------
// Homework & Coursework Handlers
// -------------------------------------------------------------

// CreateAssignment godoc
// @Summary      Create homework assignment
// @Description  Publish coursework assignment with due date, instructions, and max marks
// @Description  A subject academic-service has archived is refused with 400 "subject is archived", and one it does not
// @Description  return for the school (unknown or another school's) with 400 "subject not found for this school";
// @Description  nothing is written. 503 when academic-service cannot be asked.
// @Tags         assignments
// @Accept       json
// @Produce      json
// @Param        request body service.CreateAssignmentDTO true "Assignment payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments [post]
func (h *AssessmentHTTPHandler) CreateAssignment(c *fiber.Ctx) error {
	caller := callerOf(c)

	var dto service.CreateAssignmentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	asgn, err := h.svc.CreateAssignment(ctx, caller, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, asgn)
}

// GetAssignment godoc
// @Summary      Get assignment by ID
// @Description  Retrieve assignment details and submission counts (submission_count, submitted_count, late_count, graded_count; only within the caller's school)
// @Tags         assignments
// @Produce      json
// @Param        id path string true "Assignment ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments/{id} [get]
func (h *AssessmentHTTPHandler) GetAssignment(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	asgn, err := h.svc.GetAssignment(service.WithRequestID(ctx, c.Get(fiber.HeaderXRequestID)), caller, id)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, asgn)
}

// ListAssignments godoc
// @Summary      List assignments
// @Description  Filter homework assignments by class, section, subject, or teacher. Each item carries submitted_count, late_count and graded_count, counted only within the caller's school.
// @Tags         assignments
// @Produce      json
// @Param        class_id query string false "Class ID"
// @Param        section_id query string false "Section ID"
// @Param        subject_id query string false "Subject ID"
// @Param        teacher_id query string false "Teacher ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments [get]
func (h *AssessmentHTTPHandler) ListAssignments(c *fiber.Ctx) error {
	caller := callerOf(c)
	classID := c.Query("class_id")
	sectionID := c.Query("section_id")
	subjectID := c.Query("subject_id")
	teacherID := c.Query("teacher_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListAssignments(service.WithRequestID(ctx, c.Get(fiber.HeaderXRequestID)), caller, classID, sectionID, subjectID, teacherID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, list)
}

// UpdateAssignment godoc
// @Summary      Update assignment
// @Description  Modify coursework instructions, due date, or status
// @Tags         assignments
// @Accept       json
// @Produce      json
// @Param        id path string true "Assignment ID"
// @Param        request body service.UpdateAssignmentDTO true "Update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments/{id} [put]
func (h *AssessmentHTTPHandler) UpdateAssignment(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")
	var dto service.UpdateAssignmentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	asgn, err := h.svc.UpdateAssignment(ctx, caller, id, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, asgn)
}

// DeleteAssignment godoc
// @Summary      Delete assignment
// @Description  Remove assignment and associated student submissions
// @Tags         assignments
// @Produce      json
// @Param        id path string true "Assignment ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments/{id} [delete]
func (h *AssessmentHTTPHandler) DeleteAssignment(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	if err := h.svc.DeleteAssignment(ctx, caller, id); err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusNotFound), err)
	}
	return response.Success(c, fiber.Map{"message": "Assignment deleted successfully"})
}

// SubmitAssignment godoc
// @Summary      Submit student homework
// @Description  Upload coursework solution or answer text for grading. Resubmitting replaces the earlier work until it is GRADED; a GRADED submission answers 409 and is left unchanged.
// @Tags         assignments
// @Accept       json
// @Produce      json
// @Param        id path string true "Assignment ID"
// @Param        request body service.SubmitAssignmentDTO true "Submission payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments/{id}/submissions [post]
func (h *AssessmentHTTPHandler) SubmitAssignment(c *fiber.Ctx) error {
	caller := callerOf(c)
	assignmentID := c.Params("id")
	var dto service.SubmitAssignmentDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	sub, err := h.svc.SubmitAssignment(ctx, caller, assignmentID, dto)
	if err != nil {
		if errors.Is(err, domain.ErrSubmissionAlreadyGraded) {
			return response.FromError(c, fiber.StatusConflict, domain.ErrSubmissionAlreadyGraded)
		}
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, sub.GradeView())
}

// ListSubmissions godoc
// @Summary      List submissions for assignment
// @Description  Review submitted student work and grades. marks_obtained, feedback, graded_by and graded_at are present only on a GRADED submission; a SUBMITTED or LATE one has no such keys.
// @Tags         assignments
// @Produce      json
// @Param        id path string true "Assignment ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments/{id}/submissions [get]
func (h *AssessmentHTTPHandler) ListSubmissions(c *fiber.Ctx) error {
	caller := callerOf(c)
	assignmentID := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListSubmissions(ctx, caller, assignmentID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, staffSubmissionViews(list))
}

// staffSubmissionViews returns the staff view of each submission: marks, feedback and graded_at
// only on a GRADED submission.
func staffSubmissionViews(list []*domain.AssignmentSubmission) []*domain.AssignmentSubmission {
	views := make([]*domain.AssignmentSubmission, 0, len(list))
	for _, sub := range list {
		views = append(views, sub.GradeView())
	}
	return views
}

// GradeSubmission godoc
// @Summary      Grade student submission
// @Description  Assign marks and written teacher feedback. Re-grading a GRADED submission is allowed. When expected_submitted_at is given and differs from the stored submitted_at (the student resubmitted meanwhile), it answers 409 "this submission changed while you were grading" and nothing is written. Marks outside 0..max_marks answer 400; an unknown submission or another school's answers 404.
// @Tags         assignments
// @Accept       json
// @Produce      json
// @Param        submissionId path string true "Submission ID"
// @Param        request body service.GradeSubmissionDTO true "Grading payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /assignments/submissions/{submissionId}/grade [put]
func (h *AssessmentHTTPHandler) GradeSubmission(c *fiber.Ctx) error {
	caller := callerOf(c)
	submissionID := c.Params("submissionId")
	var dto service.GradeSubmissionDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	sub, err := h.svc.GradeSubmission(ctx, caller, submissionID, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, sub.GradeView())
}

// -------------------------------------------------------------
// Grading Scales Handlers
// -------------------------------------------------------------

// CreateGradingScale godoc
// @Summary      Create grading scale
// @Description  Define customizable grading system (GPA 4.0, Letter Grades A+/A/B/C/F)
// @Tags         exams
// @Accept       json
// @Produce      json
// @Param        request body service.CreateGradingScaleDTO true "Grading scale payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin"
// @Router       /exams/grading-scales [post]
func (h *AssessmentHTTPHandler) CreateGradingScale(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateGradingScaleDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	scale, err := h.svc.CreateGradingScale(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, fiber.StatusBadRequest, err)
	}
	return response.Created(c, scale)
}

// ListGradingScales godoc
// @Summary      List grading scales
// @Tags         exams
// @Produce      json
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /exams/grading-scales [get]
func (h *AssessmentHTTPHandler) ListGradingScales(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListGradingScales(ctx, schoolID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// GetGradingScale godoc
// @Summary      Get grading scale by ID
// @Tags         exams
// @Produce      json
// @Param        id path string true "Grading scale ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /exams/grading-scales/{id} [get]
func (h *AssessmentHTTPHandler) GetGradingScale(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	scale, err := h.svc.GetGradingScale(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, scale)
}

// -------------------------------------------------------------
// Exams & Exam Schedules Handlers
// -------------------------------------------------------------

// CreateExam godoc
// @Summary      Create examination term
// @Description  Schedule Mid-Term, Final, Quiz, or Unit Test evaluation. With a term_id, start_date and end_date must lie
// @Description  within the term's dates (both ends inclusive), asked of academic-service on every call: outside answers 400
// @Description  "exam dates must lie within the term", a term that is unknown or of another school 400 "term not found for
// @Description  this school", and a failed lookup 503 (fail closed). Nothing is written on a refusal.
// @Tags         exams
// @Accept       json
// @Produce      json
// @Param        request body service.CreateExamDTO true "Exam payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin"
// @Failure      503 {object} response.APIResponse "The term's dates cannot be checked right now"
// @Router       /exams [post]
func (h *AssessmentHTTPHandler) CreateExam(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	var dto service.CreateExamDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	exam, err := h.svc.CreateExam(ctx, schoolID, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, exam)
}

// GetExam godoc
// @Summary      Get exam by ID
// @Description  The exam carries outside_term: true when a later edit of its term left start_date or end_date outside the
// @Description  term's dates. The flag is left out when the exam is inside, has no term, or the term lookup failed; the read never fails for it.
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /exams/{id} [get]
func (h *AssessmentHTTPHandler) GetExam(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	exam, err := h.svc.GetExam(ctx, schoolID, id)
	if err != nil {
		return response.FromError(c, fiber.StatusNotFound, err)
	}
	return response.Success(c, exam)
}

// ListExams godoc
// @Summary      List exams
// @Description  Each exam carries outside_term: true when a later edit of its term left start_date or end_date outside the
// @Description  term's dates. The flag is left out when the exam is inside, has no term, or the term lookup failed; the read never fails for it.
// @Tags         exams
// @Produce      json
// @Param        academic_year_id query string false "Academic Year ID"
// @Param        term_id query string false "Term ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /exams [get]
func (h *AssessmentHTTPHandler) ListExams(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	academicYearID := c.Query("academic_year_id")
	termID := c.Query("term_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListExams(ctx, schoolID, academicYearID, termID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// UpdateExam godoc
// @Summary      Update exam details
// @Description  Updates the name, type, academic year, term, dates and grading scale of the school's exam; empty fields are kept and status is ignored. Another school's exam or an unknown id answers 404 with the same body. A grading_scale_id that is not one of the school's scales answers 400 "grading scale not found".
// @Description  When the edit changes the term or a date, start_date and end_date must lie within the term's dates: outside answers 400 "exam dates must lie within the term", an unknown or other-school term 400 "term not found for this school", and a failed term lookup 503 (fail closed). Nothing is written on a refusal.
// @Tags         exams
// @Accept       json
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        request body service.CreateExamDTO true "Update payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "Exam not found or of another school"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin"
// @Failure      503 {object} response.APIResponse "The term's dates cannot be checked right now"
// @Router       /exams/{id} [put]
func (h *AssessmentHTTPHandler) UpdateExam(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	id := c.Params("id")

	var dto service.CreateExamDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid update payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	updated, err := h.svc.UpdateExam(ctx, schoolID, id, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, updated)
}

// PublishExam godoc
// @Summary      Publish exam results
// @Description  Sets an exam to PUBLISHED and emits assessment.exam.published.v1. SCHOOL_ADMIN may publish any exam with schedules; TEACHER may publish only when every schedule is in their whole-class G1 scope.
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse "Exam has no schedules"
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not allowed to publish"
// @Failure      404 {object} response.APIResponse "Exam not found"
// @Failure      409 {object} response.APIResponse "Exam already published"
// @Failure      503 {object} response.APIResponse "Teacher permissions unavailable"
// @Failure      500 {object} response.APIResponse
// @Router       /exams/{id}/publish [post]
func (h *AssessmentHTTPHandler) PublishExam(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	exam, err := h.svc.PublishExam(ctx, caller, id)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, exam)
}

// ListMyExams godoc
// @Summary      List exams in caller's teaching scope
// @Description  Lists exams with at least one schedule in the caller's G1 scope, each with their visible schedules, section IDs, and can_publish flag.
// @Description  An exam carries outside_term: true when a later edit of its term left its dates outside the term; the flag is left out when the term lookup failed.
// @Tags         exams
// @Produce      json
// @Param        status query string false "Exam status filter"
// @Param        academic_year_id query string false "Academic Year ID filter"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse "Teacher permissions unavailable"
// @Failure      500 {object} response.APIResponse
// @Router       /exams/mine [get]
func (h *AssessmentHTTPHandler) ListMyExams(c *fiber.Ctx) error {
	caller := callerOf(c)
	status := c.Query("status")
	academicYearID := c.Query("academic_year_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListMyExams(service.WithRequestID(ctx, c.Get(fiber.HeaderXRequestID)), caller, status, academicYearID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, list)
}

// GetExamMarksheet godoc
// @Summary      Get exam marksheet
// @Description  Returns visible schedules, selected schedule pupils with saved marks (null when not entered), entered/total counts, and can_publish with publish_blocked_reason.
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        schedule_id query string false "Schedule ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "Exam or schedule not found or not in scope"
// @Failure      503 {object} response.APIResponse "Teacher permissions or student directory unavailable"
// @Failure      500 {object} response.APIResponse
// @Router       /exams/{id}/marksheet [get]
func (h *AssessmentHTTPHandler) GetExamMarksheet(c *fiber.Ctx) error {
	caller := callerOf(c)
	id := c.Params("id")
	scheduleID := c.Query("schedule_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	view, err := h.svc.GetExamMarksheet(service.WithRequestID(ctx, c.Get(fiber.HeaderXRequestID)), caller, id, scheduleID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, view)
}

// CreateExamSchedule godoc
// @Summary      Schedule exam paper for class and subject
// @Description  Adds a (class, subject) paper to the school's exam. Another school's exam or an unknown id answers 404 with the same body and nothing is stored.
// @Description  A subject academic-service has archived is refused with 400 "subject is archived", and one it does not
// @Description  return for the school (unknown or another school's) with 400 "subject not found for this school";
// @Description  nothing is written. 503 when academic-service cannot be asked.
// @Tags         exams
// @Accept       json
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        request body service.CreateExamScheduleDTO true "Schedule payload"
// @Security     BearerAuth
// @Success      201 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse "Exam not found or of another school"
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin"
// @Failure      503 {object} response.APIResponse "The subject cannot be checked"
// @Router       /exams/{id}/schedules [post]
func (h *AssessmentHTTPHandler) CreateExamSchedule(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	examID := c.Params("id")
	var dto service.CreateExamScheduleDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	sched, err := h.svc.CreateExamSchedule(ctx, schoolID, examID, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Created(c, sched)
}

// DeleteExamSchedule godoc
// @Summary      Remove a subject from an exam
// @Description  Removes one (class, subject) paper from the school's exam. Another school's exam or schedule and unknown ids answer 404 with the same body and nothing is removed. A paper that already has marks answers 409 and is kept.
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        scheduleId path string true "Exam schedule ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse "Not a school admin"
// @Failure      404 {object} response.APIResponse "Exam or schedule not found or of another school"
// @Failure      409 {object} response.APIResponse "Marks already entered for this paper"
// @Failure      500 {object} response.APIResponse
// @Router       /exams/{id}/schedules/{scheduleId} [delete]
func (h *AssessmentHTTPHandler) DeleteExamSchedule(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	examID := c.Params("id")
	scheduleID := c.Params("scheduleId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	err := h.svc.DeleteExamSchedule(ctx, schoolID, examID, scheduleID)
	switch {
	case err == nil:
		return response.Success(c, fiber.Map{"id": scheduleID})
	case errors.Is(err, domain.ErrExamNotFound), errors.Is(err, domain.ErrExamScheduleNotFound):
		// One body for both, so the answer does not tell which id was wrong or foreign.
		return response.FromError(c, fiber.StatusNotFound, domain.ErrExamScheduleNotFound)
	case errors.Is(err, domain.ErrExamScheduleHasMarks):
		return response.FromError(c, fiber.StatusConflict, domain.ErrExamScheduleHasMarks)
	case errors.Is(err, domain.ErrExamPublished):
		return response.FromError(c, fiber.StatusConflict, domain.ErrExamPublished)
	default:
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
}

// ListExamSchedules godoc
// @Summary      List scheduled papers for exam
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        class_id query string false "Class ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Router       /exams/{id}/schedules [get]
func (h *AssessmentHTTPHandler) ListExamSchedules(c *fiber.Ctx) error {
	schoolID := middleware.TenantID(c)
	examID := c.Params("id")
	classID := c.Query("class_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	list, err := h.svc.ListExamSchedules(ctx, schoolID, examID, classID)
	if err != nil {
		return response.FromError(c, fiber.StatusInternalServerError, err)
	}
	return response.Success(c, list)
}

// -------------------------------------------------------------
// Marksheet & Report Cards Handlers
// -------------------------------------------------------------

// RecordBatchMarksheet godoc
// @Summary      Batch mark entry for exam paper
// @Description  Rapid spreadsheet-like scores input for all students in a section with automatic grade and GPA calculation
// @Description  A subject academic-service has archived is refused with 400 "subject is archived", and one it does not
// @Description  return for the school (unknown or another school's) with 400 "subject not found for this school";
// @Description  nothing is written. 503 when academic-service cannot be asked.
// @Tags         exams
// @Accept       json
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        request body service.BatchMarksheetEntryDTO true "Marksheet payload"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      400 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      409 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      403 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /exams/{id}/marksheet [post]
func (h *AssessmentHTTPHandler) RecordBatchMarksheet(c *fiber.Ctx) error {
	caller := callerOf(c)
	examID := c.Params("id")
	var dto service.BatchMarksheetEntryDTO
	if err := c.BodyParser(&dto); err != nil {
		return response.Error(c, fiber.StatusBadRequest, "Invalid request payload")
	}

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	count, err := h.svc.RecordBatchMarksheet(ctx, caller, examID, dto)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusBadRequest), err)
	}
	return response.Success(c, fiber.Map{
		"recorded_count": count,
		"status":         "MARKSHEET_COMMITTED",
	})
}

// ListExamResults godoc
// @Summary      Query exam results and marksheet
// @Description  A SCHOOL_ADMIN reads every result. A TEACHER reads only the results of subjects they teach, for the
// @Description  pupils of the sections they teach them in; an exam with no subject they teach is 404. Another school's
// @Description  exam is 404. 503 when the teacher's scope cannot be checked.
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        schedule_id query string false "Exam Schedule ID"
// @Param        student_id query string false "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /exams/{id}/results [get]
func (h *AssessmentHTTPHandler) ListExamResults(c *fiber.Ctx) error {
	examID := c.Params("id")
	scheduleID := c.Query("schedule_id")
	studentID := c.Query("student_id")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	results, err := h.svc.ListExamResults(ctx, callerOf(c), examID, scheduleID, studentID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, results)
}

// GenerateStudentReportCard godoc
// @Summary      Generate student term report card
// @Description  Compile student's results across all subjects, overall GPA, letter grade, and attendance percentage.
// @Description  A TEACHER's card holds only the subjects they teach the pupil, and the attendance they may read; no
// @Description  readable marks, an exam with no subject they teach, or another school's exam is 404. 503 when the
// @Description  teacher's scope cannot be checked.
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        studentId path string true "Student ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /exams/{id}/students/{studentId}/report-card [get]
func (h *AssessmentHTTPHandler) GenerateStudentReportCard(c *fiber.Ctx) error {
	examID := c.Params("id")
	studentID := c.Params("studentId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	reportCard, err := h.svc.GenerateStudentReportCard(ctx, callerOf(c), examID, studentID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, reportCard)
}

// GenerateClassReportCards godoc
// @Summary      Generate report cards for entire class
// @Description  Calculate marks, grades, and class rank across all students in a grade class.
// @Description  A TEACHER's cards hold only the subjects they teach, for the pupils of the sections they teach them in;
// @Description  a class or exam with no subject they teach, or another school's exam, is 404. 503 when the teacher's
// @Description  scope cannot be checked.
// @Tags         exams
// @Produce      json
// @Param        id path string true "Exam ID"
// @Param        classId path string true "Class ID"
// @Security     BearerAuth
// @Success      200 {object} response.APIResponse
// @Failure      401 {object} response.APIResponse
// @Failure      404 {object} response.APIResponse
// @Failure      500 {object} response.APIResponse
// @Failure      503 {object} response.APIResponse
// @Router       /exams/{id}/classes/{classId}/report-cards [get]
func (h *AssessmentHTTPHandler) GenerateClassReportCards(c *fiber.Ctx) error {
	examID := c.Params("id")
	classID := c.Params("classId")

	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	cards, err := h.svc.GenerateClassReportCards(ctx, callerOf(c), examID, classID)
	if err != nil {
		return response.FromError(c, statusFor(err, fiber.StatusInternalServerError), err)
	}
	return response.Success(c, cards)
}
