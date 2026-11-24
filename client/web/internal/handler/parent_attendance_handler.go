package handler

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
)

const parentAttendancePath = "/parent/attendance"

// ParentAttendance renders one linked child's attendance: a child selector, present/absent/late
// counts and the day-by-day records from the portal endpoint (INC1-19).
// @Summary Parent attendance
// @Description Renders the selected child's real attendance counts and records; a child that is not the parent's own gets the not-found page
// @Tags parent
// @Produce html
// @Security BearerAuth
// @Param child query string false "Student ID of the linked child; defaults to the first child"
// @Success 200 {string} string "HTML page"
// @Failure 401 {string} string "Redirect to login"
// @Failure 404 {string} string "Child not linked to this parent"
// @Router /parent/attendance [get]
func (h *PageHandler) ParentAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	props := parent.AttendanceProps{Lang: lang, UserName: userName, SchoolName: schoolName}
	token, _ := c.Locals("token").(string)
	selected := strings.TrimSpace(c.Query("child"))
	props.RetryHref = attendanceHref(selected)

	children, err := h.client.ListMyChildren(ctx, token)
	if err != nil {
		log.Printf("parent attendance: list children: %v", err)
		props.Failed = true
		return Render(c, parent.Attendance(props))
	}
	if len(children) == 0 {
		props.NoChildren = true
		return Render(c, parent.Attendance(props))
	}

	child, ok := findAttendanceChild(children, selected)
	if !ok {
		// Only the parent's own children are ever requested (C-04).
		return renderAttendanceNotFound(c, lang, schoolName)
	}
	props.Children = attendanceChildren(children, child.ID)
	props.ChildName = child.FullName()
	props.RetryHref = attendanceHref(child.ID)

	view, err := h.client.GetChildAttendance(ctx, token, child.ID, domain.AttendanceRange{})
	if err != nil {
		if client.IsNotFound(err) || isAttendanceForbidden(err) {
			return renderAttendanceNotFound(c, lang, schoolName)
		}
		log.Printf("parent attendance: attendance for student %s: %v", child.ID, err)
		props.AttendanceFailed = true
		return Render(c, parent.Attendance(props))
	}
	applyAttendanceView(&props, view)
	return Render(c, parent.Attendance(props))
}

// findAttendanceChild returns the child with the given ID, or the first child when no ID is given.
func findAttendanceChild(children []domain.PortalStudent, studentID string) (domain.PortalStudent, bool) {
	if studentID == "" {
		return children[0], true
	}
	for _, child := range children {
		if child.ID == studentID {
			return child, true
		}
	}
	return domain.PortalStudent{}, false
}

// attendanceChildren builds the selector entries; the selector only renders with more than one.
func attendanceChildren(children []domain.PortalStudent, selectedID string) []parent.AttendanceChild {
	out := make([]parent.AttendanceChild, 0, len(children))
	for _, child := range children {
		out = append(out, parent.AttendanceChild{
			ID:       child.ID,
			Name:     child.FullName(),
			Href:     attendanceHref(child.ID),
			Selected: child.ID == selectedID,
		})
	}
	return out
}

// applyAttendanceView copies the counts and the records (newest first) into the page props.
func applyAttendanceView(props *parent.AttendanceProps, view *domain.PortalAttendanceView) {
	if view == nil {
		return
	}
	rows := make([]parent.AttendanceRow, 0, len(view.Records))
	for _, rec := range view.Records {
		rows = append(rows, attendanceRow(rec))
	}
	sort.SliceStable(rows, func(i int, j int) bool { return rows[i].Date > rows[j].Date })
	props.Rows = rows

	s := view.Stats
	if s == nil {
		s = countAttendance(view.Records)
	}
	props.HasRecords = len(rows) > 0 || s.TotalDaysRecorded > 0
	props.Present = strconv.Itoa(s.PresentDays)
	props.Absent = strconv.Itoa(s.AbsentDays)
	props.Late = strconv.Itoa(s.LateDays)
	props.Excused = strconv.Itoa(s.ExcusedDays)
	props.ShowExcused = s.ExcusedDays > 0
}

// countAttendance derives the counts from the records when the API sent no stats.
func countAttendance(records []domain.PortalAttendanceRecord) *domain.PortalAttendanceStats {
	s := &domain.PortalAttendanceStats{TotalDaysRecorded: len(records)}
	for _, rec := range records {
		switch strings.ToUpper(strings.TrimSpace(rec.Status)) {
		case "PRESENT":
			s.PresentDays++
		case "ABSENT":
			s.AbsentDays++
		case "LATE":
			s.LateDays++
		case "EXCUSED":
			s.ExcusedDays++
		}
	}
	return s
}

func attendanceRow(rec domain.PortalAttendanceRecord) parent.AttendanceRow {
	statusKey, variant := attendanceStatus(rec.Status)
	remark := strings.TrimSpace(rec.Remarks)
	if remark == "" {
		remark = strings.TrimSpace(rec.ExcuseReason)
	}
	row := parent.AttendanceRow{Date: rec.Date, StatusKey: statusKey, Variant: variant, Remark: remark}
	if day, err := time.Parse(time.DateOnly, rec.Date); err == nil {
		row.DayKey = "parent.attendance.day." + strings.ToLower(day.Weekday().String())
	}
	return row
}

// attendanceStatus maps an API status to its locale key and badge colour (ui-spec S-PA-ATTENDANCE).
func attendanceStatus(status string) (string, string) {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "PRESENT":
		return "parent.attendance.status.present", "success"
	case "ABSENT":
		return "parent.attendance.status.absent", "danger"
	case "LATE":
		return "parent.attendance.status.late", "warning"
	case "EXCUSED":
		return "parent.attendance.status.excused", "info"
	default:
		return "parent.attendance.status.other", "neutral"
	}
}

func attendanceHref(studentID string) string {
	if studentID == "" {
		return parentAttendancePath
	}
	return parentAttendancePath + "?child=" + url.QueryEscape(studentID)
}

// isAttendanceForbidden reports whether the gateway answered 403.
func isAttendanceForbidden(err error) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden
}

func renderAttendanceNotFound(c *fiber.Ctx, lang string, schoolName string) error {
	c.Status(fiber.StatusNotFound)
	return Render(c, errorPages.NotFound(lang, schoolName))
}
