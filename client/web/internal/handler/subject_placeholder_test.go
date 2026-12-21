package handler_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

type subjPhLangCase struct {
	lang string
	want string
}

func subjPhLangCases() []subjPhLangCase {
	return []subjPhLangCase{
		{lang: "en", want: i18n.T("en", "common.subjectUnknown")},
		{lang: "km", want: i18n.T("km", "common.subjectUnknown")},
	}
}

func TestSubjPh_ParentProgress(t *testing.T) {
	past := time.Now().AddDate(0, 0, -2).UTC()
	future := time.Now().AddDate(0, 0, 3).UTC()

	for _, tc := range subjPhLangCases() {
		t.Run(tc.lang, func(t *testing.T) {
			gw, _ := newProgressGateway(t)
			gw.homework[progressChildA] = []domain.PortalHomeworkItem{
				{Assignment: &domain.PortalAssignment{ID: "hw-present", Title: "Cell Essay", SubjectName: "Biology", DueDate: future}},
				{Assignment: &domain.PortalAssignment{ID: "hw-missing", Title: "Mystery Task", SubjectName: "", DueDate: past}},
			}
			gw.results[progressChildA+"/"+progressExamA] = []domain.PortalExamResult{
				{ID: "res-present", SubjectName: "Chemistry", MarksObtained: 88, MaxMarks: 100, Grade: "A"},
				{ID: "res-missing", SubjectName: "", MarksObtained: 72, MaxMarks: 100, Grade: "B"},
			}
			app := parentApp(t, gw)

			status, body := getAs(t, app, "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA, tc.lang)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertProgressContains(t, body, "Biology", "Chemistry", tc.want)
			// homework + the result's phone card + the result's table row
			if got := strings.Count(body, tc.want); got != 3 {
				t.Errorf("expected shared placeholder three times (homework, result card, result row), got %d", got)
			}
			assertNotContains(t, body, "— ·", `<td class="px-4 sm:px-6 py-3 font-semibold text-white">—</td>`, `<td class="px-4 sm:px-6 py-3 font-semibold text-white"></td>`)
		})
	}
}

func TestSubjPh_StudentDashboard(t *testing.T) {
	now := time.Now()

	for _, tc := range subjPhLangCases() {
		t.Run(tc.lang, func(t *testing.T) {
			gw := newStudentHomeGateway()
			gw.homework = []domain.PortalHomeworkItem{
				{Assignment: &domain.PortalAssignment{ID: "a-present", Title: "Fractions worksheet", SubjectName: "Mathematics", DueDate: now.Add(48 * time.Hour)}},
				{Assignment: &domain.PortalAssignment{ID: "a-missing", Title: "Unlabelled worksheet", SubjectName: "", DueDate: now.Add(24 * time.Hour)}},
			}
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", "/student/", tc.lang)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertContains(t, body, "Mathematics", "Fractions worksheet", "Unlabelled worksheet", tc.want)
			if got := strings.Count(body, tc.want); got != 1 {
				t.Errorf("expected shared placeholder once for missing subject, got %d", got)
			}
		})
	}
}

func TestSubjPh_StudentAssignments(t *testing.T) {
	future := time.Now().AddDate(0, 0, 5).UTC()

	for _, tc := range subjPhLangCases() {
		t.Run(tc.lang, func(t *testing.T) {
			gw := newStudentAssignmentsGateway()
			gw.homework = []domain.PortalHomeworkItem{
				{Assignment: &domain.PortalAssignment{ID: "hw-present", Title: "Timeline notes", SubjectName: "History", DueDate: future, Status: "PUBLISHED"}},
				{Assignment: &domain.PortalAssignment{ID: "hw-missing", Title: "Blank subject task", SubjectName: "", DueDate: future, Status: "PUBLISHED"}},
			}
			app := studentAssignmentsApp(t, gw)

			t.Run("list", func(t *testing.T) {
				status, body := getAs(t, app, "student", "/student/assignments", tc.lang)
				if status != http.StatusOK {
					t.Fatalf("expected 200, got %d", status)
				}
				assertContains(t, body, "History", "Timeline notes", "Blank subject task", tc.want)
				if got := strings.Count(body, tc.want); got != 1 {
					t.Errorf("expected shared placeholder once in list, got %d", got)
				}
			})

			t.Run("detail_present", func(t *testing.T) {
				status, body := getAs(t, app, "student", "/student/assignments/hw-present", tc.lang)
				if status != http.StatusOK {
					t.Fatalf("expected 200, got %d", status)
				}
				assertContains(t, body, "Timeline notes", "History")
				assertNotContains(t, body, tc.want)
			})

			t.Run("detail_empty", func(t *testing.T) {
				status, body := getAs(t, app, "student", "/student/assignments/hw-missing", tc.lang)
				if status != http.StatusOK {
					t.Fatalf("expected 200, got %d", status)
				}
				assertContains(t, body, "Blank subject task", i18n.T(tc.lang, "common.subject"), tc.want)
				assertNotContains(t, body, `<dd class="text-zinc-200"></dd>`)
			})
		})
	}
}

func TestSubjPh_StudentGrades(t *testing.T) {
	for _, tc := range subjPhLangCases() {
		t.Run(tc.lang, func(t *testing.T) {
			gw := newFakeGradesGateway()
			gw.results[gradesExamA] = []domain.PortalExamResult{
				{ID: "r-present", ExamID: gradesExamA, SubjectName: "Physics", MarksObtained: 91, MaxMarks: 100, Grade: "A"},
				{ID: "r-missing", ExamID: gradesExamA, SubjectName: "", MarksObtained: 64, MaxMarks: 100, Grade: "C"},
			}
			app := parentApp(t, gw)

			status, body := getAs(t, app, "student", "/student/grades", tc.lang)
			if status != http.StatusOK {
				t.Fatalf("expected 200, got %d", status)
			}
			assertContains(t, body, "Physics", tc.want)
			// Rendered once in the desktop table and once in the mobile card list.
			if got := strings.Count(body, tc.want); got != 2 {
				t.Errorf("expected shared placeholder twice (table + mobile card), got %d", got)
			}
			assertNotContains(t, body,
				`<td class="px-3 py-3 font-semibold text-white"></td>`,
				`<span class="text-sm font-semibold text-white"></span>`,
			)
		})
	}
}

// Every portal page that shows a subject shows its Khmer name in km and the other name when the
// subject has none (ui.SubjectNameIn); en never shows the Khmer name.
func TestPortalPagesShowTheKhmerSubjectNameInKhmer(t *testing.T) {
	const en, km, other = "Physics", "រូបវិទ្យា", "Chemistry"
	future := time.Now().AddDate(0, 0, 2).UTC()
	homework := func() []domain.PortalHomeworkItem {
		return []domain.PortalHomeworkItem{
			{Assignment: &domain.PortalAssignment{ID: "hw-km", Title: "Forces sheet", SubjectName: en, SubjectNameKm: km, DueDate: future, Status: "PUBLISHED"}},
			{Assignment: &domain.PortalAssignment{ID: "hw-en", Title: "Acids sheet", SubjectName: other, DueDate: future.Add(time.Hour), Status: "PUBLISHED"}},
		}
	}
	results := func(examID string) []domain.PortalExamResult {
		return []domain.PortalExamResult{
			{ID: "r-km", ExamID: examID, SubjectName: en, SubjectNameKm: km, MarksObtained: 91, MaxMarks: 100, Grade: "A"},
			{ID: "r-en", ExamID: examID, SubjectName: other, MarksObtained: 64, MaxMarks: 100, Grade: "C"},
		}
	}
	pages := []struct {
		name string
		get  func(t *testing.T, lang string) string
	}{
		{"parent progress", func(t *testing.T, lang string) string {
			gw, _ := newProgressGateway(t)
			gw.homework[progressChildA] = homework()
			gw.results[progressChildA+"/"+progressExamA] = results(progressExamA)
			_, body := getAs(t, parentApp(t, gw), "parent", "/parent/progress?child="+progressChildA+"&exam="+progressExamA, lang)
			return body
		}},
		{"student dashboard", func(t *testing.T, lang string) string {
			gw := newStudentHomeGateway()
			gw.homework = homework()
			_, body := getAs(t, parentApp(t, gw), "student", "/student/", lang)
			return body
		}},
		{"student assignments", func(t *testing.T, lang string) string {
			gw := newStudentAssignmentsGateway()
			gw.homework = homework()
			_, body := getAs(t, studentAssignmentsApp(t, gw), "student", "/student/assignments", lang)
			return body
		}},
		{"student assignment detail", func(t *testing.T, lang string) string {
			gw := newStudentAssignmentsGateway()
			gw.homework = homework()
			_, detail := getAs(t, studentAssignmentsApp(t, gw), "student", "/student/assignments/hw-km", lang)
			_, other := getAs(t, studentAssignmentsApp(t, gw), "student", "/student/assignments/hw-en", lang)
			return detail + other
		}},
		{"student grades", func(t *testing.T, lang string) string {
			gw := newFakeGradesGateway()
			gw.results[gradesExamA] = results(gradesExamA)
			_, body := getAs(t, parentApp(t, gw), "student", "/student/grades", lang)
			return body
		}},
	}
	for _, page := range pages {
		t.Run(page.name, func(t *testing.T) {
			body := page.get(t, "km")
			assertContains(t, body, km, other)
			assertNotContains(t, body, en)
			body = page.get(t, "en")
			assertContains(t, body, en, other)
			assertNotContains(t, body, km)
		})
	}
}
