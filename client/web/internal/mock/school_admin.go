package mock

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// School admin endpoints for offline UI development. Reads answer from a small fixed school; writes
// echo what was sent, except school settings, which persist in memory so the settings page behaves.

var (
	mockSchoolMu sync.Mutex
	mockSchool   = domain.SchoolTenant{
		ID: "tenant-greenwood-uuid-001", Name: "Greenwood International School", Subdomain: "greenwood", Email: "office@greenwood.edu",
		Phone: "+855 12 345 678", Address: "12 Norodom Blvd, Phnom Penh", Status: "ACTIVE", PlanID: "growth",
		Quota:    domain.TenantQuota{MaxStudents: 1500, MaxTeachers: 100, MaxStorageMB: 50000},
		Branding: domain.TenantBranding{PrimaryColor: "#2563EB", AccentColor: "#3B82F6"},
		Regional: domain.TenantRegional{Country: "KH", Currency: "USD", Timezone: "Asia/Phnom_Penh", DefaultLanguage: "en"},
	}
	mockClasses  = []domain.GradeClass{{ID: "cls-10", Name: "Grade 10", Code: "G10", GradeLevel: 10}, {ID: "cls-11", Name: "Grade 11", Code: "G11", GradeLevel: 11}}
	mockSections = []domain.Section{
		{ID: "sec-10a", ClassID: "cls-10", Name: "Section A", Capacity: 30, RoomNumber: "201", HeadTeacherID: "staff-1"},
		{ID: "sec-11a", ClassID: "cls-11", Name: "Section A", Capacity: 28, RoomNumber: "305", HeadTeacherID: "staff-2"},
	}
	mockSubjects = []domain.Subject{
		{ID: "sub-math", Code: "MTH", Name: "Mathematics", NameKm: "គណិតវិទ្យា"},
		{ID: "sub-phy", Code: "PHY", Name: "Physics"},
		// Long codes and names like real data, so the 390 px check sees a subject table as wide as a school's.
		{ID: "sub-cs", Code: "CS-101", Name: "Computer Science & Coding", NameKm: "វិទ្យាសាស្ត្រកុំព្យូទ័រ"},
		{ID: "sub-ent", Code: "ENT-101", Name: "Entrepreneurship & Microeconomics", NameKm: "សហគ្រិនភាព និងមីក្រូសេដ្ឋកិច្ច"},
		// Archived: only the academic setup page lists it (?archived=include), under "Archived".
		{ID: "sub-geo", Code: "GEO-OLD", Name: "Geography & Environmental Studies", NameKm: "ភូមិវិទ្យា និងបរិស្ថាន", ArchivedAt: &mockArchivedAt},
	}
	mockArchivedAt = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	mockStudents   = []domain.Student{
		{ID: "stu-1", AdmissionNumber: "ADM-2026-001", FirstName: "Alex", LastName: "Morgan", Gender: "MALE", ClassID: "cls-10", SectionID: "sec-10a", GuardianName: "Mary Morgan", GuardianEmail: "mary@example.com", Status: "ENROLLED"},
		{ID: "stu-2", AdmissionNumber: "ADM-2026-002", FirstName: "Sophia", LastName: "Lauren", Gender: "FEMALE", ClassID: "cls-11", SectionID: "sec-11a", GuardianName: "David Lauren", Status: "ENROLLED"},
		{ID: "stu-3", AdmissionNumber: "ADM-2026-003", FirstName: "Ethan", LastName: "Kim", Gender: "MALE", ClassID: "cls-10", SectionID: "sec-10a", GuardianName: "Grace Kim", Status: "SUSPENDED"},
	}
	mockStaff = []domain.StaffMember{
		{ID: "staff-1", EmployeeCode: "EMP-001", FirstName: "Sarah", LastName: "Jenkins", Email: "sarah@greenwood.edu", Department: "Science", Designation: "Senior Teacher", Role: "TEACHER", Status: "ACTIVE", SubjectIDs: []string{"sub-phy"}},
		{ID: "staff-2", EmployeeCode: "EMP-002", FirstName: "Michael", LastName: "Chen", Email: "michael@greenwood.edu", Department: "Mathematics", Designation: "Teacher", Role: "TEACHER", Status: "ACTIVE", SubjectIDs: []string{"sub-math"}},
	}
)

// schoolAdminWritePaths are the endpoints the school admin pages write to.
var schoolAdminWritePaths = []string{"/tenants/me", "/admissions", "/staff", "/auth/users", "/academic/classes", "/academic/sections", "/academic/years", "/academic/terms", "/academic/subjects", "/academic/timetable/periods", "/academic/curriculum/mappings", "/academic/timetable/slots", "/assets/upload"}

// isSchoolAdminPath reports whether path is one of the endpoints the school admin pages write to.
func isSchoolAdminPath(path string) bool {
	path = strings.TrimPrefix(path, "/api/v1")
	for _, prefix := range schoolAdminWritePaths {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

func writeMockData(w http.ResponseWriter, status int, data any, meta any) {
	body := map[string]any{"success": true, "data": data}
	if meta != nil {
		body["meta"] = meta
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeMockNotFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": "not found"})
}

func echoMockBody(w http.ResponseWriter, r *http.Request, id string) {
	created := map[string]any{}
	_ = json.NewDecoder(r.Body).Decode(&created)
	created["id"] = id
	writeMockData(w, http.StatusCreated, created, nil)
}

// serveSchoolAdmin answers the endpoints the school admin pages use, reporting whether it did.
func serveSchoolAdmin(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimPrefix(strings.TrimSuffix(r.URL.Path, "/"), "/api/v1")
	get, post := r.Method == http.MethodGet, r.Method == http.MethodPost

	switch {
	case path == "/tenants/me" && get:
		mockSchoolMu.Lock()
		defer mockSchoolMu.Unlock()
		writeMockData(w, http.StatusOK, mockSchool, nil)
	case path == "/tenants/me" && r.Method == http.MethodPatch:
		updateMockSchool(w, r)

	case path == "/students" && get:
		writeMockData(w, http.StatusOK, mockStudents, domain.PageMeta{Total: len(mockStudents), Page: 1, PageSize: 20, TotalPages: 1})
	case path == "/students/stats" && get:
		writeMockData(w, http.StatusOK, domain.StudentStats{
			Total: 3, Active: 3, ByStatus: map[string]int{"ENROLLED": 2, "SUSPENDED": 1},
			Sections: []domain.SectionEnrollment{{ClassID: "cls-10", SectionID: "sec-10a", Count: 2}, {ClassID: "cls-11", SectionID: "sec-11a", Count: 1}},
		}, nil)
	case strings.HasPrefix(path, "/students/") && get:
		for _, student := range mockStudents {
			if student.ID == strings.TrimPrefix(path, "/students/") {
				writeMockData(w, http.StatusOK, student, nil)
				return true
			}
		}
		writeMockNotFound(w)
	case path == "/admissions" && post:
		echoMockBody(w, r, mockStudents[0].ID)

	case path == "/staff" && get:
		if r.URL.Query().Get("page") == "" {
			writeMockData(w, http.StatusOK, mockStaff, nil)
			return true
		}
		writeMockData(w, http.StatusOK, mockStaff, domain.PageMeta{Total: len(mockStaff), Page: 1, PageSize: 20, TotalPages: 1})
	case path == "/staff/stats" && get:
		writeMockData(w, http.StatusOK, domain.StaffStats{Total: 2, ByStatus: map[string]int{"ACTIVE": 2}, ByRole: map[string]int{"TEACHER": 2}, DepartmentCount: 2}, nil)
	case strings.HasPrefix(path, "/staff/") && get:
		for _, staff := range mockStaff {
			if staff.ID == strings.TrimPrefix(path, "/staff/") {
				writeMockData(w, http.StatusOK, staff, nil)
				return true
			}
		}
		writeMockNotFound(w)
	case path == "/staff" && post:
		echoMockBody(w, r, mockStaff[0].ID)
	case strings.HasPrefix(path, "/staff/") && r.Method == http.MethodPut:
		writeMockData(w, http.StatusOK, mockStaff[0], nil)

	case path == "/auth/users" && post:
		writeMockData(w, http.StatusCreated, domain.ProvisionedUser{ID: "mock-new-user", ExternalID: "mock-new-user-idp"}, nil)
	case strings.HasPrefix(path, "/auth/users/") && strings.HasSuffix(path, "/password-reset") && post:
		writeMockData(w, http.StatusAccepted, map[string]string{"message": "A password reset link has been emailed to the user."}, nil)
	case path == "/auth/audit-logs" && get:
		allLogs := []domain.AuditLog{
			{ID: "log-1", TenantID: "greenwood", Username: "sarah.teacher", Action: "USER_LOGIN", Resource: "auth/token", IPAddress: "192.168.1.42", UserAgent: "Mozilla/5.0", Timestamp: time.Now().Add(-2 * time.Minute)},
			{ID: "log-2", TenantID: "greenwood", Username: "gateway-proxy", Action: "ROUTE_DISPATCH", Resource: "api/v1/auth/me", IPAddress: "10.0.0.1", UserAgent: "Gateway/1.0", Timestamp: time.Now().Add(-5 * time.Minute)},
			{ID: "log-3", TenantID: "system", Username: "tenant-service", Action: "SUBDOMAIN_RESOLVED", Resource: "tenants/greenwood", IPAddress: "127.0.0.1", Timestamp: time.Now().Add(-8 * time.Minute)},
			{ID: "log-4", TenantID: "oakridge", Username: "principal@oakridge.edu", Action: "LOGIN_FAILED", Resource: "auth/login", IPAddress: "203.0.113.195", UserAgent: "Chrome/120", Timestamp: time.Now().Add(-14 * time.Minute)},
			{ID: "log-5", TenantID: "system", Username: "cron-scheduler", Action: "DB_SNAPSHOT_COMPLETED", Resource: "db/backup", IPAddress: "127.0.0.1", Timestamp: time.Now().Add(-25 * time.Minute)},
			{ID: "log-6", TenantID: "system", Username: "superadmin", Action: "SETTINGS_UPDATED", Resource: "platform/settings", IPAddress: "192.168.1.10", Timestamp: time.Now().Add(-42 * time.Minute)},
			{ID: "log-7", TenantID: "greenwood", Username: "michael.chen", Action: "MFA_ENABLED", Resource: "auth/mfa", IPAddress: "192.168.1.45", Timestamp: time.Now().Add(-1 * time.Hour)},
			{ID: "log-8", TenantID: "oakridge", Username: "admin@oakridge.edu", Action: "ROLE_ASSIGNED", Resource: "auth/roles", IPAddress: "203.0.113.195", Timestamp: time.Now().Add(-2 * time.Hour)},
		}
		tenantQuery := r.URL.Query().Get("tenant_id")
		var filtered []domain.AuditLog
		for _, l := range allLogs {
			if tenantQuery == "" || tenantQuery == "all" || l.TenantID == tenantQuery {
				filtered = append(filtered, l)
			}
		}
		writeMockData(w, http.StatusOK, filtered, domain.PageMeta{
			Total:      len(filtered),
			Page:       1,
			PageSize:   20,
			TotalPages: 1,
		})

	case path == "/academic/classes" && get:
		writeMockData(w, http.StatusOK, mockClasses, nil)
	case path == "/academic/sections" && get:
		writeMockData(w, http.StatusOK, mockSections, nil)
	case path == "/academic/classes" && post:
		echoMockBody(w, r, "cls-new")
	case path == "/academic/sections" && post:
		echoMockBody(w, r, "sec-new")
	case path == "/academic/subjects" && get:
		writeMockData(w, http.StatusOK, mockSubjectList(r.URL.Query().Get("archived") == "include"), nil)
	case strings.HasPrefix(path, "/academic/subjects/") && (strings.HasSuffix(path, "/archive") || strings.HasSuffix(path, "/restore")) && post:
		writeMockData(w, http.StatusOK, mockSubjects[0], nil)
	case path == "/academic/subjects" && post:
		echoMockBody(w, r, "sub-new")
	case path == "/academic/years" && get:
		writeMockData(w, http.StatusOK, []domain.AcademicYear{
			{ID: "year-1", Name: "2026-2027", IsCurrent: true, StartDate: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2027, 5, 28, 0, 0, 0, 0, time.UTC)},
			{ID: "year-0", Name: "2025-2026", StartDate: time.Date(2025, 8, 20, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 5, 29, 0, 0, 0, 0, time.UTC)},
		}, nil)
	case path == "/academic/years" && post:
		echoMockBody(w, r, "year-new")
	case path == "/academic/terms" && post:
		echoMockBody(w, r, "term-new")
	case strings.HasPrefix(path, "/academic/years/") && strings.HasSuffix(path, "/set-active") && post:
		writeMockData(w, http.StatusOK, nil, nil)
	case r.Method == http.MethodPut && (strings.HasPrefix(path, "/academic/years/") || strings.HasPrefix(path, "/academic/terms/") || strings.HasPrefix(path, "/academic/subjects/")):
		saved := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&saved)
		saved["id"] = path[strings.LastIndex(path, "/")+1:]
		writeMockData(w, http.StatusOK, saved, nil)
	case path == "/academic/years/active" && get:
		writeMockData(w, http.StatusOK, domain.AcademicYear{ID: "year-1", Name: "2026-2027", IsCurrent: true, StartDate: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2027, 5, 28, 0, 0, 0, 0, time.UTC)}, nil)
	case path == "/academic/terms" && get:
		writeMockData(w, http.StatusOK, []domain.AcademicTerm{{ID: "term-1", Name: "Semester 1", IsCurrent: true, StartDate: time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC), EndDate: time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)}}, nil)

	case path == "/attendance/summary" && get:
		writeMockData(w, http.StatusOK, domain.SchoolAttendance{
			Date:     r.URL.Query().Get("date"),
			Total:    domain.AttendanceSummary{TotalStudents: 2, PresentCount: 1, LateCount: 1, AttendancePercentage: 100},
			Sections: []domain.AttendanceSummary{{ClassID: "cls-10", SectionID: "sec-10a", TotalStudents: 2, PresentCount: 1, LateCount: 1, AttendancePercentage: 100}},
		}, nil)
	case path == "/finance-reports/collection-summary" && get:
		writeMockData(w, http.StatusOK, domain.CollectionSummary{TotalInvoiced: 60000, TotalCollected: 42500, TotalOutstanding: 17500, InvoiceCount: 120, PaymentCount: 95}, nil)
	case path == "/assets/upload" && post:
		writeMockData(w, http.StatusCreated, domain.UploadedAsset{URL: "/api/v1/assets/public/tenant-greenwood-uuid-001/branding/logo.png"}, nil)
	default:
		return false
	}
	return true
}

// mockSubjectList is the subject list as the academic service answers it: archived subjects only
// when asked for.
func mockSubjectList(withArchived bool) []domain.Subject {
	if withArchived {
		return mockSubjects
	}
	active := make([]domain.Subject, 0, len(mockSubjects))
	for _, subject := range mockSubjects {
		if subject.ArchivedAt == nil {
			active = append(active, subject)
		}
	}
	return active
}

// updateMockSchool applies a partial settings change to the in-memory school.
func updateMockSchool(w http.ResponseWriter, r *http.Request) {
	var update domain.TenantSettingsUpdate
	if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mockSchoolMu.Lock()
	defer mockSchoolMu.Unlock()
	for target, value := range map[*string]*string{
		&mockSchool.Name: update.Name, &mockSchool.Email: update.Email, &mockSchool.Phone: update.Phone, &mockSchool.Address: update.Address,
		&mockSchool.RegistrationNo: update.RegistrationNo, &mockSchool.Branding.LogoURL: update.LogoURL,
		&mockSchool.Branding.PrimaryColor: update.PrimaryColor, &mockSchool.Branding.AccentColor: update.AccentColor,
		&mockSchool.Branding.SchoolMotto: update.SchoolMotto, &mockSchool.Regional.Country: update.Country,
		&mockSchool.Regional.Currency: update.Currency, &mockSchool.Regional.Timezone: update.Timezone,
		&mockSchool.Regional.DefaultLanguage: update.DefaultLanguage,
	} {
		if value != nil {
			*target = *value
		}
	}
	if update.RequireStaff2FA != nil {
		mockSchool.Policies.RequireStaff2FA = *update.RequireStaff2FA
	}
	if update.ParentSelfRegistration != nil {
		mockSchool.Policies.ParentSelfRegistration = *update.ParentSelfRegistration
	}
	writeMockData(w, http.StatusOK, mockSchool, nil)
}
