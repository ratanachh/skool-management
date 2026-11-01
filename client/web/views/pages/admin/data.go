package admin

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
)

// A nil pointer in these page models means that section's data couldn't be loaded. The page says so
// instead of showing zeros, which would look like a real, empty school.

// DashboardData is what the overview page shows.
type DashboardData struct {
	School         *domain.SchoolTenant
	Date           string
	Now            time.Time
	Students       *domain.StudentStats
	Staff          *domain.StaffStats
	Revenue        *domain.CollectionSummary
	Classes        []domain.GradeClass
	ClassesLoaded  bool
	Attendance     *domain.SchoolAttendance
	Activity       []domain.AuditLog
	ActivityLoaded bool
}

// ClassNames holds class and section names by ID.
type ClassNames struct {
	Classes  map[string]string
	Sections map[string]string
}

// Placement describes where a student sits, such as "Grade 10 - Section A".
func (n ClassNames) Placement(classID string, sectionID string) string {
	class, section := n.Classes[classID], n.Sections[sectionID]
	switch {
	case class != "" && section != "":
		return class + " - " + section
	case class != "":
		return class
	default:
		return "—"
	}
}

// StudentsData is what the student directory shows.
type StudentsData struct {
	Filter   domain.StudentFilter
	Stats    *domain.StudentStats
	Page     *domain.StudentPage
	Classes  []domain.GradeClass
	Sections []domain.Section
	Names    ClassNames
}

// TeachersData is what the staff directory shows.
type TeachersData struct {
	Filter   domain.StaffFilter
	Stats    *domain.StaffStats
	Page     *domain.StaffPage
	Subjects map[string]string
}

// ClassesData is what the class page shows.
type ClassesData struct {
	Classes  []domain.GradeClass
	Sections []domain.Section
	Stats    *domain.StudentStats
	Teachers []domain.StaffMember
	Loaded   bool
}

// AttendanceData is what the attendance page shows.
type AttendanceData struct {
	Date     string
	Summary  *domain.SchoolAttendance
	Classes  []domain.GradeClass
	Sections []domain.Section
	Stats    *domain.StudentStats
}

// SettingsData is what the settings page shows.
type SettingsData struct {
	School      domain.SchoolTenant
	Year        *domain.AcademicYear
	Terms       []domain.AcademicTerm
	TermsLoaded bool
	// SMTP is nil when the school's mail settings couldn't be read.
	SMTP *domain.SchoolSMTP
}

// sectionRow is one row of the class page.
type sectionRow struct {
	ClassName   string
	ClassCode   string
	SectionName string
	Room        string
	Teacher     string
	Enrolled    int
	Capacity    int
	HasSection  bool
}

// sectionRows lists every section, plus classes with no sections so a new class doesn't vanish.
func sectionRows(data ClassesData) []sectionRow {
	enrolled := enrollmentBySection(data.Stats)
	teachers := make(map[string]string, len(data.Teachers)*2)
	for _, teacher := range data.Teachers {
		teachers[teacher.ID] = teacher.FullName()
		if teacher.UserID != "" {
			teachers[teacher.UserID] = teacher.FullName()
		}
	}

	rows := make([]sectionRow, 0, len(data.Sections))
	for _, class := range data.Classes {
		found := false
		for _, section := range data.Sections {
			if section.ClassID != class.ID {
				continue
			}
			found = true
			rows = append(rows, sectionRow{
				ClassName: class.Name, ClassCode: class.Code, SectionName: section.Name, Room: section.RoomNumber,
				Teacher: teachers[section.HeadTeacherID], Enrolled: enrolled[section.ID], Capacity: section.Capacity, HasSection: true,
			})
		}
		if !found {
			rows = append(rows, sectionRow{ClassName: class.Name, ClassCode: class.Code})
		}
	}
	return rows
}

// homeroomTeacherRef is what a section stores as its head teacher: the teacher's login, or their staff
// record while they have none.
func homeroomTeacherRef(teacher domain.StaffMember) string {
	if teacher.UserID != "" {
		return teacher.UserID
	}
	return teacher.ID
}

func enrollmentBySection(stats *domain.StudentStats) map[string]int {
	counts := map[string]int{}
	if stats != nil {
		for _, section := range stats.Sections {
			counts[section.SectionID] += section.Count
		}
	}
	return counts
}

// attendanceRow is one row of the attendance page.
type attendanceRow struct {
	ClassName   string
	SectionName string
	Enrolled    int
	Summary     *domain.AttendanceSummary // nil when attendance wasn't taken that day
}

// attendanceRows lists every section, marking those with no attendance taken yet.
func attendanceRows(data AttendanceData) []attendanceRow {
	bySection := map[string]*domain.AttendanceSummary{}
	if data.Summary != nil {
		for i := range data.Summary.Sections {
			bySection[data.Summary.Sections[i].SectionID] = &data.Summary.Sections[i]
		}
	}
	enrolled := enrollmentBySection(data.Stats)

	rows := make([]attendanceRow, 0, len(data.Sections))
	for _, class := range data.Classes {
		for _, section := range data.Sections {
			if section.ClassID == class.ID {
				rows = append(rows, attendanceRow{ClassName: class.Name, SectionName: section.Name, Enrolled: enrolled[section.ID], Summary: bySection[section.ID]})
			}
		}
	}
	return rows
}

// classAttendance is one class's share of a day's attendance on the dashboard.
type classAttendance struct {
	ClassName string
	Recorded  int
	Rate      float64
}

// attendanceByClass rolls a day's section summaries up to classes.
func attendanceByClass(data DashboardData) []classAttendance {
	if data.Attendance == nil {
		return nil
	}
	names := make(map[string]string, len(data.Classes))
	for _, class := range data.Classes {
		names[class.ID] = class.Name
	}

	order := []string{}
	totals := map[string]*domain.AttendanceSummary{}
	for _, section := range data.Attendance.Sections {
		total, seen := totals[section.ClassID]
		if !seen {
			total = &domain.AttendanceSummary{}
			totals[section.ClassID] = total
			order = append(order, section.ClassID)
		}
		total.TotalStudents += section.TotalStudents
		total.PresentCount += section.PresentCount
		total.LateCount += section.LateCount
		total.HalfDayCount += section.HalfDayCount
	}

	rows := make([]classAttendance, 0, len(order))
	for _, classID := range order {
		total := totals[classID]
		name := names[classID]
		if name == "" {
			name = classID
		}
		rate := 0.0
		if total.TotalStudents > 0 {
			rate = (float64(total.PresentCount) + float64(total.LateCount) + float64(total.HalfDayCount)*0.5) / float64(total.TotalStudents) * 100
		}
		rows = append(rows, classAttendance{ClassName: name, Recorded: total.TotalStudents, Rate: rate})
	}
	return rows
}

// formatCount writes a number with thousands separators.
func formatCount(value int) string {
	digits := strconv.Itoa(value)
	negative := strings.HasPrefix(digits, "-")
	digits = strings.TrimPrefix(digits, "-")
	var out strings.Builder
	for i, digit := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	if negative {
		return "-" + out.String()
	}
	return out.String()
}

// formatMoney writes a whole amount in the school's currency.
func formatMoney(currency string, amount float64) string {
	value := formatCount(int(amount + 0.5))
	switch currency {
	case "USD":
		return "$" + value
	case "KHR":
		return "៛" + value
	default:
		return currency + " " + value
	}
}

func formatPercent(value float64) string {
	return fmt.Sprintf("%.1f%%", value)
}

func formatDate(value *time.Time) string {
	if value == nil || value.IsZero() {
		return "—"
	}
	return platforminfo.FormatDate(*value)
}

func orDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "—"
	}
	return value
}

// initials returns up to two capital letters for an avatar.
func initials(first string, last string) string {
	letter := func(name string) string {
		for _, r := range strings.TrimSpace(name) {
			return strings.ToUpper(string(r))
		}
		return ""
	}
	return letter(first) + letter(last)
}

// statusLabel translates an API status, falling back to the raw value for one this page doesn't know.
func statusLabel(lang string, status string) string {
	key := "admin.status." + status
	if label := i18n.T(lang, key); label != key {
		return label
	}
	return status
}

// statusVariant picks the badge color of an API status.
func statusVariant(status string) string {
	switch status {
	case "ENROLLED", "ACTIVE", "PROMOTED":
		return "success"
	case "SUSPENDED", "ON_LEAVE", "RETAINED":
		return "warning"
	case "WITHDRAWN", "TERMINATED", "RESIGNED":
		return "danger"
	default:
		return "neutral"
	}
}

// auditLabel names an audit action, translating the known ones and tidying the rest.
func auditLabel(lang string, action string) string {
	key := "admin.audit." + action
	if label := i18n.T(lang, key); label != key {
		return label
	}
	words := strings.ToLower(strings.ReplaceAll(action, "_", " "))
	if words == "" {
		return words
	}
	return strings.ToUpper(words[:1]) + words[1:]
}

// relativeTime describes how long ago a moment was.
func relativeTime(lang string, now time.Time, moment time.Time) string {
	elapsed := now.Sub(moment)
	switch {
	case elapsed < time.Minute:
		return i18n.T(lang, "admin.time.justNow")
	case elapsed < 2*time.Minute:
		return i18n.T(lang, "admin.time.minuteAgo")
	case elapsed < time.Hour:
		return fmt.Sprintf(i18n.T(lang, "admin.time.minutesAgo"), int(elapsed.Minutes()))
	case elapsed < 2*time.Hour:
		return i18n.T(lang, "admin.time.hourAgo")
	case elapsed < 24*time.Hour:
		return fmt.Sprintf(i18n.T(lang, "admin.time.hoursAgo"), int(elapsed.Hours()))
	default:
		return moment.In(now.Location()).Format("2006-01-02")
	}
}

// subjectList names a staff member's subjects, skipping any no longer in the catalog.
func subjectList(ids []string, names map[string]string) string {
	found := make([]string, 0, len(ids))
	for _, id := range ids {
		if name := names[id]; name != "" {
			found = append(found, name)
		}
	}
	return orDash(strings.Join(found, ", "))
}

// tablePath builds a directory table URL for a filter and page.
func tablePath(base string, query string, status string, classID string, page int) string {
	values := url.Values{"page": {strconv.Itoa(page)}}
	for key, value := range map[string]string{"q": query, "status": status, "class_id": classID} {
		if value != "" {
			values.Set(key, value)
		}
	}
	return base + "?" + values.Encode()
}

// usagePercent is how much of a quota is used, capped for drawing a bar.
func usagePercent(used int, limit int) int {
	if limit <= 0 {
		return 0
	}
	percent := used * 100 / limit
	if percent > 100 {
		return 100
	}
	return percent
}

func colorOrDefault(color string, fallback string) string {
	if color == "" {
		return fallback
	}
	return color
}

// selectOption is a choice of a settings dropdown.
type selectOption struct {
	Value string
	Label string
}

var timezoneOptions = []selectOption{
	{"Asia/Phnom_Penh", "Asia/Phnom_Penh"}, {"Asia/Bangkok", "Asia/Bangkok"}, {"Asia/Ho_Chi_Minh", "Asia/Ho_Chi_Minh"},
	{"Asia/Singapore", "Asia/Singapore"}, {"Asia/Tokyo", "Asia/Tokyo"}, {"Europe/London", "Europe/London"},
	{"America/New_York", "America/New_York"}, {"America/Los_Angeles", "America/Los_Angeles"}, {"UTC", "UTC"},
}

var currencyOptions = []selectOption{
	{"USD", "USD"}, {"KHR", "KHR"}, {"THB", "THB"}, {"VND", "VND"}, {"SGD", "SGD"}, {"EUR", "EUR"}, {"GBP", "GBP"},
}

var countryOptions = []selectOption{
	{"KH", "Cambodia"}, {"TH", "Thailand"}, {"VN", "Vietnam"}, {"SG", "Singapore"}, {"US", "United States"}, {"GB", "United Kingdom"},
}

var languageOptions = []selectOption{{"en", "English"}, {"km", "ខ្មែរ"}}

// withCurrent keeps a saved value selectable even when it isn't one of the listed choices.
func withCurrent(options []selectOption, current string) []selectOption {
	if current == "" {
		return options
	}
	for _, option := range options {
		if option.Value == current {
			return options
		}
	}
	return append([]selectOption{{current, current}}, options...)
}

var schoolSMTPEncryptionOptions = []selectOption{
	{Value: "TLS", Label: "STARTTLS (587)"},
	{Value: "SSL", Label: "SSL/TLS (465)"},
}

// schoolSMTPFormValues is what the mail server form starts with: the school's own server, or sensible
// defaults for a new one.
func schoolSMTPFormValues(smtp *domain.SchoolSMTP) domain.SMTPConfig {
	if smtp.Source == domain.SMTPSourceSchool && smtp.SMTP != nil {
		return *smtp.SMTP
	}
	return domain.SMTPConfig{Port: 587, Encryption: "TLS", IsEnabled: true}
}
