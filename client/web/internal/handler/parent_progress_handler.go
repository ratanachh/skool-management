package handler

import (
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

// progressDateLayout is the YYYY-MM-DD form the portal endpoints and the page use for dates.
const progressDateLayout = "2006-01-02"

// ParentProgress renders a linked child's homework and published exams; with ?exam= it also
// shows that exam's results and report card (ui-spec S-PA-PROGRESS).
// @Summary Parent academic progress
// @Description Renders a child's homework, published exams and, for a chosen exam, its results and report card
// @Tags parent
// @Produce html
// @Security BearerAuth
// @Param child query string false "Student ID of a linked child (defaults to the first child)"
// @Param exam query string false "Published exam ID whose results and report card are shown"
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 404 {string} string "Child not linked to this guardian"
// @Router /parent/progress [get]
func (h *PageHandler) ParentProgress(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	props := parent.ProgressProps{Lang: lang, UserName: userName, SchoolName: schoolName}
	token, _ := c.Locals("token").(string)

	children, err := h.client.ListMyChildren(ctx, token)
	if err != nil {
		log.Printf("parent progress: list children: %v", err)
		props.Failed = true
		return Render(c, parent.Progress(props))
	}
	props.Children = make([]parent.ChildOption, 0, len(children))
	for _, child := range children {
		props.Children = append(props.Children, parent.ChildOption{ID: child.ID, Name: strings.TrimSpace(child.FirstName + " " + child.LastName)})
	}
	if len(children) == 0 {
		return Render(c, parent.Progress(props))
	}

	// The child list comes from the gateway (verified token), so an ID that is not in it is
	// never sent on; the backend's guardian check still guards every child call below.
	childID := strings.TrimSpace(c.Query("child"))
	if childID == "" {
		childID = children[0].ID
	}
	if !progressHasChild(props.Children, childID) {
		return renderProgressNotFound(c, lang, schoolName)
	}
	props.ChildID = childID
	props.ExamID = strings.TrimSpace(c.Query("exam"))

	if forbidden := h.loadProgress(ctx, token, &props); forbidden {
		return renderProgressNotFound(c, lang, schoolName)
	}
	return Render(c, parent.Progress(props))
}

// loadProgress fills the homework, exams and selected-exam blocks concurrently. A failed call
// only marks its own block. It reports true when the backend refuses the child (403/404).
func (h *PageHandler) loadProgress(ctx context.Context, token string, props *parent.ProgressProps) bool {
	var (
		wg                    sync.WaitGroup
		homeworkErr, examsErr error
		resultsErr, reportErr error
		homework              []domain.PortalHomeworkItem
		exams                 []domain.PortalExam
		results               []domain.PortalExamResult
		reportCard            *domain.PortalReportCard
	)
	childID, examID := props.ChildID, props.ExamID
	loadSelectedExam := examID != ""
	wg.Add(2)
	go func() {
		defer wg.Done()
		homework, homeworkErr = h.client.ListChildHomework(ctx, token, childID)
	}()
	go func() {
		defer wg.Done()
		exams, examsErr = h.client.ListChildExams(ctx, token, childID)
	}()
	if loadSelectedExam {
		wg.Add(2)
		go func() {
			defer wg.Done()
			results, resultsErr = h.client.GetChildExamResults(ctx, token, childID, examID)
		}()
		go func() {
			defer wg.Done()
			reportCard, reportErr = h.client.GetChildReportCard(ctx, token, childID, examID)
		}()
	}
	wg.Wait()

	if progressChildRefused(homeworkErr) || progressChildRefused(examsErr) {
		log.Printf("parent progress: child %s refused by backend: homework=%v exams=%v", childID, homeworkErr, examsErr)
		return true
	}

	if homeworkErr != nil {
		log.Printf("parent progress: homework for student %s: %v", childID, homeworkErr)
		props.HomeworkFailed = true
	} else {
		props.Homework = progressHomeworkRows(homework, time.Now())
	}

	if examsErr != nil {
		log.Printf("parent progress: exams for student %s: %v", childID, examsErr)
		props.ExamsFailed = true
	} else {
		props.Exams = progressExamRows(exams)
	}

	if loadSelectedExam {
		props.Selected = progressSelectedExamPanel(childID, examID, props.Exams, results, resultsErr, reportCard, reportErr)
	}
	return false
}

// progressChildRefused reports a 403 or 404 on a child-level list call: the child is not linked to
// this guardian or belongs to another school.
func progressChildRefused(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *client.APIError
	return client.IsNotFound(err) || (errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden)
}

// progressScore prints a mark, total or percentage with at most two decimals and no trailing zeros.
func progressScore(value float64) string {
	return strconv.FormatFloat(math.Round(value*100)/100, 'f', -1, 64)
}

// selectedExam builds the results and report card panel. A 404 on either call means the exam
// is not published for this child, which is an info state, not an error (api-contract 2.3).
func progressSelectedExamPanel(childID string, examID string, exams []parent.ExamRow, results []domain.PortalExamResult, resultsErr error, card *domain.PortalReportCard, cardErr error) *parent.SelectedExam {
	sel := &parent.SelectedExam{ID: examID}
	for _, exam := range exams {
		if exam.ID == examID {
			sel.Name = exam.Name
			break
		}
	}
	if client.IsNotFound(resultsErr) || client.IsNotFound(cardErr) {
		sel.NotPublished = true
		return sel
	}

	if resultsErr != nil {
		log.Printf("parent progress: results for student %s exam %s: %v", childID, examID, resultsErr)
		sel.ResultsFailed = true
	} else {
		sel.Results = make([]parent.ResultRow, 0, len(results))
		for _, r := range results {
			sel.Results = append(sel.Results, parent.ResultRow{
				Subject:   r.SubjectName,
				SubjectKm: r.SubjectNameKm,
				Marks:     progressScore(r.MarksObtained),
				MaxMarks:  progressScore(r.MaxMarks),
				Grade:     r.Grade,
				Remark:    r.Remarks,
				Absent:    r.IsAbsent,
			})
		}
	}

	if cardErr != nil || card == nil {
		if cardErr != nil {
			log.Printf("parent progress: report card for student %s exam %s: %v", childID, examID, cardErr)
		}
		sel.ReportFailed = true
	} else {
		sel.Report = &parent.ReportCardView{
			Total:      progressScore(card.TotalMarksObtained),
			MaxTotal:   progressScore(card.TotalMaxMarks),
			Percentage: progressScore(card.OverallPercentage),
			Grade:      card.OverallGrade,
			Remarks:    card.PrincipalRemarks,
		}
		if card.ClassRank > 0 {
			sel.Report.Rank = strconv.Itoa(card.ClassRank)
			if card.TotalClassStudents > 0 {
				sel.Report.ClassSize = strconv.Itoa(card.TotalClassStudents)
			}
		}
		if sel.Name == "" {
			sel.Name = card.ExamName
		}
	}
	return sel
}

// progressHomeworkRows maps portal homework to display rows. An assignment past its due date with no
// submission is marked overdue (flows.md, parent progress step 2).
func progressHomeworkRows(items []domain.PortalHomeworkItem, now time.Time) []parent.HomeworkRow {
	rows := make([]parent.HomeworkRow, 0, len(items))
	for _, item := range items {
		if item.Assignment == nil {
			continue
		}
		row := parent.HomeworkRow{
			ID:        item.Assignment.ID,
			Title:     item.Assignment.Title,
			Subject:   item.Assignment.SubjectName,
			SubjectKm: item.Assignment.SubjectNameKm,
			Status:    parent.HomeworkNotSubmitted,
		}
		if !item.Assignment.DueDate.IsZero() {
			row.DueDate = item.Assignment.DueDate.Format(progressDateLayout)
		}
		if item.Submission != nil {
			switch strings.ToUpper(item.Submission.Status) {
			case "GRADED":
				row.Status = parent.HomeworkGraded
			case "LATE":
				row.Status = parent.HomeworkLate
			default:
				row.Status = parent.HomeworkSubmitted
			}
		} else if !item.Assignment.DueDate.IsZero() && item.Assignment.DueDate.Before(now) {
			row.Overdue = true
		}
		rows = append(rows, row)
	}
	return rows
}

// progressExamRows maps published exams to display rows; only PUBLISHED exams are shown even if the
// backend ever returns another status.
func progressExamRows(exams []domain.PortalExam) []parent.ExamRow {
	rows := make([]parent.ExamRow, 0, len(exams))
	for _, exam := range exams {
		if exam.Status != "" && !strings.EqualFold(exam.Status, "PUBLISHED") {
			continue
		}
		rows = append(rows, parent.ExamRow{
			ID:        exam.ID,
			Name:      exam.Name,
			Type:      exam.ExamType,
			StartDate: exam.StartDate,
			EndDate:   exam.EndDate,
		})
	}
	return rows
}

func progressHasChild(children []parent.ChildOption, id string) bool {
	for _, child := range children {
		if child.ID == id {
			return true
		}
	}
	return false
}

func renderProgressNotFound(c *fiber.Ctx, lang string, schoolName string) error {
	c.Status(fiber.StatusNotFound)
	return Render(c, errorPages.NotFound(lang, schoolName))
}
