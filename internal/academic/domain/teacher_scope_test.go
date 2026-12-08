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
