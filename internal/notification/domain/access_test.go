package domain_test

import (
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/notification/domain"
)

func TestClassScope_Posts(t *testing.T) {
	t.Parallel()
	teacher := domain.NewTeacherScope([]domain.ClassSection{{ClassID: "c1"}, {ClassID: "c2", SectionID: "a"}, {}})
	student := domain.NewMemberScope([]domain.ClassSection{{ClassID: "c1", SectionID: "a"}, {ClassID: "c3"}, {}})
	tests := []struct {
		name           string
		scope          domain.ClassScope
		class, section string
		reads, writes  bool
	}{
		{"teacher, whole class post of their whole class", teacher, "c1", "", true, true},
		{"teacher, section post of their whole class", teacher, "c1", "z", true, true},
		{"teacher, whole class post of a class with their section", teacher, "c2", "", true, false},
		{"teacher, their section", teacher, "c2", "a", true, true},
		{"teacher, another section", teacher, "c2", "b", false, false},
		{"teacher, another class", teacher, "c9", "", false, false},
		{"teacher, no class", teacher, "", "", false, false},
		{"student, whole class post", student, "c1", "", true, false},
		// Writes are only asked of teacher scopes; a student is refused by role before that.
		{"student, own section", student, "c1", "a", true, true},
		{"student, another section", student, "c1", "b", false, false},
		{"student without a section, whole class post", student, "c3", "", true, false},
		{"student without a section, a section post", student, "c3", "a", false, false},
		{"school", domain.WholeSchoolScope(), "c9", "x", true, true},
		{"nothing", domain.ClassScope{}, "c1", "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.scope.ReadsPost(tt.class, tt.section); got != tt.reads {
				t.Errorf("ReadsPost = %v, want %v", got, tt.reads)
			}
			if got := tt.scope.WritesPost(tt.class, tt.section); got != tt.writes {
				t.Errorf("WritesPost = %v, want %v", got, tt.writes)
			}
		})
	}
}

func TestClassScope_TeachesAndClasses(t *testing.T) {
	t.Parallel()
	teacher := domain.NewTeacherScope([]domain.ClassSection{{ClassID: "c1"}, {ClassID: "c2", SectionID: "a"}})
	tests := []struct {
		name       string
		enrolments []domain.ClassSection
		want       bool
	}{
		{"a member of their whole class", []domain.ClassSection{{ClassID: "c1", SectionID: "q"}}, true},
		{"a member of their section", []domain.ClassSection{{ClassID: "c2", SectionID: "a"}}, true},
		{"a member of another section", []domain.ClassSection{{ClassID: "c2", SectionID: "b"}}, false},
		{"a member of the class with no section", []domain.ClassSection{{ClassID: "c2"}}, false},
		{"one of several children", []domain.ClassSection{{ClassID: "c9"}, {ClassID: "c2", SectionID: "a"}}, true},
		{"no class", []domain.ClassSection{{}}, false},
		{"nobody", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := teacher.Teaches(tt.enrolments); got != tt.want {
				t.Errorf("Teaches = %v, want %v", got, tt.want)
			}
		})
	}
	if !domain.WholeSchoolScope().Teaches([]domain.ClassSection{{ClassID: "x"}}) || domain.WholeSchoolScope().Teaches(nil) {
		t.Error("the whole school teaches every enrolled member and nobody else")
	}
	member := domain.NewMemberScope([]domain.ClassSection{{ClassID: "c1", SectionID: "a"}})
	if !member.InAnyClass([]string{"c9", "c1"}) || member.InAnyClass([]string{"c2"}) || member.InAnyClass(nil) {
		t.Error("InAnyClass does not follow the member's classes")
	}
	if !domain.WholeSchoolScope().InAnyClass([]string{"x"}) {
		t.Error("the whole school is in every class")
	}
}

func TestAudience_Sees(t *testing.T) {
	t.Parallel()
	inC1 := domain.NewMemberScope([]domain.ClassSection{{ClassID: "c1", SectionID: "a"}})
	student := domain.StudentAudience(inC1)
	parent := domain.ParentAudience(inC1)
	staff := domain.StaffAudience()
	tests := []struct {
		audience domain.TargetAudience
		classes  []string
		// what student, parent, staff and nobody see as an announcement, then as an event.
		ann, ev [4]bool
	}{
		{domain.AudienceAll, nil, [4]bool{true, true, true, false}, [4]bool{true, true, true, false}},
		{domain.AudienceStudents, nil, [4]bool{true, false, true, false}, [4]bool{true, false, true, false}},
		{domain.AudienceParents, nil, [4]bool{false, true, true, false}, [4]bool{false, true, true, false}},
		{domain.AudienceTeachers, nil, [4]bool{false, false, true, false}, [4]bool{false, false, true, false}},
		{domain.AudienceSpecificClasses, []string{"c1"}, [4]bool{true, true, true, false}, [4]bool{false, false, true, false}},
		{domain.AudienceSpecificClasses, []string{"c2"}, [4]bool{false, false, true, false}, [4]bool{false, false, true, false}},
	}
	for _, tt := range tests {
		t.Run(string(tt.audience)+" "+strings.Join(tt.classes, ","), func(t *testing.T) {
			t.Parallel()
			ann := &domain.Announcement{TargetAudience: tt.audience, ClassIDs: tt.classes}
			ev := &domain.CalendarEvent{TargetAudience: tt.audience}
			for i, who := range []domain.Audience{student, parent, staff, {}} {
				if got := who.SeesAnnouncement(ann); got != tt.ann[i] {
					t.Errorf("viewer %d sees announcement = %v, want %v", i, got, tt.ann[i])
				}
				if got := who.SeesEvent(ev); got != tt.ev[i] {
					t.Errorf("viewer %d sees event = %v, want %v", i, got, tt.ev[i])
				}
			}
		})
	}
	if staff.SeesAnnouncement(nil) || staff.SeesEvent(nil) {
		t.Error("nothing is seen in a missing record")
	}
}
