package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/assessment/domain"
)

func TestPeriodRuleNeedsStaffID(t *testing.T) {
	t.Parallel()
	if domain.DenyScope().CanTakePeriod(nil) || domain.DenyScope().CanTakePeriod([]string{""}) {
		t.Error("a scope with no staff ID must hold no period, free or unassigned")
	}
	if !domain.AdminScope().CanTakePeriod([]string{"stf-2"}) {
		t.Error("the admin scope bypasses the slot rule")
	}
}

func TestScopeRules(t *testing.T) {
	t.Parallel()
	teacher := domain.NewTeacherScope("stf-1", []domain.ScopeGrant{
		{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: domain.GrantSourceMapping},
		{ClassID: "c1", SectionID: "", SubjectID: "m2", Source: domain.GrantSourceMapping},
		{ClassID: "c2", SectionID: "s3", SubjectID: "", Source: domain.GrantSourceHeadTeacher},
		{ClassID: "c3", SectionID: "s5", SubjectID: "m1", Source: domain.GrantSourceTimetable},
		{ClassID: "c4", SectionID: "", SubjectID: "", Source: domain.GrantSourceHeadTeacher}, // malformed: dropped
		{ClassID: "c4", SectionID: "s7", SubjectID: "", Source: domain.GrantSourceMapping},   // malformed: dropped
	}, []domain.ScopeClassSubject{{ClassID: "c1", SubjectID: "m2"}})
	noStaff := domain.NewTeacherScope("", []domain.ScopeGrant{{ClassID: "c1", SectionID: "s1", SubjectID: "m1", Source: domain.GrantSourceMapping}}, nil)

	tests := []struct {
		name  string
		scope domain.Scope
		check func(domain.Scope) bool
		want  bool
	}{
		{"section mapping covers its section", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s1", "m1") }, true},
		{"section mapping does not cover another section", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s2", "m1") }, false},
		{"empty section grant covers every section", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s9", "m2") }, true},
		{"another subject is not covered", teacher, func(s domain.Scope) bool { return s.CanTeach("c1", "s1", "m3") }, false},
		{"another class is not covered", teacher, func(s domain.Scope) bool { return s.CanTeach("c9", "s1", "m1") }, false},
		{"timetable grant teaches", teacher, func(s domain.Scope) bool { return s.CanTeach("c3", "s5", "m1") }, true},
		{"head teacher does not teach", teacher, func(s domain.Scope) bool { return s.CanTeach("c2", "s3", "") }, false},
		{"malformed grants are dropped", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c4", "s7", domain.ModeDaily, "") }, false},
		{"any section: held in one section", teacher, func(s domain.Scope) bool { return s.CanTeachInAnySection("c1", "m1") }, true},
		{"any section: not held", teacher, func(s domain.Scope) bool { return s.CanTeachInAnySection("c2", "m1") }, false},
		{"whole class: listed", teacher, func(s domain.Scope) bool { return s.CanTeachWholeClass("c1", "m2") }, true},
		{"whole class: one section only", teacher, func(s domain.Scope) bool { return s.CanTeachWholeClass("c1", "m1") }, false},
		{"DAILY: head teacher", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c2", "s3", domain.ModeDaily, "") }, true},
		{"DAILY: head teacher of another section", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c2", "s4", domain.ModeDaily, "") }, false},
		{"DAILY: subject teacher of the section", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModeDaily, "") }, true},
		{"DAILY: whole-class subject teacher", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s2", domain.ModeDaily, "") }, true},
		{"DAILY: another class", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c9", "s1", domain.ModeDaily, "") }, false},
		{"PERIOD: taught subject", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModePeriod, "m1") }, true},
		{"PERIOD: untaught subject", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModePeriod, "m3") }, false},
		{"PERIOD: no subject", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModePeriod, "") }, false},
		{"PERIOD: head teacher only", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c2", "s3", domain.ModePeriod, "m1") }, false},
		{"unknown mode", teacher, func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", "WEEKLY", "m1") }, false},
		{"no staff ID holds nothing", noStaff, func(s domain.Scope) bool { return s.CanTeach("c1", "s1", "m1") }, false},
		{"deny scope holds nothing", domain.DenyScope(), func(s domain.Scope) bool { return s.CanTakeAttendance("c1", "s1", domain.ModeDaily, "") }, false},
		{"deny scope is not admin", domain.DenyScope(), func(s domain.Scope) bool { return s.IsAdmin() }, false},
		{"admin teaches anything", domain.AdminScope(), func(s domain.Scope) bool { return s.CanTeach("c9", "s9", "m9") }, true},
		{"admin takes any attendance", domain.AdminScope(), func(s domain.Scope) bool { return s.CanTakeAttendance("c9", "s9", domain.ModePeriod, "m9") }, true},
		{"admin whole class", domain.AdminScope(), func(s domain.Scope) bool { return s.CanTeachWholeClass("c9", "m9") }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.check(tt.scope); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
	if teacher.StaffID() != "stf-1" || domain.AdminScope().StaffID() != "" || noStaff.StaffID() != "" {
		t.Error("StaffID: want the teacher's own, and empty for admin and staffless scopes")
	}
}

func TestScope_SectionsFor(t *testing.T) {
	t.Parallel()
	scope := domain.NewTeacherScope("stf-1", []domain.ScopeGrant{
		{ClassID: "c1", SectionID: "s1", SubjectID: "math", Source: domain.GrantSourceMapping},
		{ClassID: "c1", SectionID: "s2", SubjectID: "math", Source: domain.GrantSourceTimetable},
		{ClassID: "c1", SectionID: "s1", SubjectID: "math", Source: domain.GrantSourceTimetable},
		{ClassID: "c1", SectionID: "s3", SubjectID: "", Source: domain.GrantSourceHeadTeacher},
	}, nil)

	got := scope.SectionsFor("c1", "math")
	if len(got) != 2 || got[0] != "s1" || got[1] != "s2" {
		t.Errorf("SectionsFor(c1, math) = %v, want [s1 s2]", got)
	}
	if other := scope.SectionsFor("c1", "eng"); len(other) != 0 {
		t.Errorf("SectionsFor(c1, eng) = %v, want empty", other)
	}
	if adm := domain.AdminScope().SectionsFor("c1", "math"); len(adm) != 0 {
		t.Errorf("AdminScope().SectionsFor = %v, want nil", adm)
	}
}

func TestAttendanceReadRules(t *testing.T) {
	t.Parallel()
	teacher := domain.NewTeacherScope("stf-1", []domain.ScopeGrant{
		{ClassID: "c1", SectionID: "s1", SubjectID: "math", Source: domain.GrantSourceMapping},
	}, nil)
	head := domain.NewTeacherScope("stf-h", []domain.ScopeGrant{
		{ClassID: "c1", SectionID: "s1", Source: domain.GrantSourceHeadTeacher},
	}, nil)
	tests := []struct {
		name    string
		scope   domain.Scope
		class   string
		section string
		mode    domain.AttendanceMode
		subject string
		want    bool
	}{
		{"teacher reads DAILY of own section", teacher, "c1", "s1", domain.ModeDaily, "", true},
		{"teacher cannot read DAILY of another section", teacher, "c1", "s2", domain.ModeDaily, "", false},
		{"teacher cannot read DAILY of another class", teacher, "c2", "s1", domain.ModeDaily, "", false},
		{"teacher reads PERIOD of own subject", teacher, "c1", "s1", domain.ModePeriod, "math", true},
		{"teacher cannot read PERIOD of another subject", teacher, "c1", "s1", domain.ModePeriod, "art", false},
		{"head teacher reads PERIOD of any subject in own section", head, "c1", "s1", domain.ModePeriod, "art", true},
		{"head teacher cannot read another section", head, "c1", "s2", domain.ModePeriod, "art", false},
		{"admin reads everything", domain.AdminScope(), "c9", "s9", domain.ModePeriod, "art", true},
		{"deny scope reads nothing", domain.DenyScope(), "c1", "s1", domain.ModeDaily, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.scope.CanReadAttendance(tt.class, tt.section, tt.mode, tt.subject); got != tt.want {
				t.Errorf("CanReadAttendance = %v, want %v", got, tt.want)
			}
		})
	}
	if !teacher.CanSeeClass("c1") || teacher.CanSeeClass("c2") || teacher.CanSeeClass("") {
		t.Error("CanSeeClass must hold only the classes with a grant")
	}
	if !domain.AdminScope().CanSeeClass("c2") || domain.DenyScope().CanSeeClass("c1") {
		t.Error("CanSeeClass: admin sees every class, deny scope none")
	}
	if !teacher.CanSeeSection("c1", "s1") || teacher.CanSeeSection("c1", "s2") || teacher.CanSeeSection("", "s1") {
		t.Error("CanSeeSection must hold only the sections the teacher teaches in")
	}
}
