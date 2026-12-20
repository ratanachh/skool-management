package domain_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

func TestClassScope_Covers(t *testing.T) {
	t.Parallel()
	scope := domain.NewClassScope([]domain.ClassSection{
		{ClassID: "cls-7"},                     // every section of grade 7
		{ClassID: "cls-8", SectionID: "sec-b"}, // only 8B
		{SectionID: "sec-x"},                   // no class: ignored
	})
	tests := []struct {
		name    string
		scope   domain.ClassScope
		class   string
		section string
		want    bool
	}{
		{name: "whole-class grant covers any section", scope: scope, class: "cls-7", section: "sec-a", want: true},
		{name: "whole-class grant covers a student with no section", scope: scope, class: "cls-7", want: true},
		{name: "section grant covers its section", scope: scope, class: "cls-8", section: "sec-b", want: true},
		{name: "section grant does not cover another section", scope: scope, class: "cls-8", section: "sec-a", want: false},
		{name: "section grant does not cover a student with no section", scope: scope, class: "cls-8", want: false},
		{name: "a class not granted", scope: scope, class: "cls-9", section: "sec-b", want: false},
		{name: "a student with no class", scope: scope, section: "sec-x", want: false},
		{name: "the zero scope covers nothing", scope: domain.ClassScope{}, class: "cls-7", section: "sec-a", want: false},
		{name: "the whole-school scope covers everyone", scope: domain.WholeSchoolScope(), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.scope.Covers(tt.class, tt.section); got != tt.want {
				t.Errorf("Covers(%q, %q) = %v, want %v", tt.class, tt.section, got, tt.want)
			}
		})
	}
	if scope.CoversStudent(nil) {
		t.Errorf("CoversStudent(nil) = true")
	}
}

// jsonFields returns the JSON field names of v's type.
func jsonFields(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// fillAll sets every string, time and slice field of the struct v points to, so a view built from
// it shows every field it copies.
func fillAll(v any) {
	rv := reflect.ValueOf(v).Elem()
	now := time.Date(1990, 1, 2, 0, 0, 0, 0, time.UTC)
	for i := range rv.NumField() {
		f := rv.Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("x-" + rv.Type().Field(i).Name)
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int:
			f.SetInt(7)
		case reflect.Pointer:
			if f.Type() == reflect.TypeOf(&now) {
				f.Set(reflect.ValueOf(&now))
			}
		case reflect.Slice:
			if f.Type().Elem().Kind() == reflect.String {
				f.Set(reflect.ValueOf([]string{"x"}))
			}
		}
	}
}

func TestTeacherViews_ShowOnlyTheAllowListedFields(t *testing.T) {
	t.Parallel()
	student := &domain.Student{KYCDocuments: []domain.KYCDocument{{FileName: "birth.pdf"}}}
	fillAll(student)
	guardian := &domain.Guardian{}
	fillAll(guardian)
	staff := &domain.StaffMember{EmergencyContact: &domain.EmergencyContact{Name: "Kin"}, KYCDocuments: []domain.KYCDocument{{FileName: "id.pdf"}}}
	fillAll(staff)

	tests := []struct {
		name string
		view any
		want []string
	}{
		{name: "student: name, class and photo", view: domain.NewStudentTeacherView(student),
			want: []string{"class_id", "class_name", "first_name", "id", "last_name", "photo_url", "section_id", "section_name"}},
		{name: "guardian: name, relationship and contact", view: domain.NewGuardianTeacherView(guardian),
			want: []string{"email", "first_name", "id", "last_name", "phone", "relationship"}},
		{name: "staff: work details only", view: domain.NewStaffTeacherView(staff),
			want: []string{"department", "designation", "email", "employee_code", "first_name", "gender", "homeroom_section_id", "id",
				"joining_date", "last_name", "phone", "qualification", "role", "school_id", "status", "subject_ids"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := jsonFields(t, tt.view); !slices.Equal(got, tt.want) {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestTeacherViewLists_AreNeverNil(t *testing.T) {
	t.Parallel()
	for name, list := range map[string]any{
		"students":  domain.StudentTeacherViews(nil),
		"guardians": domain.GuardianTeacherViews(nil),
		"staff":     domain.StaffTeacherViews(nil),
	} {
		raw, _ := json.Marshal(list)
		if string(raw) != "[]" {
			t.Errorf("%s of nil = %s, want []", name, raw)
		}
	}
}
