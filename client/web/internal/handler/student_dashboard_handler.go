package handler

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

// studentDueSoonWindow is how far ahead the dashboard "Due soon" list looks (flows.md, student dashboard step 3).
const studentDueSoonWindow = 7 * 24 * time.Hour

// studentDueDateLayout is the language-neutral calendar date shown for a due date.
const studentDueDateLayout = "2006-01-02"

// StudentOverview renders the student dashboard: the student's own name and class, an attendance
// summary and the homework due soon, all from the student portal endpoints.
// @Summary Student dashboard
// @Description Renders the student dashboard with the student's own profile, attendance summary and homework due soon
// @Tags student
// @Produce html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 403 {string} string "Forbidden for other roles"
// @Router /student [get]
func (h *PageHandler) StudentOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	props := h.loadStudentDashboard(ctx, token, time.Now())
	props.Lang = lang
	props.UserName = userName
	props.SchoolName = schoolName
	return Render(c, student.Dashboard(props))
}

// loadStudentDashboard fetches the three dashboard blocks concurrently. A failed call only marks
// its own block as failed; the other blocks still render.
func (h *PageHandler) loadStudentDashboard(ctx context.Context, token string, now time.Time) student.DashboardProps {
	var (
		props student.DashboardProps
		wg    sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		profile, err := h.client.GetMyStudentProfile(ctx, token)
		if err != nil {
			log.Printf("student dashboard: profile: %v", err)
			props.Profile = student.ProfileBlock{Failed: true}
			return
		}
		props.Profile = student.ProfileBlock{
			Name:        profile.FullName(),
			ClassName:   profile.ClassName,
			SectionName: profile.SectionName,
		}
	}()
	go func() {
		defer wg.Done()
		view, err := h.client.GetMyAttendance(ctx, token, domain.AttendanceRange{})
		if err != nil {
			log.Printf("student dashboard: attendance: %v", err)
			props.Attendance = student.AttendanceBlock{Failed: true}
			return
		}
		props.Attendance = studentAttendanceBlock(view)
	}()
	go func() {
		defer wg.Done()
		items, err := h.client.ListMyHomework(ctx, token)
		if err != nil {
			log.Printf("student dashboard: homework: %v", err)
			props.Homework = student.HomeworkBlock{Failed: true}
			return
		}
		props.Homework = student.HomeworkBlock{DueSoon: studentDueSoon(items, now)}
	}()
	wg.Wait()
	return props
}

// studentAttendanceBlock turns the API attendance stats into the dashboard tiles.
func studentAttendanceBlock(view *domain.PortalAttendanceView) student.AttendanceBlock {
	if view == nil || view.Stats == nil {
		return student.AttendanceBlock{}
	}
	s := view.Stats
	if s.TotalDaysRecorded == 0 && len(view.Records) == 0 {
		return student.AttendanceBlock{}
	}
	return student.AttendanceBlock{
		HasRecords: true,
		Present:    strconv.Itoa(s.PresentDays),
		Absent:     strconv.Itoa(s.AbsentDays),
		Late:       strconv.Itoa(s.LateDays),
		Rate:       fmt.Sprintf("%.1f%%", s.AttendancePercentage),
	}
}

// studentDueSoon keeps the homework that is not submitted yet and is overdue or due within the
// next seven days, soonest first.
func studentDueSoon(items []domain.PortalHomeworkItem, now time.Time) []student.DueItem {
	type dated struct {
		due  time.Time
		item student.DueItem
	}
	limit := now.Add(studentDueSoonWindow)
	selected := make([]dated, 0, len(items))
	for _, it := range items {
		a := it.Assignment
		if a == nil || it.Submission != nil || a.DueDate.IsZero() || a.DueDate.After(limit) {
			continue
		}
		selected = append(selected, dated{due: a.DueDate, item: student.DueItem{
			Title:     a.Title,
			Subject:   a.SubjectName,
			SubjectKm: a.SubjectNameKm,
			DueDate:   a.DueDate.In(now.Location()).Format(studentDueDateLayout),
			Overdue:   a.DueDate.Before(now),
		}})
	}
	sort.SliceStable(selected, func(i int, j int) bool { return selected[i].due.Before(selected[j].due) })
	out := make([]student.DueItem, len(selected))
	for i, d := range selected {
		out[i] = d.item
	}
	return out
}
