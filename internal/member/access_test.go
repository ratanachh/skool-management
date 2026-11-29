package member_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/member/domain"
	"github.com/ratanachh/skool-management/internal/member/handler"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// setupMemberServiceApp wires member-service's routes the way cmd/member-service does: user
// routes behind RBAC, and the /internal group behind RequireServiceToken.
func setupMemberServiceApp(t *testing.T, repo *mockMemberRepository) *fiber.App {
	t.Helper()
	app := fiber.New()
	app.Use(testIdentity)

	svc := newMemberServiceForTest(repo)
	httpHandler := handler.NewMemberHTTPHandler(svc)
	portalHandler := handler.NewPortalHTTPHandler(svc)

	api := app.Group("/api/v1")
	internal := api.Group("/internal", middleware.RequireServiceToken(servicetokentest.ServiceVerifier("member-service", "finance-service", "auth-service")))
	portalHandler.RegisterInternalRoutes(internal)
	httpHandler.RegisterInternalRoutes(internal)
	httpHandler.RegisterRoutes(api)
	portalHandler.RegisterRoutes(api)
	return app
}

func TestMemberRoutes_RoleChecks(t *testing.T) {
	repo := newMockMemberRepository()
	student, _, staff := seedPortalFixtures(t, repo)
	app := setupMemberServiceApp(t, repo)

	tests := []struct {
		name       string
		role       string // "" sends no identity
		method     string
		path       string
		body       string
		wantStatus int // 0 means "allowed": anything but 401/403
	}{
		{name: "no identity cannot list students", method: "GET", path: "/api/v1/students", wantStatus: 401},
		{name: "no identity cannot delete staff", method: "DELETE", path: "/api/v1/staff/" + staff.ID, wantStatus: 401},

		{name: "student cannot list students", role: "STUDENT", method: "GET", path: "/api/v1/students", wantStatus: 403},
		{name: "student cannot read another student", role: "STUDENT", method: "GET", path: "/api/v1/students/" + student.ID, wantStatus: 403},
		{name: "student cannot list staff", role: "STUDENT", method: "GET", path: "/api/v1/staff", wantStatus: 403},
		{name: "student cannot delete staff", role: "STUDENT", method: "DELETE", path: "/api/v1/staff/" + staff.ID, wantStatus: 403},
		{name: "student cannot admit students", role: "STUDENT", method: "POST", path: "/api/v1/admissions", body: `{}`, wantStatus: 403},
		{name: "student cannot list guardians", role: "STUDENT", method: "GET", path: "/api/v1/guardians", wantStatus: 403},
		{name: "student cannot apply staff leave", role: "STUDENT", method: "POST", path: "/api/v1/staff/" + staff.ID + "/leaves", body: `{}`, wantStatus: 403},
		{name: "parent cannot list students", role: "PARENT", method: "GET", path: "/api/v1/students", wantStatus: 403},
		{name: "parent cannot withdraw a student", role: "PARENT", method: "POST", path: "/api/v1/students/" + student.ID + "/withdraw", body: `{}`, wantStatus: 403},

		{name: "teacher can list students", role: "TEACHER", method: "GET", path: "/api/v1/students", wantStatus: 200},
		{name: "teacher can read the staff directory", role: "TEACHER", method: "GET", path: "/api/v1/staff", wantStatus: 200},
		{name: "teacher can list guardians", role: "TEACHER", method: "GET", path: "/api/v1/guardians", wantStatus: 200},
		{name: "teacher can apply for leave", role: "TEACHER", method: "POST", path: "/api/v1/staff/" + staff.ID + "/leaves", body: `{}`},
		{name: "teacher cannot create staff", role: "TEACHER", method: "POST", path: "/api/v1/staff", body: `{}`, wantStatus: 403},
		{name: "teacher cannot delete staff", role: "TEACHER", method: "DELETE", path: "/api/v1/staff/" + staff.ID, wantStatus: 403},
		{name: "teacher cannot approve leave", role: "TEACHER", method: "PATCH", path: "/api/v1/staff/leaves/lv-1", body: `{}`, wantStatus: 403},
		{name: "teacher cannot read performance reviews", role: "TEACHER", method: "GET", path: "/api/v1/staff/" + staff.ID + "/reviews", wantStatus: 403},
		{name: "teacher cannot update a student", role: "TEACHER", method: "PUT", path: "/api/v1/students/" + student.ID, body: `{}`, wantStatus: 403},
		{name: "teacher cannot batch promote", role: "TEACHER", method: "POST", path: "/api/v1/students/batch-promote", body: `{}`, wantStatus: 403},

		{name: "school admin can delete staff", role: "SCHOOL_ADMIN", method: "DELETE", path: "/api/v1/staff/" + staff.ID},
		{name: "school admin can read performance reviews", role: "SCHOOL_ADMIN", method: "GET", path: "/api/v1/staff/" + staff.ID + "/reviews", wantStatus: 200},
		{name: "super admin can list students", role: "SUPER_ADMIN", method: "GET", path: "/api/v1/students", wantStatus: 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req *http.Request
			if tt.body != "" {
				req = httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
				req.Header.Set("Content-Type", "application/json")
			} else {
				req = httptest.NewRequest(tt.method, tt.path, nil)
			}
			if tt.role == "" {
				req.Header.Set("X-User-ID", "none")
			} else {
				req.Header.Set("X-User-ID", "kc-"+strings.ToLower(tt.role))
				req.Header.Set("X-User-Role", tt.role)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			switch {
			case tt.wantStatus == 0 && (resp.StatusCode == 401 || resp.StatusCode == 403):
				t.Errorf("status = %d, want the request allowed", resp.StatusCode)
			case tt.wantStatus != 0 && resp.StatusCode != tt.wantStatus:
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
		})
	}
}

// serveApp serves app on a real listener so pkg/memberclient can call it over HTTP.
func serveApp(t *testing.T, app *fiber.App) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	// Closing the listener stops the server; app.Shutdown would race (inside fasthttp) with
	// request contexts handlers derived from c.Context().
	t.Cleanup(func() { _ = ln.Close() })
	return "http://" + ln.Addr().String()
}

func TestInternalRoutes_ThroughMemberClient(t *testing.T) {
	repo := newMockMemberRepository()
	student, guardian, _ := seedPortalFixtures(t, repo)
	baseURL := serveApp(t, setupMemberServiceApp(t, repo))
	ctx := context.Background()

	client := memberclient.NewClient(baseURL, servicetokentest.ServiceSigner("finance-service"))

	t.Run("lists the tenant's students", func(t *testing.T) {
		students, err := client.ListStudents(ctx, testSchoolID, "", "", "")
		if err != nil {
			t.Fatalf("ListStudents: %v", err)
		}
		if len(students) != 1 || students[0].ID != student.ID {
			t.Errorf("students = %+v, want [%s]", students, student.ID)
		}
	})
	t.Run("gets one student", func(t *testing.T) {
		got, err := client.GetStudent(ctx, testSchoolID, student.ID)
		if err != nil || got.ID != student.ID {
			t.Fatalf("GetStudent = %+v, %v", got, err)
		}
	})
	t.Run("resolves a parent's children", func(t *testing.T) {
		if _, err := client.VerifyStudentAccess(ctx, testSchoolID, guardian.UserID, student.ID); err != nil {
			t.Fatalf("VerifyStudentAccess: %v", err)
		}
	})
	t.Run("unlinked user is denied", func(t *testing.T) {
		_, err := client.VerifyStudentAccess(ctx, testSchoolID, "kc-stranger", student.ID)
		if !errors.Is(err, memberclient.ErrAccessDenied) {
			t.Fatalf("err = %v, want ErrAccessDenied", err)
		}
	})
	t.Run("another tenant sees none of this tenant's students", func(t *testing.T) {
		students, err := client.ListStudents(ctx, "tenant-other", "", "", "")
		if err != nil {
			t.Fatalf("ListStudents: %v", err)
		}
		if len(students) != 0 {
			t.Errorf("students = %+v, want none", students)
		}
	})
	t.Run("tells which staff ids are the tenant's", func(t *testing.T) {
		repo.staff["exists-own"] = &domain.StaffMember{ID: "exists-own", SchoolID: testSchoolID}
		repo.staff["exists-other"] = &domain.StaffMember{ID: "exists-other", SchoolID: "tenant-other"}
		got, err := client.ExistingStaff(ctx, testSchoolID, []string{"exists-other", "exists-own", "nobody"})
		if err != nil || !slices.Equal(got, []string{"exists-own"}) {
			t.Errorf("ExistingStaff = %v, %v, want exists-own", got, err)
		}
		if _, err := client.ExistingStaff(ctx, testSchoolID, make([]string, 20)); err != nil {
			t.Errorf("20 ids: %v", err)
		}
		if _, err := client.ExistingStaff(ctx, testSchoolID, make([]string, 21)); err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("21 ids: err = %v, want a 400", err)
		}
		bad := memberclient.NewClient(baseURL, servicetokentest.ImpostorSigner("academic-service"))
		if _, err := bad.ExistingStaff(ctx, testSchoolID, []string{"exists-own"}); err == nil || !strings.Contains(err.Error(), "401") {
			t.Errorf("wrong secret: err = %v, want a 401", err)
		}
	})
	t.Run("client with the wrong secret is rejected", func(t *testing.T) {
		bad := memberclient.NewClient(baseURL, servicetokentest.ImpostorSigner("finance-service"))
		if _, err := bad.ListStudents(ctx, testSchoolID, "", "", ""); err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("err = %v, want a 401", err)
		}
	})
	t.Run("client without a secret never calls out", func(t *testing.T) {
		unconfigured := memberclient.NewClient(baseURL, nil)
		if _, err := unconfigured.ListStudents(ctx, testSchoolID, "", "", ""); !errors.Is(err, servicetoken.ErrKeyNotConfigured) {
			t.Fatalf("err = %v, want ErrKeyNotConfigured", err)
		}
	})
}

func TestInternalRoutes_RejectCallsWithoutServiceToken(t *testing.T) {
	repo := newMockMemberRepository()
	student, guardian, _ := seedPortalFixtures(t, repo)
	app := setupMemberServiceApp(t, repo)

	sign := func(audience string, tenantID string) string {
		token, err := servicetokentest.ServiceSigner("finance-service").Sign(audience, tenantID)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}

	tests := []struct {
		name       string
		path       string
		headers    map[string]string
		wantStatus int
		wantBody   string // substring expected in a 200 body
		notInBody  string // substring that must not appear
	}{
		{
			name:       "no token, even as a school admin with a tenant header",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{"X-Tenant-ID": testSchoolID, "X-User-ID": "kc-school-admin", "X-User-Role": "SCHOOL_ADMIN"},
			wantStatus: 401,
		},
		{
			name:       "no token on the ownership resolver",
			path:       "/api/v1/internal/students/authorized?user_id=" + guardian.UserID,
			headers:    map[string]string{"X-Tenant-ID": testSchoolID},
			wantStatus: 401,
		},
		{
			name:       "user bearer token is not a service token",
			path:       "/api/v1/internal/students/" + student.ID,
			headers:    map[string]string{"Authorization": "Bearer " + sign("member-service", testSchoolID)},
			wantStatus: 401,
		},
		{
			name:       "token for another service",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{servicetoken.Header: sign("finance-service", testSchoolID)},
			wantStatus: 401,
		},
		{
			name: "token signed with another key",
			path: "/api/v1/internal/students",
			headers: map[string]string{servicetoken.Header: func() string {
				token, err := servicetokentest.ImpostorSigner("finance-service").Sign("member-service", testSchoolID)
				if err != nil {
					t.Fatal(err)
				}
				return token
			}()},
			wantStatus: 401,
		},
		{
			name:       "garbage token",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{servicetoken.Header: "not-a-token"},
			wantStatus: 401,
		},
		{
			name:       "valid token",
			path:       "/api/v1/internal/students",
			headers:    map[string]string{servicetoken.Header: sign("member-service", testSchoolID)},
			wantStatus: 200,
			wantBody:   student.ID,
		},
		{
			name: "tenant comes from the token, not the X-Tenant-ID header",
			path: "/api/v1/internal/students",
			headers: map[string]string{
				servicetoken.Header: sign("member-service", "tenant-other"),
				"X-Tenant-ID":       testSchoolID,
			},
			wantStatus: 200,
			notInBody:  student.ID,
		},
		{
			name:       "ownership resolver uses the token's tenant",
			path:       "/api/v1/internal/students/authorized?user_id=" + guardian.UserID,
			headers:    map[string]string{servicetoken.Header: sign("member-service", testSchoolID)},
			wantStatus: 200,
			wantBody:   student.ID,
		},
		{
			name:       "ownership resolver needs a user",
			path:       "/api/v1/internal/students/authorized",
			headers:    map[string]string{servicetoken.Header: sign("member-service", testSchoolID)},
			wantStatus: 400,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Header.Set("X-User-ID", "none")
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			buf := string(raw)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d (%s), want %d", resp.StatusCode, buf, tt.wantStatus)
			}
			if tt.wantBody != "" && !strings.Contains(buf, tt.wantBody) {
				t.Errorf("body = %s, want it to contain %q", buf, tt.wantBody)
			}
			if tt.notInBody != "" && strings.Contains(buf, tt.notInBody) {
				t.Errorf("body = %s, must not contain %q", buf, tt.notInBody)
			}
		})
	}
}

func TestInternalGuardianRoutes_ThroughMemberClient(t *testing.T) {
	repo := newMockMemberRepository()
	birth := time.Date(2012, 5, 1, 0, 0, 0, 0, time.UTC)
	if err := repo.CreateStudent(context.Background(), &domain.Student{
		ID: "kid-1", SchoolID: testSchoolID, AdmissionNumber: "ADM-1", FirstName: "Kid", LastName: "One", DateOfBirth: &birth,
		GuardianEmail: "mary@example.com", Status: domain.StudentStatusEnrolled,
	}); err != nil {
		t.Fatalf("CreateStudent failed: %v", err)
	}
	url := serveApp(t, setupMemberServiceApp(t, repo))
	ctx := context.Background()

	client := memberclient.NewClient(url, servicetokentest.ServiceSigner("auth-service"))

	studentID, matched, err := client.VerifyGuardianClaim(ctx, testSchoolID, "ADM-1", "2012-05-01", "MARY@example.com")
	if err != nil || !matched || studentID != "kid-1" {
		t.Errorf("match: student %q, matched %v, err %v", studentID, matched, err)
	}
	if _, matched, err := client.VerifyGuardianClaim(ctx, testSchoolID, "ADM-1", "2012-05-01", "attacker@example.com"); err != nil || matched {
		t.Errorf("wrong email: matched %v, err %v", matched, err)
	}
	if _, matched, err := client.VerifyGuardianClaim(ctx, "tenant-other", "ADM-1", "2012-05-01", "mary@example.com"); err != nil || matched {
		t.Errorf("another school: matched %v, err %v", matched, err)
	}

	bad := memberclient.NewClient(url, servicetokentest.ImpostorSigner("auth-service"))
	if _, _, err := bad.VerifyGuardianClaim(ctx, testSchoolID, "ADM-1", "2012-05-01", "mary@example.com"); err == nil {
		t.Error("a call with a bad service token was accepted")
	}
	if err := bad.LinkGuardianUser(ctx, testSchoolID, "kid-1", "mary@example.com", "idp-x", "A", "B"); err == nil {
		t.Error("a link with a bad service token was accepted")
	}
}

// The school of a staff lookup is the service token's, whatever else the request says.
func TestStaffExists_AnswersForTheTokensSchoolOnly(t *testing.T) {
	repo := newMockMemberRepository()
	repo.staff["own"] = &domain.StaffMember{ID: "own", SchoolID: "school-own", FirstName: "Sokha", Email: "sokha@example.test"}
	repo.staff["other"] = &domain.StaffMember{ID: "other", SchoolID: "school-other"}
	app := setupMemberServiceApp(t, repo)
	token, err := servicetokentest.ServiceSigner("finance-service").Sign("member-service", "school-own")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		body   string
		status int
		answer string
	}{
		{"own and other", `{"staff_ids":["other","own"],"school_id":"school-other","tenant_id":"school-other"}`, 200, `{"success":true,"data":{"existing":["own"]}}`},
		{"no match is an empty list", `{"staff_ids":["other"]}`, 200, `{"success":true,"data":{"existing":[]}}`},
		{"empty list", `{"staff_ids":[]}`, 400, `{"success":false,"error":"between 1 and 20 staff ids are required"}`},
		{"no list", `{}`, 400, `{"success":false,"error":"between 1 and 20 staff ids are required"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/api/v1/internal/staff/exists?school_id=school-other", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(servicetoken.Header, token)
			req.Header.Set("X-Tenant-ID", "school-other")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			answer, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tt.status || string(answer) != tt.answer {
				t.Errorf("answer = %d %s (%v), want %d %s", resp.StatusCode, answer, err, tt.status, tt.answer)
			}
		})
	}
}
