package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
	"github.com/ratanachh/skool-management/client/web/views/pages/admin"
)

const (
	adminPageSize      = 20
	adminRecentLogs    = 6
	maxLogoUploadBytes = 2 * 1024 * 1024
)

// --- Admin Role Handlers ---

// adminRequest is what every admin handler starts from: the signed-in admin's token, tenant and page
// context, with their school loaded.
type adminRequest struct {
	token    string
	tenantID string
	school   *domain.SchoolTenant
	page     layouts.AdminContext
}

// loadAdmin resolves the admin's identity and school. A failed school lookup is logged and the page
// still renders from the session, because the school is only decoration on most pages; the settings
// page checks school itself.
func (h *PageHandler) loadAdmin(ctx context.Context, c *fiber.Ctx) adminRequest {
	lang, userName, schoolName := h.getLangAndUser(c)
	req := adminRequest{page: layouts.AdminContext{Lang: lang, UserName: userName, SchoolName: schoolName, Currency: "USD"}}
	req.token, _ = c.Locals("token").(string)
	req.tenantID, _ = c.Locals("tenantID").(string)

	school, err := h.client.GetMySchool(ctx, req.token, req.tenantID)
	if err != nil {
		log.Printf("[admin] load school: %v", err)
		return req
	}
	req.school = school
	if school.Name != "" {
		req.page.SchoolName = school.Name
	}
	req.page.LogoURL = school.Branding.LogoURL
	req.page.PrimaryColor = school.Branding.PrimaryColor
	req.page.AccentColor = school.Branding.AccentColor
	if school.Regional.Currency != "" {
		req.page.Currency = school.Regional.Currency
	}
	// The school's default language applies until the user picks one with the language switcher.
	if c.Cookies("skool_lang") == "" && school.Regional.DefaultLanguage != "" {
		req.page.Lang = school.Regional.DefaultLanguage
	}
	return req
}

// schoolLocation returns the school's timezone, for deciding what "today" is.
func (r adminRequest) schoolLocation() *time.Location {
	if r.school != nil && r.school.Regional.Timezone != "" {
		if location, err := time.LoadLocation(r.school.Regional.Timezone); err == nil {
			return location
		}
	}
	return time.UTC
}

// fetchAll runs the page's gateway calls concurrently and waits for them. Each call records its own
// result, so one failing section doesn't blank the rest of the page. The calls must not touch c.
func fetchAll(calls ...func()) {
	var wg sync.WaitGroup
	for _, call := range calls {
		wg.Add(1)
		go func(call func()) {
			defer wg.Done()
			call()
		}(call)
	}
	wg.Wait()
}

// logIfFailed records why a section of an admin page will show as unavailable.
func logIfFailed(section string, err error) {
	if err != nil {
		log.Printf("[admin] fetch %s: %v", section, err)
	}
}

// AdminOverview @Description Renders school admin dashboard overview from live school data
// @Router /admin [get]
func (h *PageHandler) AdminOverview(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	now := time.Now().In(req.schoolLocation())
	today := now.Format("2006-01-02")
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).Format("2006-01-02")

	data := admin.DashboardData{School: req.school, Date: today, Now: now}
	fetchAll(
		func() {
			var err error
			data.Students, err = h.client.GetStudentStats(ctx, req.token)
			logIfFailed("student stats", err)
		},
		func() {
			var err error
			data.Staff, err = h.client.GetStaffStats(ctx, req.token)
			logIfFailed("staff stats", err)
		},
		func() {
			var err error
			data.Revenue, err = h.client.GetCollectionSummary(ctx, req.token, monthStart, today)
			logIfFailed("collection summary", err)
		},
		func() {
			var err error
			data.Classes, err = h.client.ListClasses(ctx, req.token)
			data.ClassesLoaded = err == nil
			logIfFailed("classes", err)
		},
		func() {
			var err error
			data.Attendance, err = h.client.GetSchoolAttendance(ctx, req.token, today)
			logIfFailed("attendance", err)
		},
		func() {
			var err error
			data.Activity, err = h.client.ListRecentAuditLogs(ctx, req.token, adminRecentLogs)
			data.ActivityLoaded = err == nil
			logIfFailed("audit logs", err)
		},
	)
	return Render(c, admin.Dashboard(req.page, data))
}

// studentFilterFromQuery reads the directory's search, filter and page parameters.
func studentFilterFromQuery(c *fiber.Ctx) domain.StudentFilter {
	return domain.StudentFilter{
		Query:    strings.TrimSpace(c.Query("q")),
		Status:   c.Query("status"),
		ClassID:  c.Query("class_id"),
		Page:     c.QueryInt("page", 1),
		PageSize: adminPageSize,
	}
}

// newAdminClassNames indexes class and section names by ID, since student records carry only the IDs.
func newAdminClassNames(classes []domain.GradeClass, sections []domain.Section) admin.ClassNames {
	names := admin.ClassNames{Classes: make(map[string]string, len(classes)), Sections: make(map[string]string, len(sections))}
	for _, class := range classes {
		names.Classes[class.ID] = class.Name
	}
	for _, section := range sections {
		names.Sections[section.ID] = section.Name
	}
	return names
}

// AdminStudents @Description Renders the student directory
// @Router /admin/students [get]
func (h *PageHandler) AdminStudents(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	filter := studentFilterFromQuery(c)
	data := admin.StudentsData{Filter: filter}
	fetchAll(
		func() {
			var err error
			data.Stats, err = h.client.GetStudentStats(ctx, req.token)
			logIfFailed("student stats", err)
		},
		func() {
			var err error
			data.Page, err = h.client.ListStudents(ctx, req.token, filter)
			logIfFailed("students", err)
		},
		func() {
			var err error
			data.Classes, err = h.client.ListClasses(ctx, req.token)
			logIfFailed("classes", err)
		},
		func() {
			var err error
			data.Sections, err = h.client.ListSections(ctx, req.token)
			logIfFailed("sections", err)
		},
	)
	data.Names = newAdminClassNames(data.Classes, data.Sections)
	return Render(c, admin.Students(req.page, data))
}

// AdminStudentsTable @Description Renders the student directory's table for search, filter and paging
// @Router /admin/students/table [get]
func (h *PageHandler) AdminStudentsTable(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	filter := studentFilterFromQuery(c)
	var page *domain.StudentPage
	var classes []domain.GradeClass
	var sections []domain.Section
	fetchAll(
		func() {
			var err error
			page, err = h.client.ListStudents(ctx, token, filter)
			logIfFailed("students", err)
		},
		func() {
			var err error
			classes, err = h.client.ListClasses(ctx, token)
			logIfFailed("classes", err)
		},
		func() {
			var err error
			sections, err = h.client.ListSections(ctx, token)
			logIfFailed("sections", err)
		},
	)
	return Render(c, admin.StudentsTable(lang, page, filter, newAdminClassNames(classes, sections)))
}

// AdminStudentDetail @Description Renders one student's record
// @Router /admin/students/{id} [get]
func (h *PageHandler) AdminStudentDetail(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	student, err := h.client.GetStudent(ctx, req.token, c.Params("id"))
	if err != nil {
		return h.adminDetailError(c, req, "students", err)
	}
	var classes []domain.GradeClass
	var sections []domain.Section
	fetchAll(
		func() {
			var err error
			classes, err = h.client.ListClasses(ctx, req.token)
			logIfFailed("classes", err)
		},
		func() {
			var err error
			sections, err = h.client.ListSections(ctx, req.token)
			logIfFailed("sections", err)
		},
	)
	return Render(c, admin.StudentDetail(req.page, *student, newAdminClassNames(classes, sections)))
}

// adminDetailError answers a failed record lookup: 404 for a record that isn't there or belongs to
// another school, 502 when the gateway failed.
func (h *PageHandler) adminDetailError(c *fiber.Ctx, req adminRequest, activeID string, err error) error {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		c.Status(fiber.StatusNotFound)
		return Render(c, admin.RecordUnavailable(req.page, activeID, i18n.T(req.page.Lang, "admin.record.notFound")))
	}
	log.Printf("[admin] fetch %s record: %v", activeID, err)
	c.Status(fiber.StatusBadGateway)
	return Render(c, admin.RecordUnavailable(req.page, activeID, i18n.T(req.page.Lang, "admin.unavailable")))
}

// parseBirthDate reads an optional YYYY-MM-DD form field.
func parseBirthDate(raw string) (*time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return nil, false
	}
	return &parsed, true
}

// adminFormFailure answers a rejected or failed form submit. The form stays open with the message in
// its error slot, so htmx needs a 200 to swap it; a storage failure's details stay in the log.
func adminFormFailure(c *fiber.Ctx, lang string, action string, err error) error {
	if message, ok := client.ValidationMessage(err); ok {
		return Render(c, admin.FormError(message))
	}
	log.Printf("[admin] %s: %v", action, err)
	return Render(c, admin.FormError(i18n.T(lang, "admin.saveFailed")))
}

// redirectAfterSave sends the browser to path, through htmx when the form was submitted by it.
func redirectAfterSave(c *fiber.Ctx, path string) error {
	if c.Get("HX-Request") == "true" {
		c.Set("HX-Redirect", path)
		return c.SendStatus(fiber.StatusOK)
	}
	return c.Redirect(path, fiber.StatusSeeOther)
}

// AdminCreateStudent @Description Admits a new student
// @Router /admin/students [post]
func (h *PageHandler) AdminCreateStudent(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	birthDate, ok := parseBirthDate(c.FormValue("date_of_birth"))
	if !ok {
		return Render(c, admin.FormError(i18n.T(lang, "admin.form.invalidDate")))
	}
	admission := domain.AdmitStudentRequest{
		FirstName:        strings.TrimSpace(c.FormValue("first_name")),
		LastName:         strings.TrimSpace(c.FormValue("last_name")),
		Gender:           strings.TrimSpace(c.FormValue("gender")),
		DateOfBirth:      birthDate,
		GuardianName:     strings.TrimSpace(c.FormValue("guardian_name")),
		GuardianEmail:    strings.TrimSpace(c.FormValue("guardian_email")),
		GuardianPhone:    strings.TrimSpace(c.FormValue("guardian_phone")),
		GuardianRelation: strings.TrimSpace(c.FormValue("guardian_relation")),
	}
	if admission.FirstName == "" || admission.LastName == "" {
		return Render(c, admin.FormError(i18n.T(lang, "admin.form.nameRequired")))
	}
	// The form's single picker sends "classID|sectionID", with no section for a class-only choice.
	admission.ClassID, admission.SectionID, _ = strings.Cut(c.FormValue("placement"), "|")

	student, err := h.client.AdmitStudent(ctx, token, admission)
	if err != nil {
		return adminFormFailure(c, lang, "admit student", err)
	}
	return redirectAfterSave(c, "/admin/students/"+student.ID)
}

// staffFilterFromQuery reads the directory's search, filter and page parameters.
func staffFilterFromQuery(c *fiber.Ctx) domain.StaffFilter {
	return domain.StaffFilter{
		Query:    strings.TrimSpace(c.Query("q")),
		Status:   c.Query("status"),
		Page:     c.QueryInt("page", 1),
		PageSize: adminPageSize,
	}
}

// subjectNames indexes the subject catalog for showing staff assignments.
func subjectNames(subjects []domain.Subject) map[string]string {
	names := make(map[string]string, len(subjects))
	for _, subject := range subjects {
		names[subject.ID] = subject.Name
	}
	return names
}

// AdminTeachers @Description Renders the staff directory
// @Router /admin/teachers [get]
func (h *PageHandler) AdminTeachers(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	filter := staffFilterFromQuery(c)
	data := admin.TeachersData{Filter: filter}
	var subjects []domain.Subject
	fetchAll(
		func() {
			var err error
			data.Stats, err = h.client.GetStaffStats(ctx, req.token)
			logIfFailed("staff stats", err)
		},
		func() {
			var err error
			data.Page, err = h.client.ListStaff(ctx, req.token, filter)
			logIfFailed("staff", err)
		},
		func() {
			var err error
			subjects, err = h.client.ListSubjects(ctx, req.token)
			logIfFailed("subjects", err)
		},
	)
	data.Subjects = subjectNames(subjects)
	return Render(c, admin.Teachers(req.page, data))
}

// AdminTeachersTable @Description Renders the staff directory's table for search, filter and paging
// @Router /admin/teachers/table [get]
func (h *PageHandler) AdminTeachersTable(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	filter := staffFilterFromQuery(c)
	var page *domain.StaffPage
	var subjects []domain.Subject
	fetchAll(
		func() {
			var err error
			page, err = h.client.ListStaff(ctx, token, filter)
			logIfFailed("staff", err)
		},
		func() {
			var err error
			subjects, err = h.client.ListSubjects(ctx, token)
			logIfFailed("subjects", err)
		},
	)
	return Render(c, admin.TeachersTable(lang, page, filter, subjectNames(subjects)))
}

// AdminTeacherDetail @Description Renders one staff member's record
// @Router /admin/teachers/{id} [get]
func (h *PageHandler) AdminTeacherDetail(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	staff, err := h.client.GetStaff(ctx, req.token, c.Params("id"))
	if err != nil {
		return h.adminDetailError(c, req, "teachers", err)
	}
	subjects, err := h.client.ListSubjects(ctx, req.token)
	logIfFailed("subjects", err)
	return Render(c, admin.TeacherDetail(req.page, *staff, subjectNames(subjects), c.Query("login") == "failed"))
}

// AdminCreateTeacher @Description Adds a staff member and, unless declined, invites them to sign in
// @Router /admin/teachers [post]
func (h *PageHandler) AdminCreateTeacher(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	request := domain.CreateStaffRequest{
		FirstName:   strings.TrimSpace(c.FormValue("first_name")),
		LastName:    strings.TrimSpace(c.FormValue("last_name")),
		Email:       strings.ToLower(strings.TrimSpace(c.FormValue("email"))),
		Phone:       strings.TrimSpace(c.FormValue("phone")),
		Department:  strings.TrimSpace(c.FormValue("department")),
		Designation: strings.TrimSpace(c.FormValue("designation")),
		Role:        "TEACHER",
	}
	if request.FirstName == "" || request.LastName == "" {
		return Render(c, admin.FormError(i18n.T(lang, "admin.form.nameRequired")))
	}
	if request.Email == "" {
		return Render(c, admin.FormError(i18n.T(lang, "admin.form.emailRequired")))
	}

	staff, err := h.client.CreateStaff(ctx, token, request)
	if err != nil {
		return adminFormFailure(c, lang, "create staff", err)
	}

	target := "/admin/teachers/" + staff.ID
	if c.FormValue("invite") == "true" {
		// The staff record exists now, so a login failure doesn't undo it: the detail page explains
		// that the invitation is still outstanding.
		if err := h.inviteTeacher(ctx, token, staff, request); err != nil {
			log.Printf("[admin] invite staff %s: %v", staff.ID, err)
			target += "?login=failed"
		}
	}
	return redirectAfterSave(c, target)
}

// inviteTeacher creates the teacher's login, links it to their staff record so the teacher portal can
// find them, and emails them a link to set a password.
func (h *PageHandler) inviteTeacher(ctx context.Context, token string, staff *domain.StaffMember, request domain.CreateStaffRequest) error {
	user, err := h.client.ProvisionUser(ctx, token, domain.ProvisionUserRequest{
		Username:  request.Email,
		Email:     request.Email,
		FirstName: request.FirstName,
		LastName:  request.LastName,
		Role:      request.Role,
	})
	if err != nil {
		return fmt.Errorf("failed to create login: %w", err)
	}
	if err := h.client.LinkStaffUser(ctx, token, staff.ID, user.ExternalID); err != nil {
		return fmt.Errorf("failed to link login: %w", err)
	}
	if err := h.client.SendPasswordSetup(ctx, token, user.ID); err != nil {
		return fmt.Errorf("failed to send invitation: %w", err)
	}
	return nil
}

// AdminClasses @Description Renders classes and sections with their enrollment
// @Router /admin/classes [get]
func (h *PageHandler) AdminClasses(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	var data admin.ClassesData
	var classesErr, sectionsErr error
	fetchAll(
		func() {
			data.Classes, classesErr = h.client.ListClasses(ctx, req.token)
			logIfFailed("classes", classesErr)
		},
		func() {
			data.Sections, sectionsErr = h.client.ListSections(ctx, req.token)
			logIfFailed("sections", sectionsErr)
		},
		func() {
			var err error
			data.Stats, err = h.client.GetStudentStats(ctx, req.token)
			logIfFailed("student stats", err)
		},
		func() {
			var err error
			data.Teachers, err = h.client.ListTeachers(ctx, req.token)
			logIfFailed("teachers", err)
		},
	)
	data.Loaded = classesErr == nil && sectionsErr == nil
	return Render(c, admin.Classes(req.page, data))
}

// AdminCreateClass @Description Creates a grade class
// @Router /admin/classes [post]
func (h *PageHandler) AdminCreateClass(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	gradeLevel, err := strconv.Atoi(strings.TrimSpace(c.FormValue("grade_level")))
	if err != nil {
		return Render(c, admin.FormError(i18n.T(lang, "admin.form.invalidNumber")))
	}
	err = h.client.CreateClass(ctx, token, domain.CreateClassRequest{
		Name:        strings.TrimSpace(c.FormValue("name")),
		Code:        strings.TrimSpace(c.FormValue("code")),
		GradeLevel:  gradeLevel,
		Description: strings.TrimSpace(c.FormValue("description")),
	})
	if err != nil {
		return adminFormFailure(c, lang, "create class", err)
	}
	return redirectAfterSave(c, "/admin/classes")
}

// AdminCreateSection @Description Creates a class section
// @Router /admin/sections [post]
func (h *PageHandler) AdminCreateSection(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)

	capacity, err := strconv.Atoi(strings.TrimSpace(c.FormValue("capacity")))
	if err != nil {
		return Render(c, admin.FormError(i18n.T(lang, "admin.form.invalidNumber")))
	}
	err = h.client.CreateSection(ctx, token, domain.CreateSectionRequest{
		ClassID:       c.FormValue("class_id"),
		Name:          strings.TrimSpace(c.FormValue("name")),
		Capacity:      capacity,
		RoomNumber:    strings.TrimSpace(c.FormValue("room_number")),
		HeadTeacherID: c.FormValue("head_teacher_id"),
	})
	if err != nil {
		return adminFormFailure(c, lang, "create section", err)
	}
	return redirectAfterSave(c, "/admin/classes")
}

// AdminAttendance @Description Renders one day's attendance across the school
// @Router /admin/attendance [get]
func (h *PageHandler) AdminAttendance(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	date := time.Now().In(req.schoolLocation()).Format("2006-01-02")
	if requested := c.Query("date"); requested != "" {
		if _, err := time.Parse("2006-01-02", requested); err == nil {
			date = requested
		}
	}

	data := admin.AttendanceData{Date: date}
	fetchAll(
		func() {
			var err error
			data.Summary, err = h.client.GetSchoolAttendance(ctx, req.token, date)
			logIfFailed("attendance", err)
		},
		func() {
			var err error
			data.Classes, err = h.client.ListClasses(ctx, req.token)
			logIfFailed("classes", err)
		},
		func() {
			var err error
			data.Sections, err = h.client.ListSections(ctx, req.token)
			logIfFailed("sections", err)
		},
		func() {
			var err error
			data.Stats, err = h.client.GetStudentStats(ctx, req.token)
			logIfFailed("student stats", err)
		},
	)
	return Render(c, admin.Attendance(req.page, data))
}

// AdminSettings @Description Renders the school's own settings
// @Router /admin/settings [get]
func (h *PageHandler) AdminSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	req := h.loadAdmin(ctx, c)

	// Settings forms are useless without the current values: blank fields would look like real data.
	if req.school == nil {
		c.Status(fiber.StatusBadGateway)
		return Render(c, admin.RecordUnavailable(req.page, "settings", i18n.T(req.page.Lang, "admin.unavailable")))
	}

	data := admin.SettingsData{School: *req.school, SMTP: h.loadSchoolSMTP(ctx, req.token)}
	year, err := h.client.GetActiveAcademicYear(ctx, req.token)
	var apiErr *client.APIError
	switch {
	case err == nil:
		data.Year = year
		terms, termsErr := h.client.ListAcademicTerms(ctx, req.token, year.ID)
		logIfFailed("academic terms", termsErr)
		data.TermsLoaded = termsErr == nil
		data.Terms = terms
	case errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
		// No active year yet is a normal state for a new school.
		data.TermsLoaded = true
	default:
		logIfFailed("academic year", err)
	}
	return Render(c, admin.Settings(req.page, data))
}

// settingsFormValue returns a pointer to a trimmed form value for a partial update.
func settingsFormValue(c *fiber.Ctx, field string) *string {
	value := strings.TrimSpace(c.FormValue(field))
	return &value
}

// AdminUpdateSettings @Description Saves one section of the school's settings
// @Router /admin/settings [put]
func (h *PageHandler) AdminUpdateSettings(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	tenantID, _ := c.Locals("tenantID").(string)

	var update domain.TenantSettingsUpdate
	switch c.FormValue("section") {
	case "profile":
		update.Name = settingsFormValue(c, "name")
		update.Email = settingsFormValue(c, "email")
		update.Phone = settingsFormValue(c, "phone")
		update.Address = settingsFormValue(c, "address")
		update.RegistrationNo = settingsFormValue(c, "registration_number")
	case "branding":
		update.PrimaryColor = settingsFormValue(c, "primary_color")
		update.AccentColor = settingsFormValue(c, "accent_color")
		update.SchoolMotto = settingsFormValue(c, "school_motto")
	case "regional":
		update.Country = settingsFormValue(c, "country")
		update.Currency = settingsFormValue(c, "currency")
		update.Timezone = settingsFormValue(c, "timezone")
		update.DefaultLanguage = settingsFormValue(c, "default_language")
	case "policies":
		require2FA := c.FormValue("require_staff_2fa") == "true"
		selfRegistration := c.FormValue("parent_self_registration") == "true"
		update.RequireStaff2FA = &require2FA
		update.ParentSelfRegistration = &selfRegistration
	default:
		return c.Status(fiber.StatusBadRequest).SendString("unknown settings section")
	}

	if _, err := h.client.UpdateMySchool(ctx, token, tenantID, update); err != nil {
		if message, ok := client.ValidationMessage(err); ok {
			return Render(c, admin.SettingsToast(false, message))
		}
		log.Printf("[admin] update settings: %v", err)
		return Render(c, admin.SettingsToast(false, i18n.T(lang, "admin.saveFailed")))
	}
	return Render(c, admin.SettingsToast(true, i18n.T(lang, "admin.settings.saved")))
}

// allowedLogoTypes are the logo formats accepted, by sniffed content. SVG is left out because it can
// carry scripts and would be served from the school's own origin.
var allowedLogoTypes = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}

var logoNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9]+`)

// AdminUploadLogo @Description Uploads a new school logo and saves it to the school's branding
// @Router /admin/settings/logo [post]
func (h *PageHandler) AdminUploadLogo(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	tenantID, _ := c.Locals("tenantID").(string)

	currentLogo := ""
	if school, err := h.client.GetMySchool(ctx, token, tenantID); err == nil && school != nil {
		currentLogo = school.SafeLogoURL()
	}

	header, err := c.FormFile("logo")
	if err != nil {
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.settings.logoRequired")))
	}
	if header.Size > maxLogoUploadBytes {
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.settings.logoTooLarge")))
	}
	file, err := header.Open()
	if err != nil {
		log.Printf("[admin] open logo upload: %v", err)
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.saveFailed")))
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxLogoUploadBytes+1))
	if err != nil || len(data) > maxLogoUploadBytes {
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.settings.logoTooLarge")))
	}

	contentType := http.DetectContentType(data)
	extension, allowed := allowedLogoTypes[contentType]
	if !allowed {
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.settings.logoType")))
	}

	baseName := strings.TrimSuffix(header.Filename, extensionOf(header.Filename))
	fileName := strings.Trim(logoNameSanitizer.ReplaceAllString(baseName, "-"), "-")
	if fileName == "" {
		fileName = "logo"
	}
	asset, err := h.client.UploadPublicImage(ctx, token, fileName+extension, contentType, data)
	if err != nil {
		log.Printf("[admin] upload logo: %v", err)
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.saveFailed")))
	}
	if _, err := h.client.UpdateMySchool(ctx, token, tenantID, domain.TenantSettingsUpdate{LogoURL: &asset.URL}); err != nil {
		if message, ok := client.ValidationMessage(err); ok {
			return Render(c, admin.SchoolLogoError(lang, currentLogo, message))
		}
		log.Printf("[admin] save logo: %v", err)
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.saveFailed")))
	}
	return Render(c, admin.SchoolLogoSaved(lang, asset.URL, i18n.T(lang, "admin.settings.logoSaved")))
}

// AdminDeleteLogo @Summary Removes the school's custom logo
// @Description Removes the custom logo URL from the school's branding configuration
// @Tags SchoolAdmin
// @Produce text/html
// @Security BearerAuth
// @Success 200 {string} string "Rendered SchoolLogoSaved template"
// @Failure 400 {string} string "Validation failure"
// @Failure 500 {string} string "Server failure"
// @Router /admin/settings/logo [delete]
func (h *PageHandler) AdminDeleteLogo(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 10*time.Second)
	defer cancel()
	lang, _, _ := h.getLangAndUser(c)
	token, _ := c.Locals("token").(string)
	tenantID, _ := c.Locals("tenantID").(string)

	currentLogo := ""
	if school, err := h.client.GetMySchool(ctx, token, tenantID); err == nil && school != nil {
		currentLogo = school.SafeLogoURL()
	}

	emptyLogo := ""
	if _, err := h.client.UpdateMySchool(ctx, token, tenantID, domain.TenantSettingsUpdate{LogoURL: &emptyLogo}); err != nil {
		if message, ok := client.ValidationMessage(err); ok {
			return Render(c, admin.SchoolLogoError(lang, currentLogo, message))
		}
		log.Printf("[admin] delete logo: %v", err)
		return Render(c, admin.SchoolLogoError(lang, currentLogo, i18n.T(lang, "admin.saveFailed")))
	}
	return Render(c, admin.SchoolLogoSaved(lang, "", i18n.T(lang, "admin.settings.logoRemoved")))
}

// extensionOf returns a file name's extension, including its dot.
func extensionOf(name string) string {
	if index := strings.LastIndex(name, "."); index >= 0 {
		return name[index:]
	}
	return ""
}
