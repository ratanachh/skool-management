package handler

import (
	"context"
	"log"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

// Submission statuses returned by the assessment service.
const (
	submissionStatusSubmitted = "SUBMITTED"
	submissionStatusLate      = "LATE"
	submissionStatusGraded    = "GRADED"
)

const (
	assignmentDateLayout     = "2006-01-02"
	assignmentDateTimeLayout = "2006-01-02 15:04"
)

// StudentAssignments lists the signed-in student's homework with its submission status.
// @Summary      Student assignments
// @Description  Lists the student's homework (title, subject, due date, status) from /student/homework; overdue items not yet submitted are marked. Read only.
// @Tags         Student
// @Produce      text/html
// @Security     BearerAuth
// @Param        filter  query  string  false  "Filter tab: all, todo or done"
// @Success      200 {string} string "Rendered assignments HTML"
// @Failure      404 {string} string "Role not allowed"
// @Router       /student/assignments [get]
func (h *PageHandler) StudentAssignments(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	page, token := h.studentAssignmentsPage(c)
	data := student.AssignmentsListData{Filter: assignmentFilter(c.Query("filter"))}

	items, err := h.client.ListMyHomework(ctx, token)
	if err != nil {
		log.Printf("[student assignments] list homework: %v", err)
		data.LoadError = true
		return Render(c, student.Assignments(page, data))
	}

	cards := buildAssignmentCards(items, time.Now())
	data.Total = len(cards)
	data.Items = filterAssignmentCards(cards, data.Filter)
	return Render(c, student.Assignments(page, data))
}

// StudentAssignmentDetail shows one homework item and the student's own submission.
// @Summary      Student assignment detail
// @Description  Shows one homework item and the student's submission and marks from /student/homework/{assignmentId}/submission; a 404 submission shows "Not submitted yet". Shows the hand-in form until the work is graded.
// @Tags         Student
// @Produce      text/html
// @Security     BearerAuth
// @Param        assignmentId  path  string  true  "Assignment ID"
// @Success      200 {string} string "Rendered assignment HTML"
// @Failure      404 {string} string "Assignment not assigned to the student, or role not allowed"
// @Router       /student/assignments/{assignmentId} [get]
func (h *PageHandler) StudentAssignmentDetail(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	page, token := h.studentAssignmentsPage(c)
	id := c.Params("assignmentId")
	data := student.AssignmentDetailData{RetryHref: "/student/assignments/" + url.PathEscape(id)}

	// There is no single-assignment endpoint: the item comes from the student's own list, so
	// the gateway (not the web client) decides which homework the student may see.
	items, err := h.client.ListMyHomework(ctx, token)
	if err != nil {
		log.Printf("[student assignments] list homework for %s: %v", id, err)
		data.LoadError = true
		return Render(c, student.AssignmentView(page, data))
	}
	item := findHomework(items, id)
	if item == nil {
		c.Status(fiber.StatusNotFound)
		return Render(c, errorPages.NotFound(page.Lang, page.SchoolName))
	}

	sub, err := h.client.GetMySubmission(ctx, token, id)
	switch {
	case err == nil:
		data.Submission = buildSubmissionView(sub)
		data.CanSubmit = sub.Status != submissionStatusGraded
		data.Form = homeworkForm(sub)
	case client.IsNotFound(err):
		data.SubmissionMissing = true
		data.CanSubmit = true
		sub = nil
	default:
		log.Printf("[student assignments] get submission %s: %v", id, err)
		data.SubmissionFailed = true
		sub = nil
	}

	prepareHomeworkForm(c, &data, id)
	data.Assignment = buildAssignmentDetail(item.Assignment, sub, data.SubmissionFailed, time.Now())
	return Render(c, student.AssignmentView(page, data))
}

func (h *PageHandler) studentAssignmentsPage(c *fiber.Ctx) (student.AssignmentsPage, string) {
	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	return student.AssignmentsPage{Lang: lang, UserName: userName, SchoolName: schoolName}, token
}

// assignmentFilter normalises the ?filter= query to one of the three tabs.
func assignmentFilter(raw string) string {
	switch raw {
	case student.AssignmentFilterTodo, student.AssignmentFilterDone:
		return raw
	default:
		return student.AssignmentFilterAll
	}
}

func findHomework(items []domain.PortalHomeworkItem, id string) *domain.PortalHomeworkItem {
	for i := range items {
		if items[i].Assignment != nil && items[i].Assignment.ID == id {
			return &items[i]
		}
	}
	return nil
}

// assignmentCardEntry keeps the due time next to a card so the list can be sorted.
type assignmentCardEntry struct {
	card student.AssignmentCard
	due  time.Time
	done bool
}

// buildAssignmentCards turns the portal homework into list rows, soonest due first.
func buildAssignmentCards(items []domain.PortalHomeworkItem, now time.Time) []assignmentCardEntry {
	entries := make([]assignmentCardEntry, 0, len(items))
	for _, item := range items {
		a := item.Assignment
		if a == nil || a.ID == "" {
			continue
		}
		key, tone := homeworkStatus(item.Submission)
		entries = append(entries, assignmentCardEntry{
			card: student.AssignmentCard{
				ID:         a.ID,
				Title:      a.Title,
				Subject:    a.SubjectName,
				SubjectKm:  a.SubjectNameKm,
				DueDate:    formatAssignmentDate(a.DueDate),
				StatusKey:  key,
				StatusTone: tone,
				Overdue:    item.Submission == nil && isOverdue(a.DueDate, now),
				Href:       "/student/assignments/" + url.PathEscape(a.ID),
			},
			due:  a.DueDate,
			done: item.Submission != nil,
		})
	}
	sort.SliceStable(entries, func(i int, j int) bool { return entries[i].due.Before(entries[j].due) })
	return entries
}

func filterAssignmentCards(entries []assignmentCardEntry, filter string) []student.AssignmentCard {
	cards := make([]student.AssignmentCard, 0, len(entries))
	for _, e := range entries {
		if (filter == student.AssignmentFilterTodo && e.done) || (filter == student.AssignmentFilterDone && !e.done) {
			continue
		}
		cards = append(cards, e.card)
	}
	return cards
}

// homeworkStatus maps a submission (nil = none) to an i18n key and badge tone.
func homeworkStatus(sub *domain.PortalSubmission) (string, string) {
	if sub == nil {
		return "student.assignments.status.notSubmitted", "neutral"
	}
	return submissionStatus(sub.Status)
}

func submissionStatus(status string) (string, string) {
	switch status {
	case submissionStatusGraded:
		return "student.assignments.status.graded", "success"
	case submissionStatusLate:
		return "student.assignments.status.late", "warning"
	default:
		return "student.assignments.status.submitted", "info"
	}
}

// isOverdue reports whether the due date has passed. A date-only due (midnight) stays due for
// the whole of that day.
func isOverdue(due time.Time, now time.Time) bool {
	if due.IsZero() {
		return false
	}
	h, m, s := due.Clock()
	if h == 0 && m == 0 && s == 0 && due.Nanosecond() == 0 {
		due = due.Add(24 * time.Hour)
	}
	return now.After(due)
}

func formatAssignmentDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(assignmentDateLayout)
}

func buildAssignmentDetail(a *domain.PortalAssignment, sub *domain.PortalSubmission, submissionFailed bool, now time.Time) *student.AssignmentDetail {
	detail := &student.AssignmentDetail{
		Title:        a.Title,
		Subject:      a.SubjectName,
		SubjectKm:    a.SubjectNameKm,
		DueDate:      formatAssignmentDate(a.DueDate),
		Instructions: a.Description,
	}
	if submissionFailed {
		// The status is unknown when the submission could not be read; show only the error block.
		return detail
	}
	detail.StatusKey, detail.StatusTone = homeworkStatus(sub)
	detail.Overdue = sub == nil && isOverdue(a.DueDate, now)
	return detail
}

func buildSubmissionView(sub *domain.PortalSubmission) *student.SubmissionView {
	key, tone := submissionStatus(sub.Status)
	view := &student.SubmissionView{
		StatusKey:  key,
		StatusTone: tone,
	}
	if !sub.SubmittedAt.IsZero() {
		view.SubmittedAt = sub.SubmittedAt.Format(assignmentDateTimeLayout)
	}
	view.Text = sub.SubmissionText
	view.LinkText = sub.SubmissionFileURL
	if domain.IsSafeSubmissionLink(sub.SubmissionFileURL) {
		view.LinkHref = sub.SubmissionFileURL
		view.LinkText = domain.SubmissionLinkLabel(sub.SubmissionFileURL)
	}
	// A mark and feedback belong to the graded work only. A row that is not GRADED may still carry
	// an older grade, so it is never shown next to work the teacher has not graded.
	if sub.Status != submissionStatusGraded {
		return view
	}
	view.Feedback = sub.Feedback
	if sub.MarksObtained != nil {
		view.Marks = formatMark(*sub.MarksObtained)
		if sub.MaxMarks > 0 {
			view.Marks += " / " + formatMark(sub.MaxMarks)
		}
	}
	return view
}

func formatMark(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
