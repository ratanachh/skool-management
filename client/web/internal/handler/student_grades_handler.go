package handler

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

// gradesExamTypeKeys maps the backend exam types to their i18n labels.
var gradesExamTypeKeys = map[string]string{
	"MIDTERM":   "student.grades.examType.midterm",
	"FINAL":     "student.grades.examType.final",
	"QUIZ":      "student.grades.examType.quiz",
	"UNIT_TEST": "student.grades.examType.unitTest",
}

// StudentGrades lists the student's published exams and shows the results and report card of
// the selected one, all from the portal endpoints (ui-spec S-ST-GRADES).
// @Summary Student grades
// @Description Renders the student's published exams; ?exam= selects one and shows its results and report card
// @Tags student
// @Produce html
// @Security BearerAuth
// @Param exam query string false "Exam ID to show; defaults to the most recent published exam"
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 403 {string} string "Role not allowed"
// @Router /student/grades [get]
func (h *PageHandler) StudentGrades(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	props := student.GradesProps{Lang: lang, UserName: userName, SchoolName: schoolName}
	token, _ := c.Locals("token").(string)

	exams, err := h.client.ListMyExams(ctx, token)
	if err != nil {
		log.Printf("student grades: list exams: %v", err)
		props.Failed = true
		return Render(c, student.Grades(props))
	}
	if len(exams) == 0 {
		return Render(c, student.Grades(props))
	}

	selectedID := strings.TrimSpace(c.Query("exam"))
	if selectedID == "" {
		// The backend orders exams by start_date desc, so the first one is the most recent.
		selectedID = exams[0].ID
	}
	props.Exams, props.Selected = gradesExams(exams, selectedID)
	if props.Selected == nil {
		// An ID outside the published list: the backend still decides (it answers 404).
		props.Selected = &student.GradesSelection{ExamID: selectedID}
	}
	h.loadGradesSelection(ctx, token, props.Selected)
	return Render(c, student.Grades(props))
}

// gradesExams maps the portal exams to list items and marks the selected one.
func gradesExams(exams []domain.PortalExam, selectedID string) ([]student.GradesExam, *student.GradesSelection) {
	items := make([]student.GradesExam, len(exams))
	var selected *student.GradesSelection
	for i, e := range exams {
		items[i] = student.GradesExam{
			ID:        e.ID,
			Name:      e.Name,
			TypeKey:   gradesExamTypeKeys[strings.ToUpper(strings.TrimSpace(e.ExamType))],
			TypeRaw:   e.ExamType,
			StartDate: e.StartDate,
			EndDate:   e.EndDate,
			Selected:  e.ID == selectedID,
		}
		if items[i].Selected {
			selected = &student.GradesSelection{ExamID: e.ID, ExamName: e.Name}
		}
	}
	return items, selected
}

// loadGradesSelection fetches the results and the report card of the selected exam concurrently.
// A 404 means the exam's results are not published; any other failure marks only that block.
func (h *PageHandler) loadGradesSelection(ctx context.Context, token string, sel *student.GradesSelection) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		results, err := h.client.GetMyExamResults(ctx, token, sel.ExamID)
		sel.ResultsState = gradesBlockState(err)
		if err != nil {
			if sel.ResultsState == student.GradesBlockFailed {
				log.Printf("student grades: results for exam %s: %v", sel.ExamID, err)
			}
			return
		}
		sel.Results = gradesResultRows(results)
	}()
	go func() {
		defer wg.Done()
		card, err := h.client.GetMyReportCard(ctx, token, sel.ExamID)
		if err == nil && card == nil {
			err = fmt.Errorf("report card for exam %s: empty response", sel.ExamID)
		}
		sel.CardState = gradesBlockState(err)
		if err != nil {
			if sel.CardState == student.GradesBlockFailed {
				log.Printf("student grades: report card for exam %s: %v", sel.ExamID, err)
			}
			return
		}
		sel.Card = gradesReportCard(card)
	}()
	wg.Wait()
}

func gradesBlockState(err error) student.GradesBlockState {
	switch {
	case err == nil:
		return student.GradesBlockReady
	case client.IsNotFound(err):
		return student.GradesBlockNotPublished
	default:
		return student.GradesBlockFailed
	}
}

func gradesResultRows(results []domain.PortalExamResult) []student.GradesResultRow {
	rows := make([]student.GradesResultRow, len(results))
	for i, r := range results {
		rows[i] = student.GradesResultRow{
			Subject:   r.SubjectName,
			SubjectKm: r.SubjectNameKm,
			Marks:     gradesNumber(r.MarksObtained),
			MaxMarks:  gradesNumber(r.MaxMarks),
			Grade:     r.Grade,
			Remark:    r.Remarks,
			Absent:    r.IsAbsent,
		}
	}
	return rows
}

func gradesReportCard(card *domain.PortalReportCard) student.GradesReportCard {
	out := student.GradesReportCard{
		TotalMarks:    gradesNumber(card.TotalMarksObtained),
		TotalMaxMarks: gradesNumber(card.TotalMaxMarks),
		Percentage:    fmt.Sprintf("%.1f%%", card.OverallPercentage),
		Grade:         card.OverallGrade,
		Remarks:       card.PrincipalRemarks,
	}
	if card.ClassRank > 0 {
		out.Rank = strconv.Itoa(card.ClassRank)
		if card.TotalClassStudents > 0 {
			out.ClassSize = strconv.Itoa(card.TotalClassStudents)
		}
	}
	return out
}

// gradesNumber formats marks without trailing zeros (87, 87.5).
func gradesNumber(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
