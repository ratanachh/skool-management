package handler

import (
	"context"
	"log"
	"math"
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

// gradeResultSaved is the result code a no-JS grade post carries back when the save worked.
const gradeResultSaved = "saved"

// gradeResultErrorKeys maps the result codes a no-JS grade post may carry in its redirect
// to their message keys. Only these codes are read back, so the query cannot inject text.
var gradeResultErrorKeys = map[string]string{
	"expired":           "teacher.grading.error.expired",
	"invalidMarks":      "teacher.grading.error.invalidMarks",
	"invalidExpected":   "teacher.grading.error.expired",
	"notYourClass":      "teacher.grading.error.notYourClass",
	"submissionChanged": "teacher.grading.error.submissionChanged",
	"saveFailed":        "teacher.grading.error.saveFailed",
}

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
	resultSubmission := c.Query("submission")
	result := c.Query("result")
	data.Submissions = make([]teacher.SubmissionView, 0, len(subs))
	for i := range subs {
		view := buildTeacherSubmissionView(&subs[i])
		view.FormToken = formtoken.Issue(userKey, teacherGradingForm, subs[i].ID)
		if resultSubmission != "" && resultSubmission == subs[i].ID {
			applyGradeResult(&view, result)
		}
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
	var expectedAt *time.Time
	expectedErr := false
	if expectedRaw != "" {
		ts, err := time.Parse(time.RFC3339Nano, expectedRaw)
		if err != nil {
			expectedErr = true
		} else {
			expectedAt = &ts
		}
	}
	result := ""
	switch {
	case !formtoken.Consume(userTokenKey(c), teacherGradingForm, submissionID, c.FormValue("form_token")):
		result = "expired"
	case parseErr != nil || math.IsNaN(marks) || math.IsInf(marks, 0) || marks < 0 || marks > maxMarks:
		result = "invalidMarks"
	case expectedErr:
		// Without a valid expected_submitted_at the save would skip the changed-submission
		// guard, so refuse it and ask the teacher to reload.
		result = "invalidExpected"
	default:
		req := domain.GradeSubmissionRequest{
			MarksObtained:       marks,
			Feedback:            feedback,
			ExpectedSubmittedAt: expectedAt,
		}
		updated, err := h.client.GradeSubmission(ctx, token, submissionID, req)
		switch {
		case err == nil:
			if !isHTMX {
				return redirectGradeResult(c, assignmentID, submissionID, gradeResultSaved)
			}
			// The grade response carries no student name; keep the one the list gave.
			listedName := view.StudentName
			view = buildTeacherSubmissionView(updated)
			if strings.TrimSpace(updated.StudentName) == "" && listedName != "" {
				view.StudentName = listedName
			}
			view.SavedNotice = true
		case client.IsForbidden(err):
			result = "notYourClass"
		case client.IsConflict(err):
			result = "submissionChanged"
		default:
			log.Printf("[teacher grading] grade submission %s: %v", submissionID, err)
			result = "saveFailed"
		}
	}

	if !isHTMX {
		return redirectGradeResult(c, assignmentID, submissionID, result)
	}
	// Errors answer 200: htmx swaps only 2xx responses, and the card carries the message.
	if result != "" {
		view.ErrorKey = gradeResultErrorKeys[result]
	}
	view.FormToken = formtoken.Issue(userTokenKey(c), teacherGradingForm, submissionID)
	return Render(c, teacher.SubmissionCard(lang, assignmentID, maxMarks, view))
}

// redirectGradeResult sends a no-JS grade post back to the submissions page with the
// outcome in the query, so the page can show it on the submission's card.
func redirectGradeResult(c *fiber.Ctx, assignmentID string, submissionID string, result string) error {
	q := url.Values{}
	q.Set("submission", submissionID)
	q.Set("result", result)
	target := "/teacher/grading/assignments/" + url.PathEscape(assignmentID) + "?" + q.Encode()
	return c.Redirect(target, fiber.StatusSeeOther)
}

// applyGradeResult shows a no-JS grade post's outcome on its card. Unknown codes are ignored.
func applyGradeResult(view *teacher.SubmissionView, result string) {
	if result == gradeResultSaved {
		view.SavedNotice = true
		return
	}
	if key, ok := gradeResultErrorKeys[result]; ok {
		view.ErrorKey = key
		view.FormOpen = true
	}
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
