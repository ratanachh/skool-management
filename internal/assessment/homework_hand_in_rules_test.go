package assessment_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

func TestHandInRefusesLinksThatAreNotPlainHTTPS(t *testing.T) {
	t.Parallel()
	for _, link := range []string{"http://e.example", "HTTPS://e.example", "//e.example", "javascript:alert(1)", "data:text/html,x", "https://a@e.example", `https://e.example\\@x`, " https://e.example", `https://e.example\n`} {
		repo := newHomeworkFixtureRepo(t)
		app, _ := newHomeworkPortalApp(t, repo)
		before := countStudentSubmissions(t, repo, examSchoolA, studentMine)
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent,
			body: `{"submission_text":"answer","submission_file_url":"` + link + `"}`})
		if got.status != http.StatusBadRequest || !strings.Contains(got.body, domain.ErrInvalidSubmissionLink.Error()) {
			t.Errorf("link %s: %d %s, want 400", link, got.status, got.body)
		}
		if n := countStudentSubmissions(t, repo, examSchoolA, studentMine); n != before {
			t.Errorf("link %s: %d rows written", link, n-before)
		}
	}
}

func TestHandInIgnoresIdentityAndStatusInTheBody(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	seeded := map[string]bool{}
	for id := range repo.submissions {
		seeded[id] = true
	}
	got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(hwScience), user: userStudent,
		body: `{"submission_text":"answer","student_id":"other","school_id":"other","status":"GRADED","marks_obtained":20}`})
	if got.status != http.StatusCreated {
		t.Fatalf("status %d %s", got.status, got.body)
	}
	for id, s := range repo.submissions {
		if seeded[id] {
			continue
		}
		if s.AssignmentID != hwScience || (s.StudentID != studentMine || s.SchoolID != examSchoolA || s.Status != domain.SubmissionStatusSubmitted || s.MarksObtained != nil) {
			t.Errorf("stored %+v", s)
		}
	}
}

func TestHandInRefusalsAreIdenticalForEveryForeignHomework(t *testing.T) {
	t.Parallel()
	repo := newHomeworkFixtureRepo(t)
	app, _ := newHomeworkPortalApp(t, repo)
	first := ""
	for _, id := range []string{hwOtherClass, hwOtherSectionID, hwOtherSchool, hwDraft, hwClosed, "unknown"} {
		got := doSubmissionRequest(t, app, submissionReq{method: http.MethodPost, path: submitPath(id), user: userStudent, body: `{"submission_text":"x"}`})
		if first == "" {
			first = got.body
		}
		if got.status != http.StatusNotFound || got.body != first {
			t.Errorf("%s: %d %s, want 404 %s", id, got.status, got.body, first)
		}
	}
}
