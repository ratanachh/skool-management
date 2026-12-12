package handler_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/internal/member/infrastructure"
	"github.com/ratanachh/skool-management/internal/member/service"
	memberMigrations "github.com/ratanachh/skool-management/migrations/member"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/outbox"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/ratanachh/skool-management/pkg/testutil"
)

func newMemberSecurityApp(t *testing.T, pool *pgxpool.Pool) (*fiber.App, *infrastructure.PostgresMemberRepository, *service.MemberService) {
	t.Helper()
	repo, err := infrastructure.NewPostgresMemberRepository(pool)
	if err != nil {
		t.Fatalf("NewPostgresMemberRepository: %v", err)
	}
	// usr-teacher-a teaches every section of cls-5 in school A (the fixture students' class).
	scope := &fakeTeacherScope{scopes: map[string]*academicclient.TeacherScope{
		"usr-teacher-a": {StaffID: "stf-teacher-a", ClassWide: []academicclient.ClassSubject{{ClassID: "cls-5", SubjectID: "sub-math"}}},
	}}
	svc := service.NewMemberService(repo, repo, outbox.NewStore(), service.WithTeacherScope(scope))
	app := fiber.New()
	app.Use(func(c *fiber.Ctx) error {
		if v := c.Get("X-Test-Tenant"); v != "" {
			c.Locals(middleware.LocalTenantID, v)
		}
		if v := c.Get("X-Test-User"); v != "" {
			c.Locals(middleware.LocalUserID, v)
		}
		if v := c.Get("X-Test-Role"); v != "" {
			c.Locals(middleware.LocalUserRole, v)
		}
		return c.Next()
	})
	api := app.Group("/api/v1")
	internal := api.Group("/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", "assessment-service", "finance-service")))
	portalH := handler.NewPortalHTTPHandler(svc)
	memberH := handler.NewMemberHTTPHandler(svc)
	portalH.RegisterInternalRoutes(internal)
	memberH.RegisterInternalRoutes(internal)
	memberH.RegisterRoutes(api)
	portalH.RegisterRoutes(api)
	return app, repo, svc
}

func memberCall(t *testing.T, app *fiber.App, method, path, tenantID, userID, role, body string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tenantID != "" {
		req.Header.Set("X-Test-Tenant", tenantID)
	}
	if userID != "" {
		req.Header.Set("X-Test-User", userID)
	}
	if role != "" {
		req.Header.Set("X-Test-Role", role)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

type memberFixture struct {
	schoolA, schoolB       string
	childA1, childA2       *domain.Student
	childB1                *domain.Student
	guardianA1, guardianA2 *domain.Guardian
	guardianB1             *domain.Guardian
	staffA                 *domain.StaffMember
	staffB                 *domain.StaffMember
}

func seedMemberFixture(t *testing.T, ctx context.Context, repo *infrastructure.PostgresMemberRepository, svc *service.MemberService) memberFixture {
	t.Helper()
	f := memberFixture{
		schoolA: "school-a-sec30",
		schoolB: "school-b-sec30",
	}
	dob := time.Date(2014, time.March, 9, 0, 0, 0, 0, time.UTC)
	now := time.Now().UTC()

	makeStudent := func(id, schoolID, userID, adm, first, last, medical string) *domain.Student {
		s := &domain.Student{
			ID:                    id,
			SchoolID:              schoolID,
			UserID:                userID,
			AdmissionNumber:       adm,
			AcademicYearID:        "ay-2026",
			FirstName:             first,
			LastName:              last,
			Gender:                "FEMALE",
			DateOfBirth:           &dob,
			ClassID:               "cls-5",
			ClassName:             "Grade 5",
			SectionID:             "sec-5a",
			SectionName:           "A",
			RollNumber:            7,
			PhotoURL:              "https://cdn.example/photo.jpg",
			Address:               "99 Secret Address " + id,
			MedicalNotes:          medical,
			PreviousSchool:        "Old School " + id,
			KYCDocuments:          []domain.KYCDocument{{ID: "kyc-" + id, Type: "PASSPORT", FileName: "doc.pdf", FileURL: "https://files.example/kyc/" + id + ".pdf"}},
			GuardianName:          "Primary Guardian " + id,
			GuardianEmail:         "secret-guardian-" + id + "@example.com",
			GuardianPhone:         "+855-99-000-" + id,
			TransferCertificateNo: "TC-" + id,
			WithdrawalReason:      "Reason-" + id,
			Status:                domain.StudentStatusEnrolled,
			CreatedAt:             now,
			UpdatedAt:             now,
		}
		if err := repo.CreateStudent(ctx, s); err != nil {
			t.Fatalf("CreateStudent(%s): %v", id, err)
		}
		return s
	}

	makeGuardian := func(id, schoolID, userID, first, last, email string) *domain.Guardian {
		g := &domain.Guardian{
			ID: id, SchoolID: schoolID, UserID: userID, FirstName: first, LastName: last,
			Relationship: "MOTHER", Email: email, Phone: "+855-12-111-222", IsPrimary: true,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := repo.CreateGuardian(ctx, g); err != nil {
			t.Fatalf("CreateGuardian(%s): %v", id, err)
		}
		return g
	}

	link := func(id, schoolID, studentID, guardianID string) {
		if err := repo.LinkStudentGuardian(ctx, &domain.StudentGuardian{
			ID: id, SchoolID: schoolID, StudentID: studentID, GuardianID: guardianID,
			Relationship: "MOTHER", IsPrimary: true, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("LinkStudentGuardian(%s): %v", id, err)
		}
	}

	f.childA1 = makeStudent("std-a1", f.schoolA, "usr-std-a1", "ADM-A1", "Dara", "Sok", "Peanut allergy A1")
	f.childA2 = makeStudent("std-a2", f.schoolA, "usr-std-a2", "ADM-A2", "Maly", "Chan", "Asthma A2")
	f.childB1 = makeStudent("std-b1", f.schoolB, "usr-std-b1", "ADM-B1", "Bora", "Lim", "Vision B1")

	f.guardianA1 = makeGuardian("grd-a1", f.schoolA, "usr-par-a1", "Sophea", "Sok", "sophea@a.edu")
	f.guardianA2 = makeGuardian("grd-a2", f.schoolA, "usr-par-a2", "Kosal", "Chan", "kosal@a.edu")
	f.guardianB1 = makeGuardian("grd-b1", f.schoolB, "usr-par-b1", "Nary", "Lim", "nary@b.edu")

	link("lnk-a1", f.schoolA, f.childA1.ID, f.guardianA1.ID)
	link("lnk-a2", f.schoolA, f.childA2.ID, f.guardianA2.ID)
	link("lnk-b1", f.schoolB, f.childB1.ID, f.guardianB1.ID)

	var err error
	f.staffA, err = svc.CreateStaff(ctx, f.schoolA, service.CreateStaffDTO{
		FirstName: "Teacher", LastName: "Alpha", Email: "t-a@a.edu", Role: domain.StaffRoleTeacher,
	})
	if err != nil {
		t.Fatalf("CreateStaff(A): %v", err)
	}
	f.staffB, err = svc.CreateStaff(ctx, f.schoolB, service.CreateStaffDTO{
		FirstName: "Teacher", LastName: "Beta", Email: "t-b@b.edu", Role: domain.StaffRoleTeacher,
	})
	if err != nil {
		t.Fatalf("CreateStaff(B): %v", err)
	}
	// Each teacher's login, so a PTM appointment can be answered only by its own teacher.
	for staff, login := range map[*domain.StaffMember]string{f.staffA: "usr-teacher-a", f.staffB: "usr-teacher-b"} {
		staff.UserID = login
		if err := repo.UpdateStaff(ctx, staff); err != nil {
			t.Fatalf("link staff login %s: %v", login, err)
		}
	}
	return f
}

// TestMemberSecurity_PortalIsolation_WithTestcontainers verifies C-01 (tenant isolation),
// C-02 (cross-family matrix + admin routes 403), C-03 (immediate unlink revocation, no cache),
// and C-04 (portal DTO allow-list) in real PostgreSQL.
func TestMemberSecurity_PortalIsolation_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	app, repo, svc := newMemberSecurityApp(t, pool)
	f := seedMemberFixture(t, ctx, repo, svc)

	// Seed a leave request and PTM appointment for child A1 so cross-family/tenant reads have targets.
	leaveBody := `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z","reason":"A1 family trip"}`
	if st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/leave-requests", f.schoolA, f.guardianA1.UserID, "PARENT", leaveBody); st != http.StatusCreated {
		t.Fatalf("seed leave A1: %d (%s)", st, raw)
	}
	ptmBodyA1 := `{"staff_id":"` + f.staffA.ID + `","requested_at":"2026-12-05T09:00:00Z","duration_minutes":15,"agenda":"A1 secret PTM agenda"}`
	if st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/ptm-appointments", f.schoolA, f.guardianA1.UserID, "PARENT", ptmBodyA1); st != http.StatusCreated {
		t.Fatalf("seed PTM A1: %d (%s)", st, raw)
	}

	t.Run("admin and portal member routes are isolated across tenants", func(t *testing.T) {
		// School B admin cannot read School A student.
		st, raw := memberCall(t, app, http.MethodGet, "/api/v1/students/"+f.childA1.ID, f.schoolB, "usr-admin-b", "SCHOOL_ADMIN", "")
		if st != http.StatusNotFound && st != http.StatusForbidden {
			t.Errorf("cross-tenant GET /students/:id status = %d, want 404/403 (%s)", st, raw)
		}
		if strings.Contains(string(raw), "ADM-A1") || strings.Contains(string(raw), "Dara") {
			t.Errorf("cross-tenant student read leaked A1: %s", raw)
		}
		// School B parent listing children never sees A1.
		st, raw = memberCall(t, app, http.MethodGet, "/api/v1/parent/children", f.schoolB, f.guardianB1.UserID, "PARENT", "")
		if st != http.StatusOK {
			t.Fatalf("GET /parent/children B status = %d (%s)", st, raw)
		}
		if strings.Contains(string(raw), f.childA1.ID) || strings.Contains(string(raw), "Dara") {
			t.Errorf("parent B /parent/children leaked A1: %s", raw)
		}
		// School B student /student/me never sees A1.
		st, raw = memberCall(t, app, http.MethodGet, "/api/v1/student/me", f.schoolB, f.childB1.UserID, "STUDENT", "")
		if st != http.StatusOK {
			t.Fatalf("GET /student/me B status = %d (%s)", st, raw)
		}
		if strings.Contains(string(raw), f.childA1.ID) || strings.Contains(string(raw), "Dara") {
			t.Errorf("student B /student/me leaked A1: %s", raw)
		}
	})

	t.Run("parent and student member routes deny other families, other schools and unlinked users", func(t *testing.T) {
		matrix := []struct {
			name     string
			method   string
			path     string
			tenantID string
			userID   string
			role     string
			body     string
		}{
			// (a) Another family in same school (parent A2 accessing child A1)
			{name: "a/GET child profile", method: http.MethodGet, path: "/api/v1/parent/children/" + f.childA1.ID, tenantID: f.schoolA, userID: f.guardianA2.UserID, role: "PARENT"},
			{name: "a/GET child leave-requests", method: http.MethodGet, path: "/api/v1/parent/children/" + f.childA1.ID + "/leave-requests", tenantID: f.schoolA, userID: f.guardianA2.UserID, role: "PARENT"},
			{name: "a/POST child leave-requests", method: http.MethodPost, path: "/api/v1/parent/children/" + f.childA1.ID + "/leave-requests", tenantID: f.schoolA, userID: f.guardianA2.UserID, role: "PARENT", body: leaveBody},
			{name: "a/POST child ptm-appointments", method: http.MethodPost, path: "/api/v1/parent/children/" + f.childA1.ID + "/ptm-appointments", tenantID: f.schoolA, userID: f.guardianA2.UserID, role: "PARENT", body: ptmBodyA1},
			// (b) Child in another school (parent B1 accessing child A1 with B's token)
			{name: "b/GET child profile", method: http.MethodGet, path: "/api/v1/parent/children/" + f.childA1.ID, tenantID: f.schoolB, userID: f.guardianB1.UserID, role: "PARENT"},
			{name: "b/GET child leave-requests", method: http.MethodGet, path: "/api/v1/parent/children/" + f.childA1.ID + "/leave-requests", tenantID: f.schoolB, userID: f.guardianB1.UserID, role: "PARENT"},
			{name: "b/POST child leave-requests", method: http.MethodPost, path: "/api/v1/parent/children/" + f.childA1.ID + "/leave-requests", tenantID: f.schoolB, userID: f.guardianB1.UserID, role: "PARENT", body: leaveBody},
			{name: "b/POST child ptm-appointments", method: http.MethodPost, path: "/api/v1/parent/children/" + f.childA1.ID + "/ptm-appointments", tenantID: f.schoolB, userID: f.guardianB1.UserID, role: "PARENT", body: ptmBodyA1},
			// (d) Parent with no guardian record
			{name: "d/GET child profile", method: http.MethodGet, path: "/api/v1/parent/children/" + f.childA1.ID, tenantID: f.schoolA, userID: "usr-orphan-parent", role: "PARENT"},
			{name: "d/GET child leave-requests", method: http.MethodGet, path: "/api/v1/parent/children/" + f.childA1.ID + "/leave-requests", tenantID: f.schoolA, userID: "usr-orphan-parent", role: "PARENT"},
			{name: "d/POST child leave-requests", method: http.MethodPost, path: "/api/v1/parent/children/" + f.childA1.ID + "/leave-requests", tenantID: f.schoolA, userID: "usr-orphan-parent", role: "PARENT", body: leaveBody},
			{name: "d/POST child ptm-appointments", method: http.MethodPost, path: "/api/v1/parent/children/" + f.childA1.ID + "/ptm-appointments", tenantID: f.schoolA, userID: "usr-orphan-parent", role: "PARENT", body: ptmBodyA1},
			{name: "d/GET parent children (no guardian)", method: http.MethodGet, path: "/api/v1/parent/children", tenantID: f.schoolA, userID: "usr-orphan-parent", role: "PARENT"},
			{name: "d/GET parent ptm-appointments (no guardian)", method: http.MethodGet, path: "/api/v1/parent/ptm-appointments", tenantID: f.schoolA, userID: "usr-orphan-parent", role: "PARENT"},
			// Student with no student record on /student/*
			{name: "d/GET student me (no record)", method: http.MethodGet, path: "/api/v1/student/me", tenantID: f.schoolA, userID: "usr-orphan-student", role: "STUDENT"},
			{name: "d/GET student leave-requests (no record)", method: http.MethodGet, path: "/api/v1/student/leave-requests", tenantID: f.schoolA, userID: "usr-orphan-student", role: "STUDENT"},
		}
		for _, tc := range matrix {
			t.Run(tc.name, func(t *testing.T) {
				st, raw := memberCall(t, app, tc.method, tc.path, tc.tenantID, tc.userID, tc.role, tc.body)
				for _, secret := range []string{"Dara", "ADM-A1", "A1 family trip", "A1 secret PTM agenda", "Peanut allergy A1"} {
					if strings.Contains(string(raw), secret) {
						t.Errorf("%s leaked %q in body: %s", tc.name, secret, raw)
					}
				}
				if st != http.StatusForbidden && st != http.StatusNotFound {
					t.Errorf("%s: got status %d, want 403 or 404 (body=%s)", tc.name, st, raw)
				}
			})
		}

		// Also verify parent A2 GET /parent/ptm-appointments never sees A1's appointment.
		st, raw := memberCall(t, app, http.MethodGet, "/api/v1/parent/ptm-appointments", f.schoolA, f.guardianA2.UserID, "PARENT", "")
		if st != http.StatusOK {
			t.Fatalf("GET /parent/ptm-appointments A2 status = %d (%s)", st, raw)
		}
		if strings.Contains(string(raw), "A1 secret PTM agenda") || strings.Contains(string(raw), f.childA1.ID) {
			t.Errorf("A2 PTM list leaked A1 appointment: %s", raw)
		}
	})

	t.Run("SUPER_ADMIN without a guardian record gets no child data on the parent portal", func(t *testing.T) {
		// Documented in backlog FU-13: pkg/middleware.RequireRole always admits SUPER_ADMIN.
		// Even so, without a linked guardian/student record for that SUPER_ADMIN user, the service
		// rejects with 403/404 and leaks zero child data.
		st, raw := memberCall(t, app, http.MethodGet, "/api/v1/parent/children/"+f.childA1.ID, f.schoolA, "usr-superadmin", "SUPER_ADMIN", "")
		if st != http.StatusForbidden && st != http.StatusNotFound {
			t.Errorf("SUPER_ADMIN /parent/children/:id status = %d, want 403/404 (%s)", st, raw)
		}
		if strings.Contains(string(raw), "Dara") {
			t.Errorf("SUPER_ADMIN leaked child data: %s", raw)
		}
	})

	t.Run("admin sibling and guardian routes return 403 for PARENT and STUDENT", func(t *testing.T) {
		adminPaths := []struct {
			method, path string
		}{
			{http.MethodGet, "/api/v1/students/" + f.childA1.ID + "/siblings"},
			{http.MethodGet, "/api/v1/students/" + f.childA1.ID + "/guardians"},
			{http.MethodPost, "/api/v1/students/" + f.childA1.ID + "/guardians"},
			{http.MethodGet, "/api/v1/guardians"},
			{http.MethodPost, "/api/v1/guardians"},
			{http.MethodGet, "/api/v1/guardians/" + f.guardianA1.ID},
		}
		for _, role := range []string{"PARENT", "STUDENT"} {
			userID := f.guardianA1.UserID
			if role == "STUDENT" {
				userID = f.childA1.UserID
			}
			for _, p := range adminPaths {
				st, raw := memberCall(t, app, p.method, p.path, f.schoolA, userID, role, `{}`)
				if st != http.StatusForbidden {
					t.Errorf("%s %s as %s: status = %d, want 403 (%s)", p.method, p.path, role, st, raw)
				}
			}
		}
	})

	t.Run("unlinking guardian revokes access on the very next request (fails if cached)", func(t *testing.T) {
		// Start real HTTP listener so pkg/memberclient exercises the live HTTP path without mocks.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = app.Listener(ln) }()
		t.Cleanup(func() { _ = ln.Close() })
		cli := memberclient.NewClient("http://"+ln.Addr().String(), servicetokentest.ServiceSigner("assessment-service"))

		tempGuardian := &domain.Guardian{
			ID: "grd-c03-temp", SchoolID: f.schoolA, UserID: "usr-c03-parent",
			FirstName: "Temp", LastName: "Parent", Relationship: "MOTHER",
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		if err := repo.CreateGuardian(ctx, tempGuardian); err != nil {
			t.Fatalf("CreateGuardian: %v", err)
		}
		// 1. Link guardian to child A1.
		if err := svc.LinkGuardianToStudent(ctx, f.schoolA, f.childA1.ID, service.LinkGuardianDTO{
			GuardianID: tempGuardian.ID, Relationship: "MOTHER", IsPrimary: false,
		}); err != nil {
			t.Fatalf("LinkGuardianToStudent: %v", err)
		}

		// 2. Read child route -> 200 OK, and memberclient verifies access.
		if st, raw := memberCall(t, app, http.MethodGet, "/api/v1/parent/children/"+f.childA1.ID, f.schoolA, tempGuardian.UserID, "PARENT", ""); st != http.StatusOK {
			t.Fatalf("linked read status = %d, want 200 (%s)", st, raw)
		}
		if _, err := cli.VerifyStudentAccess(ctx, f.schoolA, tempGuardian.UserID, f.childA1.ID); err != nil {
			t.Fatalf("linked memberclient.VerifyStudentAccess: %v", err)
		}

		// 3. Remove the guardian link directly in Postgres (no restart, no sleep, same app & client).
		if _, err := pool.Exec(ctx, `DELETE FROM student_guardians WHERE school_id = $1 AND student_id = $2 AND guardian_id = $3`,
			f.schoolA, f.childA1.ID, tempGuardian.ID); err != nil {
			t.Fatalf("delete link: %v", err)
		}

		// 4. Immediately read again -> MUST be 403 (would fail with 200 if any cache existed).
		if st, raw := memberCall(t, app, http.MethodGet, "/api/v1/parent/children/"+f.childA1.ID, f.schoolA, tempGuardian.UserID, "PARENT", ""); st != http.StatusForbidden {
			t.Fatalf("unlinked read status = %d, want 403 (cache regression?) body=%s", st, raw)
		}
		if _, err := cli.VerifyStudentAccess(ctx, f.schoolA, tempGuardian.UserID, f.childA1.ID); err != memberclient.ErrAccessDenied {
			t.Fatalf("unlinked memberclient.VerifyStudentAccess err = %v, want ErrAccessDenied", err)
		}

		// 5. Re-link, then clear guardian user_id (simulating user deletion) -> immediate 403.
		if err := svc.LinkGuardianToStudent(ctx, f.schoolA, f.childA1.ID, service.LinkGuardianDTO{
			GuardianID: tempGuardian.ID, Relationship: "MOTHER",
		}); err != nil {
			t.Fatalf("re-link: %v", err)
		}
		if st, _ := memberCall(t, app, http.MethodGet, "/api/v1/parent/children/"+f.childA1.ID, f.schoolA, tempGuardian.UserID, "PARENT", ""); st != http.StatusOK {
			t.Fatalf("re-linked read status = %d, want 200", st)
		}
		if _, err := pool.Exec(ctx, `UPDATE guardians SET user_id = NULL WHERE school_id = $1 AND id = $2`, f.schoolA, tempGuardian.ID); err != nil {
			t.Fatalf("clear guardian user_id: %v", err)
		}
		if st, raw := memberCall(t, app, http.MethodGet, "/api/v1/parent/children/"+f.childA1.ID, f.schoolA, tempGuardian.UserID, "PARENT", ""); st != http.StatusForbidden {
			t.Fatalf("post-user-unlink read status = %d, want 403 (body=%s)", st, raw)
		}
	})

	t.Run("portal student profile returns only allow-listed fields in real Postgres", func(t *testing.T) {
		paths := []struct {
			path, userID, role string
			isList             bool
		}{
			{"/api/v1/parent/children", f.guardianA1.UserID, "PARENT", true},
			{"/api/v1/parent/children/" + f.childA1.ID, f.guardianA1.UserID, "PARENT", false},
			{"/api/v1/student/me", f.childA1.UserID, "STUDENT", false},
		}
		for _, p := range paths {
			st, raw := memberCall(t, app, http.MethodGet, p.path, f.schoolA, p.userID, p.role, "")
			if st != http.StatusOK {
				t.Fatalf("%s status = %d (%s)", p.path, st, raw)
			}
			for _, sensitive := range []string{
				"Peanut allergy A1", "99 Secret Address", "Old School std-a1", "TC-std-a1",
				"Reason-std-a1", "secret-guardian-std-a1@example.com", "+855-99-000-std-a1",
				"https://files.example/kyc/std-a1.pdf", "usr-std-a1",
			} {
				if strings.Contains(string(raw), sensitive) {
					t.Errorf("%s leaked sensitive field %q: %s", p.path, sensitive, raw)
				}
			}
			var item map[string]any
			if p.isList {
				var env struct {
					Data []map[string]any `json:"data"`
				}
				if err := json.Unmarshal(raw, &env); err != nil || len(env.Data) != 1 {
					t.Fatalf("%s decode list: %v (%s)", p.path, err, raw)
				}
				item = env.Data[0]
			} else {
				var env struct {
					Data map[string]any `json:"data"`
				}
				if err := json.Unmarshal(raw, &env); err != nil {
					t.Fatalf("%s decode item: %v (%s)", p.path, err, raw)
				}
				item = env.Data
			}
			keys := make([]string, 0, len(item))
			for k := range item {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if !reflect.DeepEqual(keys, portalStudentKeys) {
				t.Errorf("%s keys = %v, want %v", p.path, keys, portalStudentKeys)
			}
		}
	})
}

func portalWriteCounts(t *testing.T, ctx context.Context, pool *pgxpool.Pool) (leaves, ptms, outbox int) {
	t.Helper()
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM student_leave_requests`).Scan(&leaves); err != nil {
		t.Fatalf("count student_leave_requests: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ptm_appointments`).Scan(&ptms); err != nil {
		t.Fatalf("count ptm_appointments: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events`).Scan(&outbox); err != nil {
		t.Fatalf("count outbox_events: %v", err)
	}
	return leaves, ptms, outbox
}

func assertPortalWriteEnvelope(t *testing.T, raw []byte, wantSuccess bool, wantData bool) map[string]json.RawMessage {
	t.Helper()
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal response %q: %v", raw, err)
	}
	var gotSuccess bool
	if err := json.Unmarshal(env["success"], &gotSuccess); err != nil {
		t.Fatalf("decode success field in %q: %v", raw, err)
	}
	if gotSuccess != wantSuccess {
		t.Errorf("success = %v, want %v (body=%s)", gotSuccess, wantSuccess, raw)
	}
	data, hasData := env["data"]
	hasData = hasData && string(data) != "null"
	if hasData != wantData {
		t.Errorf("data present = %v, want %v (body=%s)", hasData, wantData, raw)
	}
	return env
}

// TestPortalWrites_WithTestcontainers verifies portal write status mapping (SEC-INC1-30-01) end-to-end against real PostgreSQL:
// parent POST leave-requests / ptm-appointments (403/404 with no data and no row written on
// unauthorized/cross-school/no-guardian, 400 on invalid body, 201 on own child) and staff PATCH
// review/respond (404 cross-school/nonexistent, 400 invalid status, 200 own school).
func TestPortalWrites_WithTestcontainers(t *testing.T) {
	pool, cleanup := testutil.SetupTestPostgres(t, memberMigrations.MigrationFiles)
	defer cleanup()

	ctx := context.Background()
	app, repo, svc := newMemberSecurityApp(t, pool)
	f := seedMemberFixture(t, ctx, repo, svc)

	const (
		validLeaveBody    = `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z","reason":"Portal family event"}`
		invalidLeaveBody  = `{"start_date":"2026-12-01T00:00:00Z","end_date":"2026-12-02T00:00:00Z"}`
		badRangeLeaveBody = `{"start_date":"2026-12-05T00:00:00Z","end_date":"2026-12-02T00:00:00Z","reason":"backwards"}`
		malformedJSON     = `{"start_date":`
	)
	validPTMBody := `{"staff_id":"` + f.staffA.ID + `","requested_at":"2026-12-05T09:00:00Z","duration_minutes":15,"agenda":"Portal math progress"}`
	otherSchoolStaffPTM := `{"staff_id":"` + f.staffB.ID + `","requested_at":"2026-12-05T09:00:00Z","agenda":"Portal cross school staff"}`
	invalidPTMBody := `{"staff_id":"` + f.staffA.ID + `"}`

	t.Run("parent POST leave-requests", func(t *testing.T) {
		beforeL, beforeP, beforeO := portalWriteCounts(t, ctx, pool)

		negCases := []struct {
			name       string
			tenantID   string
			userID     string
			body       string
			wantStatus int
		}{
			{"other family -> 403", f.schoolA, f.guardianA2.UserID, validLeaveBody, http.StatusForbidden},
			{"other school -> 403", f.schoolB, f.guardianB1.UserID, validLeaveBody, http.StatusForbidden},
			{"no guardian -> 403", f.schoolA, "usr-no-guardian", validLeaveBody, http.StatusForbidden},
			{"other family with invalid body -> 403 before validation", f.schoolA, f.guardianA2.UserID, invalidLeaveBody, http.StatusForbidden},
			{"own child missing reason -> 400", f.schoolA, f.guardianA1.UserID, invalidLeaveBody, http.StatusBadRequest},
			{"own child end before start -> 400", f.schoolA, f.guardianA1.UserID, badRangeLeaveBody, http.StatusBadRequest},
			{"own child malformed JSON -> 400", f.schoolA, f.guardianA1.UserID, malformedJSON, http.StatusBadRequest},
		}
		for _, tc := range negCases {
			st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/leave-requests", tc.tenantID, tc.userID, "PARENT", tc.body)
			if st != tc.wantStatus {
				t.Errorf("%s: status = %d, want %d (body=%s)", tc.name, st, tc.wantStatus, raw)
			}
			assertPortalWriteEnvelope(t, raw, false, false)
			if strings.Contains(string(raw), "Dara") || strings.Contains(string(raw), f.childA1.ID) {
				t.Errorf("%s: leaked child info: %s", tc.name, raw)
			}
		}

		afterNegL, afterNegP, afterNegO := portalWriteCounts(t, ctx, pool)
		if afterNegL != beforeL || afterNegP != beforeP || afterNegO != beforeO {
			t.Fatalf("rejected leave POSTs mutated DB: leaves %d->%d ptms %d->%d outbox %d->%d", beforeL, afterNegL, beforeP, afterNegP, beforeO, afterNegO)
		}

		// Positive control: own child -> 201 and 1 row written.
		st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/leave-requests", f.schoolA, f.guardianA1.UserID, "PARENT", validLeaveBody)
		if st != http.StatusCreated {
			t.Fatalf("own child POST leave-requests: status = %d, want 201 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)
		afterPosL, _, afterPosO := portalWriteCounts(t, ctx, pool)
		if afterPosL != beforeL+1 || afterPosO != beforeO+1 {
			t.Fatalf("own child POST leave-requests: leaves=%d want %d, outbox=%d want %d", afterPosL, beforeL+1, afterPosO, beforeO+1)
		}
	})

	t.Run("parent POST ptm-appointments", func(t *testing.T) {
		beforeL, beforeP, beforeO := portalWriteCounts(t, ctx, pool)

		negCases := []struct {
			name       string
			tenantID   string
			userID     string
			body       string
			wantStatus int
		}{
			{"other family -> 403", f.schoolA, f.guardianA2.UserID, validPTMBody, http.StatusForbidden},
			{"other school -> 403", f.schoolB, f.guardianB1.UserID, validPTMBody, http.StatusForbidden},
			{"no guardian -> 403", f.schoolA, "usr-no-guardian", validPTMBody, http.StatusForbidden},
			{"own child staff in another school -> 404", f.schoolA, f.guardianA1.UserID, otherSchoolStaffPTM, http.StatusNotFound},
			{"own child missing requested_at -> 400", f.schoolA, f.guardianA1.UserID, invalidPTMBody, http.StatusBadRequest},
			{"own child malformed JSON -> 400", f.schoolA, f.guardianA1.UserID, malformedJSON, http.StatusBadRequest},
		}
		for _, tc := range negCases {
			st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/ptm-appointments", tc.tenantID, tc.userID, "PARENT", tc.body)
			if st != tc.wantStatus {
				t.Errorf("%s: status = %d, want %d (body=%s)", tc.name, st, tc.wantStatus, raw)
			}
			assertPortalWriteEnvelope(t, raw, false, false)
			if strings.Contains(string(raw), "Dara") || strings.Contains(string(raw), f.childA1.ID) {
				t.Errorf("%s: leaked child info: %s", tc.name, raw)
			}
		}

		afterNegL, afterNegP, afterNegO := portalWriteCounts(t, ctx, pool)
		if afterNegL != beforeL || afterNegP != beforeP || afterNegO != beforeO {
			t.Fatalf("rejected PTM POSTs mutated DB: leaves %d->%d ptms %d->%d outbox %d->%d", beforeL, afterNegL, beforeP, afterNegP, beforeO, afterNegO)
		}

		// Positive control: own child -> 201 and 1 row written.
		st, raw := memberCall(t, app, http.MethodPost, "/api/v1/parent/children/"+f.childA1.ID+"/ptm-appointments", f.schoolA, f.guardianA1.UserID, "PARENT", validPTMBody)
		if st != http.StatusCreated {
			t.Fatalf("own child POST ptm-appointments: status = %d, want 201 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)
		_, afterPosP, afterPosO := portalWriteCounts(t, ctx, pool)
		if afterPosP != beforeP+1 || afterPosO != beforeO+1 {
			t.Fatalf("own child POST ptm-appointments: ptms=%d want %d, outbox=%d want %d", afterPosP, beforeP+1, afterPosO, beforeO+1)
		}
	})

	t.Run("staff PATCH leave-requests and ptm-appointments cross-school", func(t *testing.T) {
		var leaveID, ptmID string
		if err := pool.QueryRow(ctx, `SELECT id FROM student_leave_requests WHERE school_id = $1 LIMIT 1`, f.schoolA).Scan(&leaveID); err != nil {
			t.Fatalf("select leave id: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT id FROM ptm_appointments WHERE school_id = $1 LIMIT 1`, f.schoolA).Scan(&ptmID); err != nil {
			t.Fatalf("select ptm id: %v", err)
		}

		_, _, beforeO := portalWriteCounts(t, ctx, pool)

		// Cross-school teacher/admin PATCH must answer 404 with no data and leave status untouched.
		st, raw := memberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/"+leaveID+"/status", f.schoolB, "usr-teacher-b", "TEACHER", `{"status":"APPROVED"}`)
		if st != http.StatusNotFound {
			t.Errorf("cross-school PATCH leave-requests: status = %d, want 404 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, false, false)

		st, raw = memberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/nonexistent-id/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"APPROVED"}`)
		if st != http.StatusNotFound {
			t.Errorf("nonexistent PATCH leave-requests: status = %d, want 404 (body=%s)", st, raw)
		}

		st, raw = memberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/"+leaveID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"BOGUS"}`)
		if st != http.StatusBadRequest {
			t.Errorf("invalid status PATCH leave-requests: status = %d, want 400 (body=%s)", st, raw)
		}

		st, raw = memberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/"+ptmID+"/status", f.schoolB, "usr-teacher-b", "TEACHER", `{"status":"CONFIRMED"}`)
		if st != http.StatusNotFound {
			t.Errorf("cross-school PATCH ptm-appointments: status = %d, want 404 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, false, false)

		st, raw = memberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/nonexistent-id/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"CONFIRMED"}`)
		if st != http.StatusNotFound {
			t.Errorf("nonexistent PATCH ptm-appointments: status = %d, want 404 (body=%s)", st, raw)
		}

		st, raw = memberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/"+ptmID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"BOGUS"}`)
		if st != http.StatusBadRequest {
			t.Errorf("invalid status PATCH ptm-appointments: status = %d, want 400 (body=%s)", st, raw)
		}

		var leaveStatus, ptmStatus string
		if err := pool.QueryRow(ctx, `SELECT status FROM student_leave_requests WHERE id = $1`, leaveID).Scan(&leaveStatus); err != nil {
			t.Fatalf("check leave status: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT status FROM ptm_appointments WHERE id = $1`, ptmID).Scan(&ptmStatus); err != nil {
			t.Fatalf("check ptm status: %v", err)
		}
		if leaveStatus != "PENDING" || ptmStatus != "REQUESTED" {
			t.Fatalf("rejected PATCHes mutated DB: leaveStatus=%s ptmStatus=%s", leaveStatus, ptmStatus)
		}
		_, _, afterNegO := portalWriteCounts(t, ctx, pool)
		if afterNegO != beforeO {
			t.Fatalf("rejected PATCHes emitted outbox events: %d -> %d", beforeO, afterNegO)
		}

		// Positive controls: same-school teacher succeeds with 200.
		st, raw = memberCall(t, app, http.MethodPatch, "/api/v1/leave-requests/"+leaveID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"APPROVED"}`)
		if st != http.StatusOK {
			t.Fatalf("own-school PATCH leave-requests: status = %d, want 200 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)

		st, raw = memberCall(t, app, http.MethodPatch, "/api/v1/ptm-appointments/"+ptmID+"/status", f.schoolA, "usr-teacher-a", "TEACHER", `{"status":"CONFIRMED"}`)
		if st != http.StatusOK {
			t.Fatalf("own-school PATCH ptm-appointments: status = %d, want 200 (body=%s)", st, raw)
		}
		assertPortalWriteEnvelope(t, raw, true, true)
	})
}
