package handler

import (
	"context"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/formtoken"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

// studentHomeworkForm names the hand-in form's one-time tokens.
const studentHomeworkForm = "student-homework"

// StudentSubmitHomework hands in the signed-in student's work, as text and/or one https link.
// @Summary      Hand in homework
// @Description  Posts the student's text and/or https link to /student/homework/{assignmentId}/submissions and re-renders the "Your submission" card. A conflict with graded work shows the read-only graded view; a homework the backend no longer accepts work for shows the closed message, whatever the reason.
// @Tags         Student
// @Accept       x-www-form-urlencoded
// @Produce      text/html
// @Security     BearerAuth
// @Param        assignmentId  path      string  true   "Assignment ID"
// @Param        text          formData  string  false  "Answer"
// @Param        link          formData  string  false  "https link"
// @Param        form_token    formData  string  true   "One-time form token"
// @Success      200 {string} string "Submission card, or the page without htmx"
// @Success      303 {string} string "Redirect to the homework"
// @Failure      404 {string} string "Role not allowed"
// @Router       /student/assignments/{assignmentId}/submission [post]
func (h *PageHandler) StudentSubmitHomework(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	page, token := h.studentAssignmentsPage(c)
	id := c.Params("assignmentId")
	data := student.AssignmentDetailData{
		RetryHref: "/student/assignments/" + url.PathEscape(id),
		CanSubmit: true,
		Form: student.HomeworkForm{
			Text: c.FormValue("text"),
			Link: strings.TrimSpace(c.FormValue("link")),
			Open: true,
		},
	}
	isHTMX := c.Get("HX-Request") == "true"

	switch {
	case !formtoken.Consume(userTokenKey(c), studentHomeworkForm, id, c.FormValue("form_token")):
		data.Form.ErrorKey = "student.assignments.submit.expired"
		h.readSubmission(ctx, token, id, &data)
	case strings.TrimSpace(data.Form.Text) == "" && data.Form.Link == "":
		data.Form.ContentErrorKey = "student.assignments.submit.needContent"
		h.readSubmission(ctx, token, id, &data)
	case data.Form.Link != "" && !domain.IsSafeSubmissionLink(data.Form.Link):
		data.Form.LinkErrorKey = "student.assignments.submit.linkHttps"
		h.readSubmission(ctx, token, id, &data)
	default:
		sub, err := h.client.SubmitMyHomework(ctx, token, id, domain.SubmitHomeworkRequest{
			SubmissionText: data.Form.Text, SubmissionFileURL: data.Form.Link,
		})
		switch {
		case err == nil:
			if !isHTMX {
				return c.Redirect(data.RetryHref, fiber.StatusSeeOther)
			}
			data.Submission = buildSubmissionView(sub)
			data.CanSubmit = sub.Status != submissionStatusGraded
			data.Form = homeworkForm(sub)
			data.Done = true
		case client.IsNotFound(err):
			// Every refusal reads the same here, so the answer does not tell a closed homework from
			// one of another class, section or school.
			h.readSubmission(ctx, token, id, &data)
			data.CanSubmit = false
			data.NoticeKey = "student.assignments.submit.closed"
		case client.IsConflict(err):
			// The backend answers 409 both for graded and for just-closed homework: the stored
			// submission says which one it was.
			graded := h.readSubmission(ctx, token, id, &data)
			switch {
			case graded:
				data.NoticeKey = "student.assignments.submit.alreadyGraded"
			case !data.SubmissionFailed:
				data.NoticeKey = "student.assignments.submit.closed"
			}
			data.CanSubmit = data.SubmissionFailed
			if data.SubmissionFailed {
				data.Form.ErrorKey = "common.error.generic"
			}
		default:
			log.Printf("[student assignments] submit homework %s: %v", id, err)
			data.Form.ErrorKey = "common.error.generic"
			h.readSubmission(ctx, token, id, &data)
		}
	}

	if data.CanSubmit {
		// The form is enough when the stored work could not be read; the typed work must stay on the page.
		data.SubmissionFailed = false
	}
	prepareHomeworkForm(c, &data, id)
	if isHTMX {
		return Render(c, student.SubmissionCardUpdate(page.Lang, data))
	}
	if items, err := h.client.ListMyHomework(ctx, token); err != nil {
		log.Printf("[student assignments] list homework for %s: %v", id, err)
	} else if item := findHomework(items, id); item != nil {
		data.Assignment = buildAssignmentDetail(item.Assignment, item.Submission, false, time.Now())
	}
	return Render(c, student.AssignmentView(page, data))
}

// readSubmission loads the student's stored work into data and reports whether it is graded. Graded
// work takes the form away.
func (h *PageHandler) readSubmission(ctx context.Context, token string, id string, data *student.AssignmentDetailData) bool {
	sub, err := h.client.GetMySubmission(ctx, token, id)
	switch {
	case err == nil:
		data.Submission = buildSubmissionView(sub)
		if sub.Status == submissionStatusGraded {
			data.CanSubmit = false
			return true
		}
	case client.IsNotFound(err):
		data.SubmissionMissing = true
	default:
		log.Printf("[student assignments] get submission %s: %v", id, err)
		data.SubmissionFailed = true
	}
	return false
}

// homeworkForm prefills the form with the stored work.
func homeworkForm(sub *domain.PortalSubmission) student.HomeworkForm {
	return student.HomeworkForm{Text: sub.SubmissionText, Link: sub.SubmissionFileURL}
}

// prepareHomeworkForm gives a form that will be shown its action and a fresh one-time token.
func prepareHomeworkForm(c *fiber.Ctx, data *student.AssignmentDetailData, id string) {
	if !data.CanSubmit {
		return
	}
	data.Form.Action = "/student/assignments/" + url.PathEscape(id) + "/submission"
	data.Form.Token = formtoken.Issue(userTokenKey(c), studentHomeworkForm, id)
}
