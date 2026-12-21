package service_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

func TestAcademicService_StudyMaterialsAndDigitalContent(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	class, _ := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	subj, _ := svc.CreateSubject(ctx, schoolID, "actor-1", service.CreateSubjectDTO{Code: "ENG-101", Name: "English Literature"})
	teacherID := "usr-teacher-john"

	// 1. Upload study material
	mat, err := svc.CreateStudyMaterial(ctx, schoolID, asAdmin, service.CreateStudyMaterialDTO{
		TeacherID:     teacherID,
		ClassID:       class.ID,
		SubjectID:     subj.ID,
		Title:         "Macbeth Act I Analysis PDF",
		Description:   "Comprehensive reading notes and annotations",
		MaterialType:  domain.MaterialTypeDocument,
		FileURL:       "https://cdn.greenwood.edu/materials/macbeth-act1.pdf",
		FileSizeBytes: 1048576,
		MimeType:      "application/pdf",
		UnitChapter:   "Shakespearean Tragedy",
		Topic:         "Act I",
		Status:        domain.MaterialStatusPublished,
	})
	if err != nil {
		t.Fatalf("CreateStudyMaterial() failed: %v", err)
	}
	if mat.DownloadCount != 0 {
		t.Errorf("Expected initial download count 0, got %d", mat.DownloadCount)
	}

	// 2. Fetch and verify download count increments
	fetched, err := svc.GetStudyMaterial(ctx, schoolID, asAdmin, mat.ID)
	if err != nil {
		t.Fatalf("GetStudyMaterial() failed: %v", err)
	}
	if fetched.DownloadCount != 1 {
		t.Errorf("Expected download count 1 after fetch, got %d", fetched.DownloadCount)
	}

	// 3. List materials
	list, err := svc.ListStudyMaterials(ctx, schoolID, asAdmin, teacherID, class.ID, subj.ID, "PUBLISHED")
	if err != nil || len(list) != 1 {
		t.Fatalf("Expected 1 published study material, got %d (err: %v)", len(list), err)
	}
}

// fakeLearners stands in for member-service's student lookups. authorized answers
// GetAuthorizedStudents (authErr fails it); students answers GetStudent by ID (studentErr fails it,
// a missing ID is not found). asked records each GetAuthorizedStudents call.
type fakeLearners struct {
	authorized *memberclient.AuthorizedStudents
	authErr    error
	students   map[string]memberclient.Student
	studentErr error
	asked      []string // "school/user"
}

func (f *fakeLearners) GetAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*memberclient.AuthorizedStudents, error) {
	f.asked = append(f.asked, schoolID+"/"+userID)
	return f.authorized, f.authErr
}

func (f *fakeLearners) GetStudent(ctx context.Context, schoolID string, studentID string) (*memberclient.Student, error) {
	if f.studentErr != nil {
		return nil, f.studentErr
	}
	st, ok := f.students[studentID]
	if !ok {
		return nil, errors.New("student not found")
	}
	return &st, nil
}

// Students and parents list and read only the visible materials of the classes member-service puts
// them (or their children) in, plus the school's materials with no class. A user linked to no
// student sees nothing, and when member-service cannot answer the request fails closed.
func TestStudyMaterials_LearnersScopedToTheirClasses(t *testing.T) {
	t.Parallel()
	const school = "school-a"
	seed := func() *mockAcademicRepository {
		repo := newMockAcademicRepository()
		add := func(id string, class string, section string, status domain.MaterialStatus) {
			repo.materials[id] = &domain.StudyMaterial{ID: id, SchoolID: school, TeacherID: "stf-1", ClassID: class, SectionID: section,
				SubjectID: "s", Title: id, FileURL: "https://example.test/" + id, Status: status}
		}
		add("mat-class-a", "class-a", "", domain.MaterialStatusPublished)
		add("mat-class-a-sec-1", "class-a", "sec-1", domain.MaterialStatusPublished)
		add("mat-class-a-sec-2", "class-a", "sec-2", domain.MaterialStatusPublished)
		add("mat-class-a-draft", "class-a", "", domain.MaterialStatusDraft)
		add("mat-class-b", "class-b", "", domain.MaterialStatusPublished)
		add("mat-school", "", "", domain.MaterialStatusPublished)
		return repo
	}
	enrolment := map[string]memberclient.Student{
		"st-a1":      {ID: "st-a1", ClassID: "class-a", SectionID: "sec-1"},
		"st-b":       {ID: "st-b", ClassID: "class-b"},
		"st-nowhere": {ID: "st-nowhere"},
	}
	student := service.Caller{UserID: "u-1", Role: rbac.RoleStudent}
	parent := service.Caller{UserID: "u-2", Role: rbac.RoleParent}
	tests := []struct {
		name     string
		caller   service.Caller
		learners *fakeLearners // nil: no learner directory wired
		want     []string
		wantErr  error
	}{
		{name: "student sees their class, their section and the school's",
			caller: student, learners: &fakeLearners{authorized: &memberclient.AuthorizedStudents{Role: "STUDENT", StudentIDs: []string{"st-a1"}}, students: enrolment},
			want: []string{"mat-class-a", "mat-class-a-sec-1", "mat-school"}},
		{name: "student of class B sees nothing of class A",
			caller: student, learners: &fakeLearners{authorized: &memberclient.AuthorizedStudents{Role: "STUDENT", StudentIDs: []string{"st-b"}}, students: enrolment},
			want: []string{"mat-class-b", "mat-school"}},
		{name: "parent sees each child's class",
			caller: parent, learners: &fakeLearners{authorized: &memberclient.AuthorizedStudents{Role: "PARENT", StudentIDs: []string{"st-a1", "st-b"}}, students: enrolment},
			want: []string{"mat-class-a", "mat-class-a-sec-1", "mat-class-b", "mat-school"}},
		{name: "child with no class or unknown to member-service adds nothing",
			caller: parent, learners: &fakeLearners{authorized: &memberclient.AuthorizedStudents{Role: "PARENT", StudentIDs: []string{"st-nowhere", "st-gone"}}, students: enrolment},
			want: []string{"mat-school"}},
		{name: "user linked to no student sees nothing",
			caller: student, learners: &fakeLearners{authErr: memberclient.ErrAccessDenied}},
		{name: "empty authorized set sees nothing",
			caller: parent, learners: &fakeLearners{authorized: &memberclient.AuthorizedStudents{Role: "PARENT"}}},
		{name: "member-service down on the authorized lookup",
			caller: student, learners: &fakeLearners{authErr: memberclient.ErrUnavailable}, wantErr: domain.ErrLearnerScopeUnavailable},
		{name: "member-service answers an unexpected status",
			caller: student, learners: &fakeLearners{authErr: errors.New("member-service returned status 500")}, wantErr: domain.ErrLearnerScopeUnavailable},
		{name: "member-service down on the student lookup",
			caller: parent, learners: &fakeLearners{authorized: &memberclient.AuthorizedStudents{StudentIDs: []string{"st-a1"}}, studentErr: memberclient.ErrUnavailable},
			wantErr: domain.ErrLearnerScopeUnavailable},
		{name: "no learner directory configured", caller: student, wantErr: domain.ErrLearnerScopeUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := seed()
			opts := []service.Option{service.WithStaffDirectory(&mockStaffDirectory{})}
			if tt.learners != nil {
				opts = append(opts, service.WithLearnerDirectory(tt.learners))
			}
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, &mockOutboxAppender{}, opts...)
			ctx := context.Background()

			list, err := svc.ListStudyMaterials(ctx, school, tt.caller, "", "", "", "")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("list err = %v, want %v", err, tt.wantErr)
			}
			got := make([]string, 0, len(list))
			for _, m := range list {
				got = append(got, m.ID)
			}
			slices.Sort(got)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("listed %v, want %v", got, want)
			}

			for id := range repo.materials {
				_, err := svc.GetStudyMaterial(ctx, school, tt.caller, id)
				switch {
				case tt.wantErr != nil:
					if !errors.Is(err, tt.wantErr) {
						t.Errorf("get %s: err = %v, want %v", id, err, tt.wantErr)
					}
				case slices.Contains(tt.want, id):
					if err != nil {
						t.Errorf("get %s: %v, want it", id, err)
					}
				default:
					if !errors.Is(err, domain.ErrMaterialNotFound) {
						t.Errorf("get %s: err = %v, want not found", id, err)
					}
				}
			}
			for id, m := range repo.materials {
				if m.DownloadCount != 0 && !slices.Contains(tt.want, id) {
					t.Errorf("a hidden material %s was counted as read", id)
				}
			}
			if tt.learners != nil {
				for _, asked := range tt.learners.asked {
					if asked != school+"/"+tt.caller.UserID {
						t.Errorf("member-service asked about %s, want the caller in their school", asked)
					}
				}
			}
		})
	}
}
