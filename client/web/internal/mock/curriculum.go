package mock

import (
	"net/http"
	"strings"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

// mockClassSubjectMappings are the demo teacher mappings over the demo classes, subjects and staff:
// a whole-class mapping, a section's mapping, and one whose teacher left the school (staff-gone), so
// the page shows its "unknown teacher" label.
var mockClassSubjectMappings = []domain.ClassSubjectMapping{
	{ID: "map-1", ClassID: "cls-10", ClassName: "Grade 10", SubjectID: "sub-math", SubjectCode: "MTH", SubjectName: "Mathematics",
		SubjectNameKm: "គណិតវិទ្យា", TeacherID: mockString("staff-2")},
	{ID: "map-2", ClassID: "cls-10", ClassName: "Grade 10", SectionID: mockString("sec-10a"), SectionName: "Section A",
		SubjectID: "sub-ent", SubjectCode: "ENT-101", SubjectName: "Entrepreneurship & Microeconomics",
		SubjectNameKm: "សហគ្រិនភាព និងមីក្រូសេដ្ឋកិច្ច", TeacherID: mockString("staff-1")},
	{ID: "map-3", ClassID: "cls-11", ClassName: "Grade 11", SubjectID: "sub-phy", SubjectCode: "PHY", SubjectName: "Physics",
		TeacherID: mockString("staff-gone")},
}

const mockCurriculumMappingsPath = "/api/v1/academic/curriculum/mappings"

func mockString(value string) *string { return &value }

// serveClassSubjectMappings answers the teacher mapping page in explicit mock mode only (the caller
// checks it): the demo mappings narrowed by class, and an accepted write that stores nothing.
func serveClassSubjectMappings(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch {
	case path == mockCurriculumMappingsPath && r.Method == http.MethodGet:
		classID := r.URL.Query().Get("class_id")
		list := []domain.ClassSubjectMapping{}
		for _, mapping := range mockClassSubjectMappings {
			if classID == "" || mapping.ClassID == classID {
				list = append(list, mapping)
			}
		}
		writeMockData(w, http.StatusOK, list, nil)
	case path == mockCurriculumMappingsPath && r.Method == http.MethodPost:
		writeMockData(w, http.StatusCreated, map[string]string{"id": "map-new"}, nil)
	case strings.HasPrefix(path, mockCurriculumMappingsPath+"/") && r.Method == http.MethodDelete:
		writeMockData(w, http.StatusOK, map[string]string{"message": "Curriculum mapping deleted successfully"}, nil)
	default:
		return false
	}
	return true
}
