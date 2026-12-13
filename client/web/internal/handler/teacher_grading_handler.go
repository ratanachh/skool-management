package handler

import (
	"context"
	"log"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

const teacherGradingForm = "teacher-grading"

// TeacherGrading lists homework assignments in the teacher's scope with submission counts.
// @Summary      Teacher homework grading list
// @Description  Lists assignments in the signed-in teacher's scope with submitted, late, and graded counts.
// @Tags         Teacher
// @Produce      text/html
// @Security     BearerAuth
// @Success      200 {string} string "Grading assignments page"
// @Router       /teacher/grading [get]
func (h *PageHandler) TeacherGrading(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	var data teacher.GradingPageData
	assignments, err := h.client.ListTeacherAssignments(ctx, token)
	if err != nil {
		log.Printf("[teacher grading] list assignments: %v", err)
		data.ErrorKey = "teacher.grading.error.loadFailed"
	} else {
		data.Assignments = assignments
	}
	return Render(c, teacher.Grading(lang, data, userName, schoolName))
}

// TeacherAssignmentSubmissions lists submissions for one assignment in the teacher's scope.
// @Summary      Assignment submissions for grading
// @Description  Shows submissions with text, safe external links, and inline grade forms. Returns 404 when outside the teacher's scope.
// @Tags         Teacher
// @Produce      text/html
// @Security     BearerAuth
// @Param        assignmentId path string true "Assignment ID"
// @Success      200 {string} string "Assignment submissions page"
// @Failure      404 {string} string "Assignment not found"
// @Router       /teacher/grading/assignments/{assignmentId} [get]
func (h *PageHandler) TeacherAssignmentSubmissions(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	assignmentID := c.Params("assignmentId")

	asgn, err := h.client.GetTeacherAssignment(ctx, token, assignmentID)
	if err != nil {
		if client.IsNotFound(err) {
			c.Status(fiber.StatusNotFound)
			return Render(c, errorPages.NotFound(lang, schoolName))
		}
		log.Printf("[teacher grading] get assignment %s: %v", assignmentID, err)
		data := teacher.GradingAssignmentData{ErrorKey: "teacher.grading.error.loadFailed"}
		if client.IsForbidden(err) {
			data.ErrorKey = "teacher.grading.error.notYourClass"
		}
		return Render(c, teacher.GradingAssignment(lang, data, userName, schoolName))
	}

	data := teacher.GradingAssignmentData{Assignment: *asgn}
	subs, err := h.client.ListAssignmentSubmissions(ctx, token, assignmentID)
	if err != nil {
		switch {
		case client.IsNotFound(err):
			c.Status(fiber.StatusNotFound)
			return Render(c, errorPages.NotFound(lang, schoolName))
		case client.IsForbidden(err):
			data.ErrorKey = "teacher.grading.error.notYourClass"
		default:
			log.Printf("[teacher grading] list submissions %s: %v", assignmentID, err)
			data.ErrorKey = "teacher.grading.error.loadFailed"
		}
		return Render(c, teacher.GradingAssignment(lang, data, userName, schoolName))
	}

	userKey := userTokenKey(c)
	data.Submissions = make([]teacher.SubmissionView, 0, len(subs))
	for i := range subs {
		view := buildTeacherSubmissionView(&subs[i])
		view.FormToken = formtoken.Issue(userKey, teacherGradingForm, subs[i].ID)
		data.Submissions = append(data.Submissions, view)
	}
	return Render(c, teacher.GradingAssignment(lang, data, userName, schoolName))
}

// TeacherGradeSubmission records or updates a student's homework mark and feedback.
// @Summary      Grade a homework submission
// @Description  Submits marks (0..max) and optional feedback with expected_submitted_at concurrency protection.
// @Tags         Teacher
// @Accept       x-www-form-urlencoded
// @Produce      text/html
// @Security     BearerAuth
// @Param        assignmentId        path     string true  "Assignment ID"
// @Param        submissionId        path     string true  "Submission ID"
// @Param        marks_obtained      formData number true  "Marks obtained"
// @Param        feedback            formData string false "Teacher feedback"
// @Param        expected_submitted_at formData string false "RFC3339Nano submitted_at"
// @Param        form_token          formData string true  "One-time form token"
// @Success      200 {string} string "Updated submission card"
// @Success      303 {string} string "Redirect to assignment submissions"
// @Router       /teacher/grading/assignments/{assignmentId}/submissions/{submissionId}/grade [post]
func (h *PageHandler) TeacherGradeSubmission(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	assignmentID := c.Params("assignmentId")
	submissionID := c.Params("submissionId")
	isHTMX := c.Get("HX-Request") == "true"

	rawMarks := strings.TrimSpace(c.FormValue("marks_obtained"))
	feedback := c.FormValue("feedback")
	expectedRaw := strings.TrimSpace(c.FormValue("expected_submitted_at"))

	maxMarks := 100.0
	if asgn, err := h.client.GetTeacherAssignment(ctx, token, assignmentID); err == nil && asgn.MaxMarks > 0 {
		maxMarks = asgn.MaxMarks
	}

	view := teacher.SubmissionView{
		ID:                  submissionID,
		AssignmentID:        assignmentID,
		ExpectedSubmittedAt: expectedRaw,
		MarksInput:          rawMarks,
		Feedback:            feedback,
		FormOpen:            true,
	}

	if subs, err := h.client.ListAssignmentSubmissions(ctx, token, assignmentID); err == nil {
		for i := range subs {
			if subs[i].ID == submissionID {
				stored := buildTeacherSubmissionView(&subs[i])
				stored.MarksInput = rawMarks
				stored.Feedback = feedback
				stored.FormOpen = true
				view = stored
				break
			}
		}
	}

	marks, parseErr := strconv.ParseFloat(rawMarks, 64)
	switch {
	case !formtoken.Consume(userTokenKey(c), teacherGradingForm, submissionID, c.FormValue("form_token")):
		view.ErrorKey = "teacher.grading.error.expired"
	case parseErr != nil || marks < 0 || marks > maxMarks:
		view.ErrorKey = "teacher.grading.error.invalidMarks"
	default:
		req := domain.GradeSubmissionRequest{
			MarksObtained: marks,
			Feedback:      feedback,
		}
		if expectedRaw != "" {
			if ts, err := time.Parse(time.RFC3339Nano, expectedRaw); err == nil {
				req.ExpectedSubmittedAt = &ts
			}
		}
		updated, err := h.client.GradeSubmission(ctx, token, submissionID, req)
		switch {
		case err == nil:
			if !isHTMX {
				return c.Redirect("/teacher/grading/assignments/"+url.PathEscape(assignmentID), fiber.StatusSeeOther)
			}
			view = buildTeacherSubmissionView(updated)
			view.SavedNotice = true
		case client.IsForbidden(err):
			view.ErrorKey = "teacher.grading.error.notYourClass"
		case client.IsConflict(err):
			view.ErrorKey = "teacher.grading.error.submissionChanged"
		default:
			log.Printf("[teacher grading] grade submission %s: %v", submissionID, err)
			view.ErrorKey = "teacher.grading.error.saveFailed"
		}
	}

	view.FormToken = formtoken.Issue(userTokenKey(c), teacherGradingForm, submissionID)
	if !isHTMX {
		return c.Redirect("/teacher/grading/assignments/"+url.PathEscape(assignmentID), fiber.StatusSeeOther)
	}
	return Render(c, teacher.SubmissionCard(lang, assignmentID, maxMarks, view))
}

func buildTeacherSubmissionView(sub *domain.TeacherSubmission) teacher.SubmissionView {
	name := strings.TrimSpace(sub.StudentName)
	if name == "" {
		name = sub.StudentID
	}
	view := teacher.SubmissionView{
		ID:               sub.ID,
		AssignmentID:     sub.AssignmentID,
		StudentName:      name,
		SubmittedAtLabel: sub.SubmittedAt.Format("2006-01-02 15:04"),
		Status:           sub.Status,
		Text:             sub.SubmissionText,
		FileURL:          sub.SubmissionFileURL,
	}
	if !sub.SubmittedAt.IsZero() {
		view.ExpectedSubmittedAt = sub.SubmittedAt.UTC().Format(time.RFC3339Nano)
	}
	// Non-GRADED submissions never display marks or feedback (AC4).
	if sub.Status == submissionStatusGraded && sub.MarksObtained != nil {
		view.HasGrade = true
		view.MarksLabel = strconv.FormatFloat(*sub.MarksObtained, 'f', -1, 64)
		view.MarksInput = view.MarksLabel
		view.Feedback = sub.Feedback
	}
	return view
}
