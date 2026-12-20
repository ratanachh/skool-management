package domain_test

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

// In-Memory Mock Repository for Unit Testing
type mockMemberRepository struct {
	mu              sync.RWMutex
	staff           map[string]*domain.StaffMember
	leaves          map[string]*domain.StaffLeave
	reviews         map[string]*domain.PerformanceReview
	students        map[string]*domain.Student
	guardians       map[string]*domain.Guardian
	links           map[string]*domain.StudentGuardian
	leaveRequests   map[string]*domain.StudentLeaveRequest
	ptmAppointments map[string]*domain.PTMAppointment
}

func newMockMemberRepository() *mockMemberRepository {
	return &mockMemberRepository{
		staff:           make(map[string]*domain.StaffMember),
		leaves:          make(map[string]*domain.StaffLeave),
		reviews:         make(map[string]*domain.PerformanceReview),
		students:        make(map[string]*domain.Student),
		guardians:       make(map[string]*domain.Guardian),
		links:           make(map[string]*domain.StudentGuardian),
		leaveRequests:   make(map[string]*domain.StudentLeaveRequest),
		ptmAppointments: make(map[string]*domain.PTMAppointment),
	}
}

func (m *mockMemberRepository) CreateStudent(ctx context.Context, student *domain.Student) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.students[student.ID] = student
	return nil
}

func (m *mockMemberRepository) CreateGuardian(ctx context.Context, guardian *domain.Guardian) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.guardians[guardian.ID] = guardian
	return nil
}

func (m *mockMemberRepository) LinkStudentGuardian(ctx context.Context, mapping *domain.StudentGuardian) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := mapping.StudentID + ":" + mapping.GuardianID
	m.links[key] = mapping
	return nil
}

// -------------------------------------------------------------
// Fixtures
// -------------------------------------------------------------

const testSchoolID = "tenant-greenwood-uuid-001"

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
