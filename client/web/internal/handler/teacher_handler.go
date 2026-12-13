package handler

import (
	"context"
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/views/pages/teacher"
)

// weekdayOrder defines the canonical display order for weekly timetable groups.
var weekdayOrder = []string{
	"MONDAY",
	"TUESDAY",
	"WEDNESDAY",
	"THURSDAY",
	"FRIDAY",
	"SATURDAY",
	"SUNDAY",
}

// weekdayKeys maps backend DayOfWeek values to localized i18n keys.
var weekdayKeys = map[string]string{
	"MONDAY":    "common.weekday.monday",
	"TUESDAY":   "common.weekday.tuesday",
	"WEDNESDAY": "common.weekday.wednesday",
	"THURSDAY":  "common.weekday.thursday",
	"FRIDAY":    "common.weekday.friday",
	"SATURDAY":  "common.weekday.saturday",
	"SUNDAY":    "common.weekday.sunday",
}

// --- Teacher Role Handlers ---

// TeacherOverview renders the teacher dashboard from GET /academic/teachers/me/dashboard.
// @Summary Teacher dashboard
// @Description Renders the teacher dashboard with today's periods and pending grading count
// @Tags Teacher
// @Produce text/html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Router /teacher [get]
func (h *PageHandler) TeacherOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	props := teacher.DashboardProps{
		Lang:       lang,
		UserName:   userName,
		SchoolName: schoolName,
	}

	dash, err := h.client.GetMyTeacherDashboard(ctx, token, "")
	if err != nil {
		log.Printf("teacher dashboard: %v", err)
		props.Failed = true
	} else if dash != nil {
		props.TeacherName = dash.TeacherName
		props.Date = dash.Date
		props.WeekdayKey = weekdayKey(dash.DayOfWeek)
		props.TotalTodayClasses = strconv.Itoa(dash.TotalTodayClasses)
		props.PendingUngradedCount = strconv.Itoa(dash.PendingUngradedCount)
		if dash.CurrentPeriod != nil {
			item := toDashboardPeriodItem(*dash.CurrentPeriod)
			props.CurrentPeriod = &item
		}
		if dash.NextPeriod != nil {
			item := toDashboardPeriodItem(*dash.NextPeriod)
			props.NextPeriod = &item
		}
		props.TodayPeriods = make([]teacher.PeriodItem, 0, len(dash.TodayPeriods))
		for _, p := range dash.TodayPeriods {
			props.TodayPeriods = append(props.TodayPeriods, toDashboardPeriodItem(p))
		}
	}

	if c.Get("HX-Request") == "true" {
		return Render(c, teacher.DashboardContent(props))
	}
	return Render(c, teacher.Dashboard(props))
}

// TeacherClasses renders classes assigned to the teacher from GET /academic/teachers/me/scope.
// @Summary Teacher assigned classes
// @Description Renders the signed-in teacher's assigned classes, head-teacher badge, and links to attendance and grading
// @Tags Teacher
// @Produce text/html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Router /teacher/classes [get]
func (h *PageHandler) TeacherClasses(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	props := teacher.ClassesProps{
		Lang:       lang,
		UserName:   userName,
		SchoolName: schoolName,
	}

	scope, err := h.client.GetMyTeacherScope(ctx, token)
	if err != nil {
		log.Printf("teacher classes: %v", err)
		props.Failed = true
	} else if scope != nil {
		props.Classes = make([]teacher.ClassCardItem, 0, len(scope.Classes))
		for _, cls := range scope.Classes {
			subjects := make([]string, 0, len(cls.Subjects))
			for _, sub := range cls.Subjects {
				name := sub.Name
				if lang == "km" && sub.NameKm != "" {
					name = sub.NameKm
				}
				if name != "" {
					subjects = append(subjects, name)
				}
			}
			props.Classes = append(props.Classes, teacher.ClassCardItem{
				Title:          classSectionLabel(cls.ClassName, cls.SectionName),
				IsHeadTeacher:  cls.IsHeadTeacher,
				Subjects:       subjects,
				AttendanceHref: classActionHref("/teacher/attendance", cls.ClassID, cls.SectionID),
				GradingHref:    classActionHref("/teacher/grading", cls.ClassID, cls.SectionID),
			})
		}
	}

	if c.Get("HX-Request") == "true" {
		return Render(c, teacher.ClassesContent(props))
	}
	return Render(c, teacher.Classes(props))
}

// TeacherAttendance renders class attendance page.
// @Description Renders class attendance page
// @Router /teacher/attendance [get]
func (h *PageHandler) TeacherAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	_ = ctx
	lang, userName, schoolName := h.getLangAndUser(c)
	return Render(c, teacher.Attendance(lang, userName, schoolName))
}

// TeacherSchedule renders the teaching schedule from GET /academic/timetable/teachers/me.
// @Summary Teacher weekly schedule
// @Description Renders the signed-in teacher's weekly teaching schedule grouped by weekday
// @Tags Teacher
// @Produce text/html
// @Security BearerAuth
// @Success 200 {string} string "HTML page"
// @Router /teacher/schedule [get]
func (h *PageHandler) TeacherSchedule(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()

	lang, userName, schoolName := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	props := teacher.ScheduleProps{
		Lang:       lang,
		UserName:   userName,
		SchoolName: schoolName,
	}

	sched, err := h.client.GetMyTeacherSchedule(ctx, token, "")
	if err != nil {
		log.Printf("teacher schedule: %v", err)
		props.Failed = true
	} else if sched != nil {
		total := sched.TotalPeriods
		if total == 0 && len(sched.Slots) > 0 {
			total = len(sched.Slots)
		}
		props.TotalPeriods = strconv.Itoa(total)
		props.Days = groupScheduleByDay(sched.Slots)
	}

	if c.Get("HX-Request") == "true" {
		return Render(c, teacher.ScheduleContent(props))
	}
	return Render(c, teacher.Schedule(props))
}

func toDashboardPeriodItem(s domain.TeacherScheduleSlot) teacher.PeriodItem {
	return teacher.PeriodItem{
		PeriodName:  s.PeriodName,
		TimeRange:   formatTimeRange(s.StartTime, s.EndTime),
		SubjectName: s.SubjectName,
		ClassLabel:  classSectionLabel(s.ClassName, s.SectionName),
		RoomNumber:  s.RoomNumber,
	}
}

func groupScheduleByDay(slots []domain.TimetableSlot) []teacher.ScheduleDayGroup {
	byDay := make(map[string][]domain.TimetableSlot)
	for _, s := range slots {
		day := strings.ToUpper(strings.TrimSpace(s.DayOfWeek))
		byDay[day] = append(byDay[day], s)
	}

	var days []teacher.ScheduleDayGroup
	for _, day := range weekdayOrder {
		daySlots := byDay[day]
		if len(daySlots) == 0 {
			continue
		}
		sort.SliceStable(daySlots, func(i int, j int) bool {
			if daySlots[i].PeriodNumber != daySlots[j].PeriodNumber {
				return daySlots[i].PeriodNumber < daySlots[j].PeriodNumber
			}
			return daySlots[i].StartTime < daySlots[j].StartTime
		})
		items := make([]teacher.PeriodItem, 0, len(daySlots))
		for _, s := range daySlots {
			items = append(items, teacher.PeriodItem{
				PeriodName:  s.PeriodName,
				TimeRange:   formatTimeRange(s.StartTime, s.EndTime),
				SubjectName: s.SubjectName,
				ClassLabel:  classSectionLabel(s.ClassName, s.SectionName),
				RoomNumber:  s.RoomNumber,
			})
		}
		days = append(days, teacher.ScheduleDayGroup{
			DayKey: weekdayKey(day),
			Slots:  items,
		})
	}
	return days
}

func weekdayKey(day string) string {
	return weekdayKeys[strings.ToUpper(strings.TrimSpace(day))]
}

func formatTimeRange(start string, end string) string {
	start = strings.TrimSpace(start)
	end = strings.TrimSpace(end)
	if start != "" && end != "" {
		return start + " - " + end
	}
	if start != "" {
		return start
	}
	return end
}

func classSectionLabel(className string, sectionName string) string {
	className = strings.TrimSpace(className)
	sectionName = strings.TrimSpace(sectionName)
	if className != "" && sectionName != "" {
		return className + " · " + sectionName
	}
	if className != "" {
		return className
	}
	return sectionName
}

func classActionHref(basePath string, classID string, sectionID string) string {
	q := url.Values{}
	if classID != "" {
		q.Set("class_id", classID)
	}
	if sectionID != "" {
		q.Set("section_id", sectionID)
	}
	if len(q) == 0 {
		return basePath
	}
	return basePath + "?" + q.Encode()
}
