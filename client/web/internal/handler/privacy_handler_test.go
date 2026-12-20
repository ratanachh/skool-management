package handler_test

import (
	"bytes"
	"context"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
	"github.com/ratanachh/skool-management/client/web/internal/middleware"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
	"github.com/ratanachh/skool-management/client/web/views/pages/auth"
	"github.com/ratanachh/skool-management/client/web/views/pages/parent"
	"github.com/ratanachh/skool-management/client/web/views/pages/student"
)

func newPrivacyTestApp() *fiber.App {
	cfg := &config.Config{
		DefaultTenant: "skool.app",
		DefaultColor:  "#16c589",
		DefaultLogo:   "/api/v1/assets/public/school-logo.png",
	}
	app := fiber.New()
	app.Use(middleware.I18n())
	dashHandler := handler.NewDashboardHandler(cfg)
	dashHandler.SetupRoutes(app)
	return app
}

func TestPrivacyNotice_PublicAccessWithoutAuth(t *testing.T) {
	app := newPrivacyTestApp()

	req := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("unexpected error making GET /privacy: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200 OK without auth, got %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed reading response body: %v", err)
	}
	page := html.UnescapeString(string(bodyBytes))

	// Verify English default title and subtitle
	if !strings.Contains(page, "Guardian Privacy Notice") {
		t.Errorf("expected page to contain 'Guardian Privacy Notice', got: %s", page)
	}

	// Verify the five required privacy notice points in English:
	// 1. School is controller, platform processes data
	if !strings.Contains(page, "1. School as Data Controller") || !strings.Contains(page, "data controller") || !strings.Contains(page, "data processor") {
		t.Errorf("missing school as controller / platform as processor disclosure in English")
	}

	// 2. What data the portal shows
	if !strings.Contains(page, "2. Data Displayed in the Portal") || !strings.Contains(page, "attendance records") {
		t.Errorf("missing portal data disclosure in English")
	}

	// 3. Purpose of data processing
	if !strings.Contains(page, "3. Purpose of Data Processing") || !strings.Contains(page, "managing classroom learning") {
		t.Errorf("missing purpose of processing disclosure in English")
	}

	// 4. How to ask school for access, correction or deletion
	if !strings.Contains(page, "4. Your Rights: Access, Correction, and Deletion") || !strings.Contains(page, "access, correction, or deletion") {
		t.Errorf("missing rights (access, correction, deletion) disclosure in English")
	}

	// 5. Where to read more & contact school
	if !strings.Contains(page, "5. Contact & Where to Read More") || !strings.Contains(page, "contact your school administration office directly") {
		t.Errorf("missing where to read more / contact disclosure in English")
	}
}

func TestPrivacyNotice_KhmerLanguage(t *testing.T) {
	app := newPrivacyTestApp()

	// Test via query param ?lang=km
	req := httptest.NewRequest(http.MethodGet, "/privacy?lang=km", nil)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("unexpected error making GET /privacy?lang=km: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected status 200 OK for Khmer privacy notice, got %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed reading response body: %v", err)
	}
	page := html.UnescapeString(string(bodyBytes))

	// Verify Khmer title
	if !strings.Contains(page, "សេចក្តីជូនដំណឹងអំពីឯកជនភាពសម្រាប់អាណាព្យាបាល") {
		t.Errorf("expected Khmer title 'សេចក្តីជូនដំណឹងអំពីឯកជនភាពសម្រាប់អាណាព្យាបាល', got: %s", page)
	}

	// Verify the five required privacy notice points in Khmer:
	// 1. School is controller, platform processes data
	if !strings.Contains(page, "១. សាលារៀនជាអ្នកគ្រប់គ្រងទិន្នន័យ (Data Controller)") || !strings.Contains(page, "Data Processor") {
		t.Errorf("missing school as controller disclosure in Khmer")
	}

	// 2. What data the portal shows
	if !strings.Contains(page, "២. ទិន្នន័យដែលបង្ហាញនៅក្នុងគេហទំព័រ") || !strings.Contains(page, "វត្តមាន") {
		t.Errorf("missing portal data disclosure in Khmer")
	}

	// 3. Purpose of data processing
	if !strings.Contains(page, "៣. គោលបំណងនៃការដំណើរការទិន្នន័យ") || !strings.Contains(page, "ការរៀននិងបង្រៀន") {
		t.Errorf("missing purpose disclosure in Khmer")
	}

	// 4. How to ask school for access, correction or deletion
	if !strings.Contains(page, "៤. សិទ្ធិរបស់អ្នក៖ ការចូលមើល ការកែតម្រូវ និងការលុបទិន្នន័យ") || !strings.Contains(page, "ការិយាល័យរដ្ឋបាលនៃសាលារៀនរបស់កូនអ្នក") {
		t.Errorf("missing rights disclosure in Khmer")
	}

	// 5. Where to read more & contact school
	if !strings.Contains(page, "៥. ការទាក់ទង និងព័ត៌មានបន្ថែម") {
		t.Errorf("missing where to read more disclosure in Khmer")
	}
}

func TestPrivacyNotice_NoThirdPartyScriptOrTracker(t *testing.T) {
	app := newPrivacyTestApp()

	req := httptest.NewRequest(http.MethodGet, "/privacy", nil)
	resp, err := app.Test(req, 5000)
	if err != nil {
		t.Fatalf("unexpected error making GET /privacy: %v", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed reading response body: %v", err)
	}
	page := string(bodyBytes)

	// No third-party script or tracker on children/parent portal pages
	scriptSrcRegex := regexp.MustCompile(`<script[^>]+src=["']([^"']+)["']`)
	matches := scriptSrcRegex.FindAllStringSubmatch(page, -1)
	for _, m := range matches {
		src := m[1]
		if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "//") {
			t.Errorf("portal page loads an external third-party script src %q", src)
		}
	}

	// Ensure no trackers like google-analytics, gtag, hotjar, mixpanel, facebook pixel
	for _, tracker := range []string{"google-analytics", "googletagmanager", "gtag", "hotjar", "mixpanel", "fbevents"} {
		if strings.Contains(strings.ToLower(page), tracker) {
			t.Errorf("portal page references tracker %q", tracker)
		}
	}
}

func TestLayoutFooters_PrivacyLink(t *testing.T) {
	dummyChild := templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, `<div data-testid="portal-content">Portal Content</div>`)
		return err
	})

	t.Run("ParentLayout footer links to /privacy", func(t *testing.T) {
		var buf bytes.Buffer
		comp := layouts.ParentLayout("Parent Dashboard", "dashboard", "en", "John Doe", "Greenwood High")
		err := comp.Render(templ.WithChildren(context.Background(), dummyChild), &buf)
		if err != nil {
			t.Fatalf("failed to render ParentLayout: %v", err)
		}
		rendered := buf.String()
		if !strings.Contains(rendered, `<footer`) {
			t.Errorf("ParentLayout missing footer element")
		}
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("ParentLayout footer missing link to /privacy: %s", rendered)
		}
		if !strings.Contains(rendered, `Privacy Notice`) {
			t.Errorf("ParentLayout footer missing English text 'Privacy Notice'")
		}
	})

	t.Run("StudentLayout footer links to /privacy", func(t *testing.T) {
		var buf bytes.Buffer
		comp := layouts.StudentLayout("Student Dashboard", "dashboard", "en", "Jane Doe", "Greenwood High")
		err := comp.Render(templ.WithChildren(context.Background(), dummyChild), &buf)
		if err != nil {
			t.Fatalf("failed to render StudentLayout: %v", err)
		}
		rendered := buf.String()
		if !strings.Contains(rendered, `<footer`) {
			t.Errorf("StudentLayout missing footer element")
		}
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("StudentLayout footer missing link to /privacy: %s", rendered)
		}
		if !strings.Contains(rendered, `Privacy Notice`) {
			t.Errorf("StudentLayout footer missing English text 'Privacy Notice'")
		}
	})

	t.Run("ParentLayout footer links in Khmer", func(t *testing.T) {
		var buf bytes.Buffer
		comp := layouts.ParentLayout("Parent Dashboard", "dashboard", "km", "John Doe", "Greenwood High")
		err := comp.Render(templ.WithChildren(context.Background(), dummyChild), &buf)
		if err != nil {
			t.Fatalf("failed to render ParentLayout in Khmer: %v", err)
		}
		rendered := buf.String()
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("ParentLayout footer missing link to /privacy in Khmer: %s", rendered)
		}
		if !strings.Contains(rendered, `សេចក្តីជូនដំណឹងអំពីឯកជនភាព`) {
			t.Errorf("ParentLayout footer missing Khmer text 'សេចក្តីជូនដំណឹងអំពីឯកជនភាព'")
		}
	})
}

func TestParentRegistration_PrivacyLink(t *testing.T) {
	cfg := &config.Config{
		DefaultTenant: "greenwood.skool.app",
	}
	tenant := &domain.TenantData{
		Subdomain:  "greenwood",
		SchoolName: "Greenwood International School",
	}

	t.Run("ParentRegistration form links to /privacy", func(t *testing.T) {
		var buf bytes.Buffer
		comp := auth.ParentRegistration(cfg, tenant, "en", false, "")
		if err := comp.Render(context.Background(), &buf); err != nil {
			t.Fatalf("failed to render ParentRegistration: %v", err)
		}
		rendered := buf.String()
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("ParentRegistration form missing link to /privacy: %s", rendered)
		}
		if !strings.Contains(rendered, `Privacy Notice`) {
			t.Errorf("ParentRegistration form missing text 'Privacy Notice'")
		}
	})

	t.Run("ParentRegistration form links to /privacy in Khmer", func(t *testing.T) {
		var buf bytes.Buffer
		comp := auth.ParentRegistration(cfg, tenant, "km", false, "")
		if err := comp.Render(context.Background(), &buf); err != nil {
			t.Fatalf("failed to render ParentRegistration in Khmer: %v", err)
		}
		rendered := buf.String()
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("ParentRegistration form missing link to /privacy in Khmer: %s", rendered)
		}
		if !strings.Contains(rendered, `សេចក្តីជូនដំណឹងអំពីឯកជនភាព`) {
			t.Errorf("ParentRegistration form missing Khmer text 'សេចក្តីជូនដំណឹងអំពីឯកជនភាព'")
		}
	})

	t.Run("ParentRegistration sent confirmation links to /privacy", func(t *testing.T) {
		var buf bytes.Buffer
		comp := auth.ParentRegistration(cfg, tenant, "en", true, "")
		if err := comp.Render(context.Background(), &buf); err != nil {
			t.Fatalf("failed to render ParentRegistration sent state: %v", err)
		}
		rendered := buf.String()
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("ParentRegistration sent state missing link to /privacy: %s", rendered)
		}
	})

	t.Run("ParentRegistrationUnavailable links to /privacy", func(t *testing.T) {
		var buf bytes.Buffer
		comp := auth.ParentRegistrationUnavailable(cfg, tenant, "en")
		if err := comp.Render(context.Background(), &buf); err != nil {
			t.Fatalf("failed to render ParentRegistrationUnavailable: %v", err)
		}
		rendered := buf.String()
		if !strings.Contains(rendered, `href="/privacy"`) {
			t.Errorf("ParentRegistrationUnavailable missing link to /privacy: %s", rendered)
		}
	})
}

// TestEveryPortalPage_IncludesPrivacyFooterLink independently verifies acceptance criterion 4:
// QA opens each parent and student page and finds the link to /privacy in both English and Khmer.
func TestEveryPortalPage_IncludesPrivacyFooterLink(t *testing.T) {
	for _, lang := range []string{"en", "km"} {
		expectedLinkText := "Privacy Notice"
		if lang == "km" {
			expectedLinkText = "សេចក្តីជូនដំណឹងអំពីឯកជនភាព"
		}

		pages := []struct {
			name string
			comp templ.Component
		}{
			{"parent_dashboard", parent.Dashboard(parent.DashboardProps{Lang: lang, UserName: "Parent User"})},
			{"parent_children", parent.Children(parent.ChildrenProps{Lang: lang, UserName: "Parent User"})},
			{"parent_attendance", parent.Attendance(parent.AttendanceProps{Lang: lang, UserName: "Parent User"})},
			{"parent_progress", parent.Progress(parent.ProgressProps{Lang: lang, UserName: "Parent User"})},
			{"parent_tuition", parent.Tuition(parent.TuitionProps{Lang: lang, UserName: "Parent User"})},
			{"student_dashboard", student.Dashboard(student.DashboardProps{Lang: lang, UserName: "Student User"})},
			{"student_courses", student.Courses(lang, "Student User")},
			{"student_assignments", student.Assignments(student.AssignmentsPage{Lang: lang, UserName: "Student User"}, student.AssignmentsListData{})},
			{"student_grades", student.Grades(student.GradesProps{Lang: lang, UserName: "Student User"})},
			{"student_schedule", student.Schedule(lang, "Student User")},
		}

		for _, p := range pages {
			p := p
			t.Run(p.name+"_"+lang, func(t *testing.T) {
				var buf bytes.Buffer
				if err := p.comp.Render(context.Background(), &buf); err != nil {
					t.Fatalf("failed to render %s in %s: %v", p.name, lang, err)
				}
				rendered := buf.String()
				if !strings.Contains(rendered, `href="/privacy"`) {
					t.Errorf("%s in %s is missing link href=\"/privacy\"", p.name, lang)
				}
				if !strings.Contains(rendered, expectedLinkText) {
					t.Errorf("%s in %s is missing expected privacy text %q", p.name, lang, expectedLinkText)
				}
			})
		}
	}
}
