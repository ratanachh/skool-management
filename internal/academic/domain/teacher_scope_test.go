package domain_test

import (
	"reflect"
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func TestBuildTeacherScope(t *testing.T) {
	t.Parallel()
	mapping := func(class string, section string, subject string) domain.TeacherGrant {
		return domain.TeacherGrant{ClassID: class, SectionID: section, SubjectID: subject, Source: domain.GrantSourceMapping}
	}
	sections := map[string][]string{"c1": {"s1", "s2"}, "c2": {"s3"}, "c3": {}}
	tests := []struct {
		name          string
		staffID       string
		grants        []domain.TeacherGrant
		wantGrants    int
		wantClassWide []domain.ClassSubject
	}{
		{name: "no staff row: empty", staffID: "", grants: []domain.TeacherGrant{mapping("c1", "", "m1")}, wantClassWide: []domain.ClassSubject{}},
		{name: "mapping with no section is class-wide", staffID: "stf", grants: []domain.TeacherGrant{mapping("c1", "", "m1")}, wantGrants: 1,
			wantClassWide: []domain.ClassSubject{{ClassID: "c1", SubjectID: "m1"}}},
		{name: "one section of two is not class-wide", staffID: "stf", grants: []domain.TeacherGrant{mapping("c1", "s1", "m1")}, wantGrants: 1, wantClassWide: []domain.ClassSubject{}},
		{name: "every section is class-wide", staffID: "stf", grants: []domain.TeacherGrant{
			mapping("c1", "s1", "m1"), {ClassID: "c1", SectionID: "s2", SubjectID: "m1", Source: domain.GrantSourceTimetable}}, wantGrants: 2,
			wantClassWide: []domain.ClassSubject{{ClassID: "c1", SubjectID: "m1"}}},
		{name: "duplicates are merged", staffID: "stf", grants: []domain.TeacherGrant{mapping("c2", "s3", "m1"), mapping("c2", "s3", "m1")}, wantGrants: 1,
			wantClassWide: []domain.ClassSubject{{ClassID: "c2", SubjectID: "m1"}}},
		{name: "head teacher never makes a subject class-wide", staffID: "stf", grants: []domain.TeacherGrant{
			{ClassID: "c2", SectionID: "s3", SubjectID: "ignored", Source: domain.GrantSourceHeadTeacher}}, wantGrants: 1, wantClassWide: []domain.ClassSubject{}},
		{name: "a class with no sections needs a whole-class grant", staffID: "stf", grants: []domain.TeacherGrant{mapping("c3", "s9", "m1")}, wantGrants: 1, wantClassWide: []domain.ClassSubject{}},
		{name: "malformed grants are dropped", staffID: "stf", grants: []domain.TeacherGrant{
			mapping("", "s1", "m1"), mapping("c1", "s1", ""), {ClassID: "c1", Source: domain.GrantSourceHeadTeacher}}, wantGrants: 0, wantClassWide: []domain.ClassSubject{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			scope := domain.BuildTeacherScope(tt.staffID, tt.grants, sections)
			if scope.StaffID != tt.staffID || len(scope.Grants) != tt.wantGrants {
				t.Errorf("scope = %+v, want staff %q and %d grants", scope, tt.staffID, tt.wantGrants)
			}
			if !reflect.DeepEqual(scope.ClassWide, tt.wantClassWide) {
				t.Errorf("class_wide = %+v, want %+v", scope.ClassWide, tt.wantClassWide)
			}
			for _, g := range scope.Grants {
				if g.Source == domain.GrantSourceHeadTeacher && g.SubjectID != "" {
					t.Errorf("head-teacher grant kept a subject: %+v", g)
				}
			}
		})
	}
}

func TestTeacherScopeCanTeach(t *testing.T) {
	t.Parallel()
	// c1 has sections s1 and s2. The teacher holds math in all of c1, science only in s1, and heads
	// s2 (which grants no subject), and history in both s1 and s2. c2 has no sections; the teacher holds art there.
	scope := domain.BuildTeacherScope("stf-1", []domain.TeacherGrant{
		{ClassID: "c1", SubjectID: "math", Source: domain.GrantSourceMapping},
		{ClassID: "c1", SectionID: "s1", SubjectID: "sci", Source: domain.GrantSourceTimetable},
		{ClassID: "c1", SectionID: "s2", Source: domain.GrantSourceHeadTeacher},
		{ClassID: "c1", SectionID: "s1", SubjectID: "hist", Source: domain.GrantSourceTimetable},
		{ClassID: "c1", SectionID: "s2", SubjectID: "hist", Source: domain.GrantSourceTimetable},
		{ClassID: "c2", SubjectID: "art", Source: domain.GrantSourceMapping},
	}, map[string][]string{"c1": {"s1", "s2"}})
	tests := []struct {
		name                    string
		class, section, subject string
		want                    bool
	}{
		{"a whole-class grant covers each section", "c1", "s2", "math", true},
		{"a whole-class grant covers the whole class", "c1", "", "math", true},
		{"a section grant covers its section", "c1", "s1", "sci", true},
		{"a section grant does not cover another section", "c1", "s2", "sci", false},
		{"a section grant does not cover the whole class", "c1", "", "sci", false},
		{"section grants in every section cover the whole class", "c1", "", "hist", true},
		{"heading a section grants no subject", "c1", "s2", "pe", false},
		{"a class with no sections, taken whole", "c2", "", "art", true},
		{"a subject taught elsewhere", "c2", "", "math", false},
		{"no class", "", "", "math", false},
		{"no subject", "c1", "s1", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := scope.CanTeach(tt.class, tt.section, tt.subject); got != tt.want {
				t.Errorf("CanTeach(%q, %q, %q) = %v, want %v", tt.class, tt.section, tt.subject, got, tt.want)
			}
		})
	}
	if domain.EmptyTeacherScope("").CanTeach("c1", "s1", "math") {
		t.Error("an empty scope teaches something")
	}
	var none *domain.TeacherScope
	if none.CanTeach("c1", "s1", "math") {
		t.Error("a nil scope teaches something")
	}
}
