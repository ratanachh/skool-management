package handler_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// TestQA_Subj_PortalPages_ShowAndFallback verifies INC1-20, INC1-22, INC1-23, and INC1-24 render
// subject names when sent by the backend and still return 200 when subject_name is empty (academic down).
func TestQA_Subj_PortalPages_ShowAndFallback(t *testing.T) {
	t.Run("INC1-20 parent progress", func(t *testing.T) {
		gw, _ := newProgressGateway(t)
		app := parentApp(t, gw)

		status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		if !strings.Contains(body, "Mathematics") || !strings.Contains(body, "History") {
			t.Errorf("expected homework and exam subject names in body")
		}

		// Clear subject names (academic-service down): page still renders 200.
		for i := range gw.homework[progressChildA] {
			gw.homework[progressChildA][i].Assignment.SubjectName = ""
		}
		key := progressChildA + "/" + progressExamA
		for i := range gw.results[key] {
			gw.results[key][i].SubjectName = ""
		}
		status, body = getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA)
		if status != http.StatusOK {
			t.Fatalf("empty subject_name status = %d, want 200", status)
		}
		if !strings.Contains(body, `data-testid="exam-panel"`) {
			t.Errorf("expected exam panel to render even without subject names")
		}
	})

	t.Run("INC1-22 student dashboard", func(t *testing.T) {
		gw := newStudentHomeGateway()
		app := parentApp(t, gw)

		status, body := getAs(t, app, "student", "/student/")
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		if !strings.Contains(body, "Mathematics") || !strings.Contains(body, "Khmer Literature") {
			t.Errorf("expected due-soon subject names on student dashboard")
		}

		for i := range gw.homework {
			gw.homework[i].Assignment.SubjectName = ""
		}
		status, body = getAs(t, app, "student", "/student/")
		if status != http.StatusOK {
			t.Fatalf("empty subject_name status = %d, want 200", status)
		}
		if !strings.Contains(body, "Fractions worksheet") {
			t.Errorf("expected homework title to render even without subject name")
		}
	})

	t.Run("INC1-23 student assignments list and detail", func(t *testing.T) {
		gw := newStudentAssignmentsGateway()
		studentAssignmentsSeed(gw)
		app := studentAssignmentsApp(t, gw)

		status, body := getAs(t, app, "student", "/student/assignments")
		if status != http.StatusOK {
			t.Fatalf("list status = %d, want 200", status)
		}
		if !strings.Contains(body, "Mathematics") || !strings.Contains(body, "Biology") {
			t.Errorf("expected subject names on student assignments list")
		}
		status, body = getAs(t, app, "student", "/student/assignments/hw-graded")
		if status != http.StatusOK {
			t.Fatalf("detail status = %d, want 200", status)
		}
		if !strings.Contains(body, "Biology") {
			t.Errorf("expected subject name on student assignment detail")
		}

		for i := range gw.homework {
			gw.homework[i].Assignment.SubjectName = ""
		}
		status, body = getAs(t, app, "student", "/student/assignments")
		if status != http.StatusOK || !strings.Contains(body, "Fractions worksheet") {
			t.Errorf("list empty subject_name failed: status=%d", status)
		}
		status, body = getAs(t, app, "student", "/student/assignments/hw-graded")
		if status != http.StatusOK || !strings.Contains(body, "Plant cell diagram") {
			t.Errorf("detail empty subject_name failed: status=%d", status)
		}
	})

	t.Run("INC1-24 student grades", func(t *testing.T) {
		gw := newFakeGradesGateway()
		app := parentApp(t, gw)

		status, body := getAs(t, app, "student", "/student/grades?exam="+gradesExamA)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200", status)
		}
		if !strings.Contains(body, "Khmer Literature") || !strings.Contains(body, "Applied Geometry") {
			t.Errorf("expected subject names on student grades page")
		}

		for i := range gw.results[gradesExamA] {
			gw.results[gradesExamA][i].SubjectName = ""
		}
		gw.cards[gradesExamA].Subjects = []domain.PortalSubjectScoreReport{
			{SubjectID: "sub-1", SubjectName: "", MarksObtained: 73.5, MaxMarks: 80, Grade: "B+"},
		}
		status, body = getAs(t, app, "student", "/student/grades?exam="+gradesExamA)
		if status != http.StatusOK {
			t.Fatalf("empty subject_name status = %d, want 200", status)
		}
		if !strings.Contains(body, "73.5 / 80") {
			t.Errorf("expected marks to render even without subject names")
		}
	})
}
