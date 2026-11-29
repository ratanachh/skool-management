package assessment_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandInAPIIsForStudentsOnly(t *testing.T) {
	t.Parallel()
	for user, role := range map[string]string{userTeacher: "TEACHER", userParent: "PARENT", userAdmin: "SCHOOL_ADMIN"} {
		repo := newHomeworkFixtureRepo(t)
		app, _ := newHomeworkPortalApp(t, repo)
		before := len(repo.submissions)
		req := httptest.NewRequest(http.MethodPost, submitPath(hwScience), strings.NewReader(`{"submission_text":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User-ID", user)
		req.Header.Set("X-User-Role", role)
		resp, err := app.Test(req, 10000)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || len(repo.submissions) != before {
			t.Errorf("%s: status %d, rows written %d", role, resp.StatusCode, len(repo.submissions)-before)
		}
	}
}
