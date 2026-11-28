package member_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/service"
)

// portalStudentKeys is the C-04 allow-list (api-contract 2.6), sorted.
var portalStudentKeys = []string{
	"admission_number", "class_name", "date_of_birth", "first_name", "gender", "id",
	"last_name", "photo_url", "roll_number", "section_name", "status",
}

// excludedPortalKeys must never appear in a portal profile response (C-04, api-contract 2.6).
var excludedPortalKeys = []string{
	"kyc_documents", "medical_notes", "address", "previous_school", "transfer_certificate_no",
	"withdrawal_reason", "user_id", "guardian_name", "guardian_email", "guardian_phone",
	"guardian_relation", "guardians", "school_id", "created_at", "updated_at", "withdrawn_at",
	"enrollment_date", "academic_year_id", "blood_group", "nationality", "native_language",
	"class_id", "section_id",
}

// sensitiveValues are stored on the seeded student; none may reach a portal response body.
var sensitiveValues = []string{
	"https://files.example/kyc/passport.pdf", "Severe peanut allergy", "12 Secret Street",
	"Old Hill School", "TC-9981", "family relocation", "kc-user-sensitive-student",
	"guardian.private@example.com", "+855-12-000-111", "Hidden Guardian", "Co-Guardian",
}

const (
	otherSchoolID        = "tenant-riverside-uuid-002"
	sensitiveStudentID   = "std-sensitive-1"
	sensitiveStudentUser = "kc-user-sensitive-student"
	sensitiveParentUser  = "kc-user-sensitive-parent"
)

// seedSensitiveStudent stores a student with every excluded field filled and links it to a guardian.
func seedSensitiveStudent(t *testing.T, repo *mockMemberRepository) *domain.Student {
	t.Helper()
	ctx := context.Background()
	dob := time.Date(2014, time.March, 9, 0, 0, 0, 0, time.UTC)
	withdrawn := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	enrolled := time.Date(2024, time.August, 1, 0, 0, 0, 0, time.UTC)
	student := &domain.Student{
		ID:                    sensitiveStudentID,
		SchoolID:              testSchoolID,
		UserID:                sensitiveStudentUser,
		AdmissionNumber:       "ADM-0042",
		AcademicYearID:        "ay-2026",
		EnrollmentDate:        &enrolled,
		FirstName:             "Dara",
		LastName:              "Sok",
		Gender:                "MALE",
		DateOfBirth:           &dob,
		BloodGroup:            "O+",
		Nationality:           "Cambodian",
		NativeLanguage:        "Khmer",
		PhotoURL:              "https://files.example/photos/dara.jpg",
		ClassID:               "cls-g5",
		ClassName:             "Grade 5",
		SectionID:             "sec-5a",
		SectionName:           "A",
		RollNumber:            12,
		Address:               "12 Secret Street",
		MedicalNotes:          "Severe peanut allergy",
		PreviousSchool:        "Old Hill School",
		KYCDocuments:          []domain.KYCDocument{{ID: "kyc-1", Type: "PASSPORT", FileName: "passport.pdf", FileURL: "https://files.example/kyc/passport.pdf"}},
		GuardianName:          "Hidden Guardian",
		GuardianEmail:         "guardian.private@example.com",
		GuardianPhone:         "+855-12-000-111",
		GuardianRelation:      "MOTHER",
		Guardians:             []*domain.Guardian{{ID: "grd-co", SchoolID: testSchoolID, FirstName: "Co-Guardian", LastName: "Sok", Email: "guardian.private@example.com"}},
		TransferCertificateNo: "TC-9981",
		WithdrawalReason:      "family relocation",
		WithdrawnAt:           &withdrawn,
		Status:                domain.StudentStatusEnrolled,
		CreatedAt:             time.Now(),
		UpdatedAt:             time.Now(),
	}
	if err := repo.CreateStudent(ctx, student); err != nil {
		t.Fatalf("seed student: %v", err)
	}
	guardian := &domain.Guardian{ID: "grd-sensitive", SchoolID: testSchoolID, UserID: sensitiveParentUser, FirstName: "Sophea", LastName: "Sok"}
	if err := repo.CreateGuardian(ctx, guardian); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{ID: "link-sensitive", SchoolID: testSchoolID, StudentID: student.ID, GuardianID: guardian.ID, IsPrimary: true}); err != nil {
		t.Fatalf("link guardian: %v", err)
	}
	return student
}

// setupPortalProfileApp mounts the portal and admin member routes behind the test identity middleware.
func setupPortalProfileApp(repo domain.MemberRepository) *fiber.App {
	app := fiber.New()
	app.Use(testIdentity)
	svc := newMemberServiceForTest(repo)
	api := app.Group("/api/v1")
	handler.NewPortalHTTPHandler(svc).RegisterRoutes(api)
	handler.NewMemberHTTPHandler(svc).RegisterRoutes(api)
	return app
}

type portalCall struct {
	path     string
	tenantID string
	userID   string
	role     string
}

func doPortalCall(t *testing.T, app *fiber.App, call portalCall) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("GET", call.path, nil)
	if call.tenantID != "" {
		req.Header.Set("X-Tenant-ID", call.tenantID)
	}
	req.Header.Set("X-User-ID", call.userID)
	req.Header.Set("X-User-Role", call.role)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("GET %s: %v", call.path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, body
}

// envelopeData returns the raw "data" member of the response envelope.
func envelopeData(t *testing.T, body []byte) json.RawMessage {
	t.Helper()
	var env struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode envelope: %v (body %s)", err, body)
	}
	if !env.Success {
		t.Fatalf("expected success envelope, got %s", body)
	}
	return env.Data
}

func sortedKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("decode object: %v (raw %s)", err, raw)
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func assertNoSensitiveData(t *testing.T, body []byte) {
	t.Helper()
	s := string(body)
	for _, k := range excludedPortalKeys {
		if strings.Contains(s, `"`+k+`"`) {
			t.Errorf("response contains excluded key %q: %s", k, s)
		}
	}
	for _, v := range sensitiveValues {
		if strings.Contains(s, v) {
			t.Errorf("response leaks sensitive value %q: %s", v, s)
		}
	}
}

// -------------------------------------------------------------
// Domain mapping
// -------------------------------------------------------------

func TestToPortalStudent(t *testing.T) {
	repo := newMockMemberRepository()
	full := seedSensitiveStudent(t, repo)

	tests := []struct {
		name string
		in   *domain.Student
		want domain.PortalStudent
	}{
		{
			name: "nil student gives the zero value",
			in:   nil,
			want: domain.PortalStudent{},
		},
		{
			name: "every field set copies only the allow-list",
			in:   full,
			want: domain.PortalStudent{
				ID: sensitiveStudentID, AdmissionNumber: "ADM-0042", FirstName: "Dara", LastName: "Sok",
				Gender: "MALE", DateOfBirth: "2014-03-09", ClassName: "Grade 5", SectionName: "A",
				RollNumber: "12", PhotoURL: "https://files.example/photos/dara.jpg", Status: "ENROLLED",
			},
		},
		{
			name: "missing date of birth and roll number become empty strings",
			in:   &domain.Student{ID: "s-2", FirstName: "Bopha", Status: domain.StudentStatusWithdrawn},
			want: domain.PortalStudent{ID: "s-2", FirstName: "Bopha", Status: "WITHDRAWN"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := domain.ToPortalStudent(tt.in)
			if got != tt.want {
				t.Errorf("ToPortalStudent() = %+v, want %+v", got, tt.want)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if keys := sortedKeys(t, raw); !reflect.DeepEqual(keys, portalStudentKeys) {
				t.Errorf("JSON keys = %v, want %v", keys, portalStudentKeys)
			}
			assertNoSensitiveData(t, raw)
		})
	}
}

func TestToPortalStudents(t *testing.T) {
	tests := []struct {
		name    string
		in      []*domain.Student
		wantLen int
	}{
		{name: "nil list gives empty non-nil slice", in: nil, wantLen: 0},
		{name: "nil entries are skipped", in: []*domain.Student{nil, {ID: "a"}, nil}, wantLen: 1},
		{name: "every student is mapped", in: []*domain.Student{{ID: "a"}, {ID: "b"}}, wantLen: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := domain.ToPortalStudents(tt.in)
			if got == nil {
				t.Fatal("ToPortalStudents() returned nil; want a non-nil slice so JSON is []")
			}
			if len(got) != tt.wantLen {
				t.Errorf("len = %d, want %d", len(got), tt.wantLen)
			}
		})
	}
}

// -------------------------------------------------------------
// Portal profile routes: exact key set and no leaks (C-04)
// -------------------------------------------------------------

func TestPortalProfileRoutes_AllowList(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	app := setupPortalProfileApp(repo)

	tests := []struct {
		name   string
		call   portalCall
		isList bool
	}{
		{name: "GET /parent/children", call: portalCall{path: "/api/v1/parent/children", userID: sensitiveParentUser, role: "PARENT"}, isList: true},
		{name: "GET /parent/children/:studentId", call: portalCall{path: "/api/v1/parent/children/" + sensitiveStudentID, userID: sensitiveParentUser, role: "PARENT"}},
		{name: "GET /student/me", call: portalCall{path: "/api/v1/student/me", userID: sensitiveStudentUser, role: "STUDENT"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalCall(t, app, tt.call)
			if status != fiber.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", status, body)
			}
			data := envelopeData(t, body)
			items := []json.RawMessage{data}
			if tt.isList {
				items = nil
				if err := json.Unmarshal(data, &items); err != nil {
					t.Fatalf("decode list: %v (data %s)", err, data)
				}
				if len(items) != 1 {
					t.Fatalf("got %d children, want 1", len(items))
				}
			}
			for _, item := range items {
				if keys := sortedKeys(t, item); !reflect.DeepEqual(keys, portalStudentKeys) {
					t.Errorf("JSON keys = %v, want exactly %v", keys, portalStudentKeys)
				}
				var got domain.PortalStudent
				if err := json.Unmarshal(item, &got); err != nil {
					t.Fatalf("decode item: %v", err)
				}
				if got.ID != sensitiveStudentID || got.DateOfBirth != "2014-03-09" || got.RollNumber != "12" || got.ClassName != "Grade 5" {
					t.Errorf("unexpected profile values: %+v", got)
				}
			}
			assertNoSensitiveData(t, body)
		})
	}
}

func TestPortalProfileRoutes_EmptyChildrenList(t *testing.T) {
	repo := newMockMemberRepository()
	if err := repo.CreateGuardian(context.Background(), &domain.Guardian{ID: "grd-lonely", SchoolID: testSchoolID, UserID: "kc-user-lonely-parent", FirstName: "No", LastName: "Kids"}); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	app := setupPortalProfileApp(repo)

	status, body := doPortalCall(t, app, portalCall{path: "/api/v1/parent/children", userID: "kc-user-lonely-parent", role: "PARENT"})
	if status != fiber.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", status, body)
	}
	if data := strings.TrimSpace(string(envelopeData(t, body))); data != "[]" {
		t.Errorf("data = %s, want []", data)
	}
}

// -------------------------------------------------------------
// Access checks are unchanged (C-02): other family, other school, unlinked, wrong role
// -------------------------------------------------------------

func TestPortalProfileRoutes_AccessDenied(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	seedPortalFixtures(t, repo) // another family in the same school: kc-user-parent-1 -> std-portal-1
	ctx := context.Background()
	// A parent and a student in another school, whose IDs match nothing in school A.
	if err := repo.CreateGuardian(ctx, &domain.Guardian{ID: "grd-other-school", SchoolID: otherSchoolID, UserID: "kc-user-parent-b", FirstName: "Other", LastName: "School"}); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	// A guardian with no linked child.
	if err := repo.CreateGuardian(ctx, &domain.Guardian{ID: "grd-unlinked", SchoolID: testSchoolID, UserID: "kc-user-unlinked", FirstName: "Un", LastName: "Linked"}); err != nil {
		t.Fatalf("seed guardian: %v", err)
	}
	app := setupPortalProfileApp(repo)

	childPath := "/api/v1/parent/children/" + sensitiveStudentID
	tests := []struct {
		name string
		call portalCall
		want []int
	}{
		{name: "other family's child", call: portalCall{path: childPath, userID: "kc-user-parent-1", role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "unlinked guardian", call: portalCall{path: childPath, userID: "kc-user-unlinked", role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "cross-tenant parent asks for school A child", call: portalCall{path: childPath, tenantID: otherSchoolID, userID: "kc-user-parent-b", role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "school A parent token replayed under school B", call: portalCall{path: childPath, tenantID: otherSchoolID, userID: sensitiveParentUser, role: "PARENT"}, want: []int{fiber.StatusForbidden, fiber.StatusNotFound}},
		{name: "cross-tenant children list", call: portalCall{path: "/api/v1/parent/children", tenantID: otherSchoolID, userID: sensitiveParentUser, role: "PARENT"}, want: []int{fiber.StatusNotFound}},
		{name: "cross-tenant student profile", call: portalCall{path: "/api/v1/student/me", tenantID: otherSchoolID, userID: sensitiveStudentUser, role: "STUDENT"}, want: []int{fiber.StatusNotFound}},
		{name: "unknown student user", call: portalCall{path: "/api/v1/student/me", userID: "kc-user-nobody", role: "STUDENT"}, want: []int{fiber.StatusNotFound}},
		{name: "student role cannot use parent route", call: portalCall{path: childPath, userID: sensitiveStudentUser, role: "STUDENT"}, want: []int{fiber.StatusForbidden}},
		{name: "parent role cannot use student route", call: portalCall{path: "/api/v1/student/me", userID: sensitiveParentUser, role: "PARENT"}, want: []int{fiber.StatusForbidden}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := doPortalCall(t, app, tt.call)
			ok := false
			for _, w := range tt.want {
				ok = ok || status == w
			}
			if !ok {
				t.Fatalf("status = %d, want one of %v (body %s)", status, tt.want, body)
			}
			var env struct {
				Success bool            `json:"success"`
				Data    json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(body, &env); err != nil {
				t.Fatalf("decode envelope: %v (body %s)", err, body)
			}
			if env.Success || (len(env.Data) > 0 && string(env.Data) != "null") {
				t.Errorf("denied response carries data: %s", body)
			}
			if strings.Contains(string(body), "Dara") || strings.Contains(string(body), "ADM-0042") {
				t.Errorf("denied response leaks the student: %s", body)
			}
			assertNoSensitiveData(t, body)
		})
	}
}

// failingPortalRepo returns an internal (non-apperr) error from the portal lookups.
type failingPortalRepo struct {
	*mockMemberRepository
}

var errPortalDB = errors.New("pq: connection refused to 10.0.0.5:5432")

func (r *failingPortalRepo) GetGuardianByUserID(_ context.Context, _ string, _ string) (*domain.Guardian, error) {
	return nil, errPortalDB
}

func (r *failingPortalRepo) GetStudentByUserID(_ context.Context, _ string, _ string) (*domain.Student, error) {
	return nil, errPortalDB
}

func TestPortalProfileRoutes_RepositoryErrorIsGeneric(t *testing.T) {
	app := setupPortalProfileApp(&failingPortalRepo{mockMemberRepository: newMockMemberRepository()})

	calls := []portalCall{
		{path: "/api/v1/parent/children", userID: sensitiveParentUser, role: "PARENT"},
		{path: "/api/v1/parent/children/" + sensitiveStudentID, userID: sensitiveParentUser, role: "PARENT"},
		{path: "/api/v1/student/me", userID: sensitiveStudentUser, role: "STUDENT"},
	}
	for _, call := range calls {
		t.Run(call.path, func(t *testing.T) {
			status, body := doPortalCall(t, app, call)
			if status == fiber.StatusOK {
				t.Fatalf("status = 200 on repository failure (body %s)", body)
			}
			if strings.Contains(string(body), "connection refused") || strings.Contains(string(body), "10.0.0.5") {
				t.Errorf("internal error text sent to client: %s", body)
			}
		})
	}
}

func TestMemberService_PortalProfileMethods(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	svc := newMemberServiceForTest(repo)
	failing := newMemberServiceForTest(&failingPortalRepo{mockMemberRepository: newMockMemberRepository()})
	ctx := context.Background()

	tests := []struct {
		name    string
		run     func() (any, error)
		wantErr error
	}{
		{name: "student profile", run: func() (any, error) { return svc.GetMyStudentProfile(ctx, testSchoolID, sensitiveStudentUser) }},
		{name: "student profile without user id", run: func() (any, error) { return svc.GetMyStudentProfile(ctx, testSchoolID, "") }, wantErr: domain.ErrStudentNotFound},
		{name: "student profile repo error", run: func() (any, error) { return failing.GetMyStudentProfile(ctx, testSchoolID, sensitiveStudentUser) }, wantErr: errPortalDB},
		{name: "children list", run: func() (any, error) { return svc.ListMyChildren(ctx, testSchoolID, sensitiveParentUser) }},
		{name: "children list repo error", run: func() (any, error) { return failing.ListMyChildren(ctx, testSchoolID, sensitiveParentUser) }, wantErr: errPortalDB},
		{name: "one child", run: func() (any, error) { return svc.GetMyChild(ctx, testSchoolID, sensitiveParentUser, sensitiveStudentID) }},
		{name: "child not linked", run: func() (any, error) { return svc.GetMyChild(ctx, testSchoolID, sensitiveParentUser, "std-unknown") }, wantErr: domain.ErrNotAuthorizedForStudent},
		{name: "child of another school", run: func() (any, error) {
			return svc.GetMyChild(ctx, otherSchoolID, sensitiveParentUser, sensitiveStudentID)
		}, wantErr: domain.ErrGuardianNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.run()
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			assertNoSensitiveData(t, raw)
			if !strings.Contains(string(raw), sensitiveStudentID) {
				t.Errorf("result does not contain the student: %s", raw)
			}
		})
	}
}

// -------------------------------------------------------------
// Admin routes keep the full record (regression)
// -------------------------------------------------------------

func TestAdminStudentRoutes_StillReturnFullRecord(t *testing.T) {
	repo := newMockMemberRepository()
	seedSensitiveStudent(t, repo)
	app := setupPortalProfileApp(repo)

	for _, path := range []string{"/api/v1/students/" + sensitiveStudentID, "/api/v1/students"} {
		t.Run(path, func(t *testing.T) {
			status, body := doPortalCall(t, app, portalCall{path: path, userID: "kc-school-admin", role: "SCHOOL_ADMIN"})
			if status != fiber.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", status, body)
			}
			for _, k := range []string{"school_id", "user_id", "medical_notes", "kyc_documents", "address", "previous_school", "transfer_certificate_no", "withdrawal_reason", "guardian_email", "guardian_phone"} {
				if !strings.Contains(string(body), `"`+k+`"`) {
					t.Errorf("admin response lost %q: %s", k, body)
				}
			}
		})
	}
}

// Compile-time check that the service keeps returning the portal DTO, not domain.Student.
var (
	_ func(*service.MemberService, context.Context, string, string) (*domain.PortalStudent, error)         = (*service.MemberService).GetMyStudentProfile
	_ func(*service.MemberService, context.Context, string, string) ([]domain.PortalStudent, error)        = (*service.MemberService).ListMyChildren
	_ func(*service.MemberService, context.Context, string, string, string) (*domain.PortalStudent, error) = (*service.MemberService).GetMyChild
)
