package service_test

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// directory stands in for academic-service's teacher scope and member-service's directory, for
// school s1: admin; teacher t1 teaches all of class c1, teacher t2 section c2/b; student st1 is in
// c1/a with parent p1; student st2 is in c2/a with parent p2. down fails every lookup.
type directory struct {
	down  bool
	calls atomic.Int32
}

var errDirectoryDown = errors.New("connection refused")

func (d *directory) TeacherScope(_ context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error) {
	d.calls.Add(1)
	if d.down {
		return nil, errDirectoryDown
	}
	if schoolID != "s1" {
		return &academicclient.TeacherScope{}, nil
	}
	switch userID {
	case "t1":
		return &academicclient.TeacherScope{StaffID: "stf-t1", ClassWide: []academicclient.ClassSubject{{ClassID: "c1", SubjectID: "m"}}}, nil
	case "t2":
		return &academicclient.TeacherScope{StaffID: "stf-t2", Grants: []academicclient.TeacherGrant{{ClassID: "c2", SectionID: "b", Source: "head_teacher"}}}, nil
	}
	return &academicclient.TeacherScope{}, nil
}

func (d *directory) StaffProfileByUser(_ context.Context, schoolID string, userID string) (memberclient.StaffProfile, error) {
	d.calls.Add(1)
	if d.down {
		return memberclient.StaffProfile{}, errDirectoryDown
	}
	if schoolID != "s1" {
		return memberclient.StaffProfile{}, nil
	}
	return map[string]memberclient.StaffProfile{
		"admin": {StaffID: "stf-admin", Role: "SCHOOL_ADMIN", Name: "Ada"},
		"t1":    {StaffID: "stf-t1", Role: "TEACHER", Name: "Tia"},
		"t2":    {StaffID: "stf-t2", Role: "TEACHER", Name: "Tom"},
	}[userID], nil
}

func (d *directory) GetAuthorizedStudents(_ context.Context, schoolID string, userID string) (*memberclient.AuthorizedStudents, error) {
	d.calls.Add(1)
	if d.down {
		return nil, errDirectoryDown
	}
	families := map[string]*memberclient.AuthorizedStudents{
		"st1": {Role: "STUDENT", StudentIDs: []string{"st1"}},
		"st2": {Role: "STUDENT", StudentIDs: []string{"st2"}},
		"p1":  {Role: "PARENT", StudentIDs: []string{"st1"}},
		"p2":  {Role: "PARENT", StudentIDs: []string{"st2"}},
	}
	if f, ok := families[userID]; ok && schoolID == "s1" {
		return f, nil
	}
	return nil, memberclient.ErrAccessDenied
}

func (d *directory) GetStudent(_ context.Context, _ string, studentID string) (*memberclient.Student, error) {
	d.calls.Add(1)
	if d.down {
		return nil, errDirectoryDown
	}
	switch studentID {
	case "st1":
		return &memberclient.Student{ID: "st1", FirstName: "Sam", ClassID: "c1", SectionID: "a"}, nil
	case "st2":
		return &memberclient.Student{ID: "st2", FirstName: "Sue", ClassID: "c2", SectionID: "a"}, nil
	}
	return nil, errors.New("student not found")
}

var (
	callAdmin   = service.Caller{SchoolID: "s1", UserID: "admin", Role: rbac.RoleSchoolAdmin}
	callSuper   = service.Caller{SchoolID: "s1", UserID: "root", Role: rbac.RoleSuperAdmin}
	callT1      = service.Caller{SchoolID: "s1", UserID: "t1", Role: rbac.RoleTeacher}
	callT2      = service.Caller{SchoolID: "s1", UserID: "t2", Role: rbac.RoleTeacher}
	callSt1     = service.Caller{SchoolID: "s1", UserID: "st1", Role: rbac.RoleStudent}
	callSt2     = service.Caller{SchoolID: "s1", UserID: "st2", Role: rbac.RoleStudent}
	callP1      = service.Caller{SchoolID: "s1", UserID: "p1", Role: rbac.RoleParent}
	callP2      = service.Caller{SchoolID: "s1", UserID: "p2", Role: rbac.RoleParent}
	callNoRole  = service.Caller{SchoolID: "s1", UserID: "x"}
	callOtherSc = service.Caller{SchoolID: "s2", UserID: "admin", Role: rbac.RoleSchoolAdmin}
	// callFakeSt claims STUDENT in the token but member-service knows them as a parent of st1.
	callFakeSt = service.Caller{SchoolID: "s1", UserID: "p1", Role: rbac.RoleStudent}
)

type accessFixture struct {
	repo *mockCommunicationRepository
	dir  *directory
	acc  *service.CommunicationAccess
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	repo := newMockCommunicationRepository()
	dir := &directory{}
	return &accessFixture{repo: repo, dir: dir, acc: service.NewCommunicationAccess(newCommunicationServiceForTest(repo), dir, dir)}
}

func TestCommunicationAccess_OnlyAdminsWriteAnnouncementsAndEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tt := range []struct {
		who     service.Caller
		allowed bool
	}{
		{callAdmin, true}, {callSuper, true},
		{callT1, false}, {callSt1, false}, {callP1, false}, {callNoRole, false},
	} {
		t.Run(string(tt.who.Role)+" "+tt.who.UserID, func(t *testing.T) {
			t.Parallel()
			f := newAccessFixture(t)
			start := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
			f.repo.announcements["a1"] = &domain.Announcement{ID: "a1", SchoolID: "s1", Title: "t", Content: "c", Priority: domain.PriorityNormal, TargetAudience: domain.AudienceAll}
			f.repo.events["e1"] = &domain.CalendarEvent{ID: "e1", SchoolID: "s1", Title: "t", EventType: domain.EventTypeExam, TargetAudience: domain.AudienceAll, StartDateTime: start, EndDateTime: start}

			_, errCreateAnn := f.acc.CreateAnnouncement(ctx, tt.who, service.CreateAnnouncementDTO{Title: "n", Content: "c"})
			_, errUpdateAnn := f.acc.UpdateAnnouncement(ctx, tt.who, "a1", service.UpdateAnnouncementDTO{Title: "x"})
			_, errCreateEv := f.acc.CreateCalendarEvent(ctx, tt.who, service.CreateCalendarEventDTO{Title: "n", StartDateTime: start, EndDateTime: start})
			_, errUpdateEv := f.acc.UpdateCalendarEvent(ctx, tt.who, "e1", service.UpdateCalendarEventDTO{Title: "x"})
			errDeleteAnn := f.acc.DeleteAnnouncement(ctx, tt.who, "a1")
			errDeleteEv := f.acc.DeleteCalendarEvent(ctx, tt.who, "e1")
			for name, err := range map[string]error{
				"create announcement": errCreateAnn, "update announcement": errUpdateAnn, "delete announcement": errDeleteAnn,
				"create event": errCreateEv, "update event": errUpdateEv, "delete event": errDeleteEv,
			} {
				if tt.allowed && err != nil {
					t.Errorf("%s: %v", name, err)
				}
				if !tt.allowed && !errors.Is(err, domain.ErrForbidden) {
					t.Errorf("%s: err = %v, want ErrForbidden", name, err)
				}
			}
			if !tt.allowed && (len(f.repo.announcements) != 1 || f.repo.announcements["a1"].Title != "t" || len(f.repo.events) != 1) {
				t.Error("a refused write changed stored data")
			}
		})
	}
}

func TestCommunicationAccess_TheAuthorIsTheCaller(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	start := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	ann, err := f.acc.CreateAnnouncement(ctx, callAdmin, service.CreateAnnouncementDTO{Title: "t", Content: "c", PublishedByUserID: "t1", PublisherName: "Fake"})
	if err != nil || ann.PublishedByUserID != "admin" || ann.PublisherName != "" {
		t.Errorf("announcement = %+v, %v", ann, err)
	}
	ev, err := f.acc.CreateCalendarEvent(ctx, callAdmin, service.CreateCalendarEventDTO{Title: "t", StartDateTime: start, EndDateTime: start, CreatedByUserID: "t1"})
	if err != nil || ev.CreatedByUserID != "admin" {
		t.Errorf("event = %+v, %v", ev, err)
	}
	post, err := f.acc.CreateStreamPost(ctx, callT1, service.CreateStreamPostDTO{ClassID: "c1", Title: "t", Content: "c", TeacherID: "t2", TeacherName: "Fake"})
	if err != nil || post.TeacherID != "t1" || post.TeacherName != "" {
		t.Errorf("post = %+v, %v", post, err)
	}
}

func TestCommunicationAccess_ReadersSeeOnlyTheirAudience(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	for id, a := range map[string]*domain.Announcement{
		"all":      {TargetAudience: domain.AudienceAll},
		"teachers": {TargetAudience: domain.AudienceTeachers},
		"parents":  {TargetAudience: domain.AudienceParents},
		"students": {TargetAudience: domain.AudienceStudents},
		"c1":       {TargetAudience: domain.AudienceSpecificClasses, ClassIDs: []string{"c1"}},
		"c2":       {TargetAudience: domain.AudienceSpecificClasses, ClassIDs: []string{"c2"}},
		"pt":       {TargetAudience: domain.AudienceGroups, Audiences: []domain.TargetAudience{domain.AudienceParents, domain.AudienceTeachers}},
		"st":       {TargetAudience: domain.AudienceGroups, Audiences: []domain.TargetAudience{domain.AudienceStudents, domain.AudienceTeachers}},
	} {
		a.ID, a.SchoolID, a.Title, a.Content, a.Priority = id, "s1", id, "c", domain.PriorityNormal
		f.repo.announcements[id] = a
	}
	for id, aud := range map[string]domain.TargetAudience{
		"all": domain.AudienceAll, "teachers": domain.AudienceTeachers, "parents": domain.AudienceParents,
		"students": domain.AudienceStudents, "classes": domain.AudienceSpecificClasses,
	} {
		f.repo.events[id] = &domain.CalendarEvent{ID: id, SchoolID: "s1", Title: id, EventType: domain.EventTypeExam, TargetAudience: aud}
	}
	staffAnns := []string{"all", "c1", "c2", "parents", "pt", "st", "students", "teachers"}
	staffEvents := []string{"all", "classes", "parents", "students", "teachers"}
	tests := []struct {
		who    service.Caller
		anns   []string
		events []string
	}{
		{callAdmin, staffAnns, staffEvents},
		// A teacher reads what is meant for teachers or a class they teach (t1 teaches c1), while
		// every calendar event stays visible to staff.
		{callT1, []string{"all", "c1", "pt", "st", "teachers"}, staffEvents},
		{callSt1, []string{"all", "c1", "st", "students"}, []string{"all", "students"}},
		{callSt2, []string{"all", "c2", "st", "students"}, []string{"all", "students"}},
		{callP1, []string{"all", "c1", "parents", "pt"}, []string{"all", "parents"}},
		{callP2, []string{"all", "c2", "parents", "pt"}, []string{"all", "parents"}},
		{callFakeSt, []string{"all", "st", "students"}, []string{"all", "students"}},
		{callNoRole, nil, nil},
		{callOtherSc, nil, nil},
	}
	for _, tt := range tests {
		t.Run(string(tt.who.Role)+" "+tt.who.UserID+" "+tt.who.SchoolID, func(t *testing.T) {
			t.Parallel()
			list, err := f.acc.ListAnnouncements(ctx, tt.who, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, a := range list {
				got = append(got, a.ID)
			}
			sort.Strings(got)
			if strings.Join(got, ",") != strings.Join(tt.anns, ",") {
				t.Errorf("announcements = %v, want %v", got, tt.anns)
			}
			for id := range f.repo.announcements {
				_, err := f.acc.GetAnnouncement(ctx, tt.who, id)
				if want := slices.Contains(tt.anns, id); want != (err == nil) {
					t.Errorf("GetAnnouncement(%s) = %v, want readable %v", id, err, want)
				}
				if err != nil && !errors.Is(err, domain.ErrAnnouncementNotFound) {
					t.Errorf("GetAnnouncement(%s) refused with %v, want not found", id, err)
				}
			}
			events, err := f.acc.ListCalendarEvents(ctx, tt.who, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			got = nil
			for _, e := range events {
				got = append(got, e.ID)
			}
			sort.Strings(got)
			if strings.Join(got, ",") != strings.Join(tt.events, ",") {
				t.Errorf("events = %v, want %v", got, tt.events)
			}
			for id := range f.repo.events {
				_, err := f.acc.GetCalendarEvent(ctx, tt.who, id)
				if want := slices.Contains(tt.events, id); want != (err == nil) {
					t.Errorf("GetCalendarEvent(%s) = %v, want readable %v", id, err, want)
				}
				if err != nil && !errors.Is(err, domain.ErrEventNotFound) {
					t.Errorf("GetCalendarEvent(%s) refused with %v, want not found", id, err)
				}
			}
			feed, err := f.acc.ExportICalFeed(ctx, tt.who, "S")
			if err != nil || strings.Count(feed, "BEGIN:VEVENT") != len(tt.events) {
				t.Errorf("feed holds %d events, want %d (%v)", strings.Count(feed, "BEGIN:VEVENT"), len(tt.events), err)
			}
		})
	}
	t.Run("an expired announcement stays readable by id for admins only", func(t *testing.T) {
		t.Parallel()
		g := newAccessFixture(t)
		past := time.Now().Add(-time.Hour)
		g.repo.announcements["expired"] = &domain.Announcement{ID: "expired", SchoolID: "s1", Title: "t", Content: "c", TargetAudience: domain.AudienceAll, ExpiresAt: &past}
		if _, err := g.acc.GetAnnouncement(ctx, callAdmin, "expired"); err != nil {
			t.Errorf("admin: %v", err)
		}
		for _, who := range []service.Caller{callT1, callSt1, callP1} {
			if _, err := g.acc.GetAnnouncement(ctx, who, "expired"); !errors.Is(err, domain.ErrAnnouncementNotFound) {
				t.Errorf("%s: %v", who.UserID, err)
			}
		}
	})
}

func TestCommunicationAccess_ClassStreamsBelongToTheirClass(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	for id, p := range map[string]*domain.ClassStreamPost{
		"c1":   {ClassID: "c1", TeacherID: "t1"},
		"c1-a": {ClassID: "c1", SectionID: "a", TeacherID: "t1"},
		"c1-b": {ClassID: "c1", SectionID: "b", TeacherID: "t1"},
		"c2":   {ClassID: "c2", TeacherID: "admin"},
		"c2-a": {ClassID: "c2", SectionID: "a", TeacherID: "admin"},
		"c2-b": {ClassID: "c2", SectionID: "b", TeacherID: "t2"},
	} {
		p.ID, p.SchoolID, p.Title, p.Content = id, "s1", id, "c"
		f.repo.streamPosts[id] = p
	}
	all := []string{"c1", "c1-a", "c1-b", "c2", "c2-a", "c2-b"}
	tests := []struct {
		who  service.Caller
		read []string
	}{
		{callAdmin, all},
		{callT1, []string{"c1", "c1-a", "c1-b"}},
		{callT2, []string{"c2", "c2-b"}},
		{callSt1, []string{"c1", "c1-a"}},
		{callP1, []string{"c1", "c1-a"}},
		{callSt2, []string{"c2", "c2-a"}},
		{callP2, []string{"c2", "c2-a"}},
		{callFakeSt, nil},
		{callNoRole, nil},
		{callOtherSc, nil},
	}
	for _, tt := range tests {
		t.Run(string(tt.who.Role)+" "+tt.who.UserID+" "+tt.who.SchoolID, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, class := range []string{"c1", "c2"} {
				list, err := f.acc.ListStreamPosts(ctx, tt.who, class, "")
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range list {
					got = append(got, p.ID)
				}
			}
			sort.Strings(got)
			if strings.Join(got, ",") != strings.Join(tt.read, ",") {
				t.Errorf("listed = %v, want %v", got, tt.read)
			}
			for _, id := range all {
				_, err := f.acc.GetStreamPost(ctx, tt.who, id)
				if want := slices.Contains(tt.read, id); want != (err == nil) {
					t.Errorf("GetStreamPost(%s) = %v, want readable %v", id, err, want)
				}
				if err != nil && !errors.Is(err, domain.ErrStreamPostNotFound) {
					t.Errorf("GetStreamPost(%s) refused with %v, want not found", id, err)
				}
			}
		})
	}
}

func TestCommunicationAccess_TeachersPostToTheirClassesAndChangeOnlyTheirPosts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tt := range []struct {
		name             string
		who              service.Caller
		class, section   string
		wantErr          error
		wantRepoUnchaged bool
	}{
		{"teacher in their whole class", callT1, "c1", "", nil, false},
		{"teacher in a section of their whole class", callT1, "c1", "z", nil, false},
		{"teacher in another class", callT1, "c2", "", domain.ErrForbidden, true},
		{"section teacher in their section", callT2, "c2", "b", nil, false},
		{"section teacher in the whole class", callT2, "c2", "", domain.ErrForbidden, true},
		{"section teacher in another section", callT2, "c2", "a", domain.ErrForbidden, true},
		{"teacher without a class", callT1, "", "", domain.ErrInvalidStreamPost, true},
		{"admin anywhere", callAdmin, "c9", "", nil, false},
		{"student", callSt1, "c1", "", domain.ErrForbidden, true},
		{"parent", callP1, "c1", "", domain.ErrForbidden, true},
		{"no role", callNoRole, "c1", "", domain.ErrForbidden, true},
		{"teacher of another school", service.Caller{SchoolID: "s2", UserID: "t1", Role: rbac.RoleTeacher}, "c1", "", domain.ErrForbidden, true},
	} {
		t.Run("post: "+tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAccessFixture(t)
			_, err := f.acc.CreateStreamPost(ctx, tt.who, service.CreateStreamPostDTO{ClassID: tt.class, SectionID: tt.section, Title: "t", Content: "c"})
			if !errors.Is(err, tt.wantErr) || (err == nil) != (tt.wantErr == nil) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantRepoUnchaged && len(f.repo.streamPosts) != 0 {
				t.Error("a refused post was stored")
			}
		})
	}
	for _, tt := range []struct {
		name    string
		who     service.Caller
		wantErr error
	}{
		{"author", callT1, nil},
		{"another teacher", callT2, domain.ErrStreamPostNotFound},
		{"admin", callAdmin, nil},
		{"student", callSt1, domain.ErrForbidden},
		{"parent", callP1, domain.ErrForbidden},
		{"another school's admin", callOtherSc, domain.ErrStreamPostNotFound},
	} {
		t.Run("delete: "+tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAccessFixture(t)
			f.repo.streamPosts["p"] = &domain.ClassStreamPost{ID: "p", SchoolID: "s1", ClassID: "c1", TeacherID: "t1", Title: "t", Content: "c"}
			err := f.acc.DeleteStreamPost(ctx, tt.who, "p")
			if !errors.Is(err, tt.wantErr) || (err == nil) != (tt.wantErr == nil) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if _, kept := f.repo.streamPosts["p"]; kept != (tt.wantErr != nil) {
				t.Errorf("post kept = %v", kept)
			}
		})
	}
}

func TestCommunicationAccess_MessagesFollowRelationships(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tests := []struct {
		name               string
		who                service.Caller
		to                 string
		wantErr            error
		wantRole, wantName string
		wantSender         string
	}{
		{"admin to a parent", callAdmin, "p2", nil, "PARENT", "", "Ada"},
		{"teacher to a parent outside their classes", callT1, "p2", nil, "PARENT", "", "Tia"},
		{"teacher to a student", callT1, "st2", nil, "STUDENT", "Sue", "Tia"},
		{"parent to their child's teacher", callP1, "t1", nil, "TEACHER", "Tia", ""},
		{"parent to an admin", callP1, "admin", nil, "SCHOOL_ADMIN", "Ada", ""},
		{"parent to another class's teacher", callP1, "t2", domain.ErrRecipientNotAllowed, "", "", ""},
		{"parent to a student", callP1, "st2", domain.ErrRecipientNotAllowed, "", "", ""},
		{"parent to a stranger", callP1, "ghost", domain.ErrRecipientNotAllowed, "", "", ""},
		{"student to their teacher", callSt1, "t1", nil, "TEACHER", "Tia", "Sam"},
		{"student to an admin", callSt1, "admin", nil, "SCHOOL_ADMIN", "Ada", "Sam"},
		{"student to a section teacher of another section", callSt2, "t2", domain.ErrRecipientNotAllowed, "", "", ""},
		{"student to a parent", callSt1, "p1", domain.ErrRecipientNotAllowed, "", "", ""},
		{"token student who is a parent in the school", callFakeSt, "t1", domain.ErrRecipientNotAllowed, "", "", ""},
		{"admin to a stranger", callAdmin, "ghost", domain.ErrRecipientNotFound, "", "", ""},
		{"another school's admin to a parent", callOtherSc, "p1", domain.ErrRecipientNotFound, "", "", ""},
		{"no role", callNoRole, "t1", domain.ErrForbidden, "", "", ""},
		{"to themselves", callT1, "t1", domain.ErrInvalidDirectMessage, "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newAccessFixture(t)
			msg, err := f.acc.SendDirectMessage(ctx, tt.who, service.SendDirectMessageDTO{RecipientID: tt.to, RecipientRole: "SUPER_ADMIN", RecipientName: "Principal", Content: "hi"})
			if !errors.Is(err, tt.wantErr) || (err == nil) != (tt.wantErr == nil) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				if len(f.repo.messages) != 0 {
					t.Error("a refused message was stored")
				}
				return
			}
			if msg.RecipientRole != tt.wantRole || msg.RecipientName != tt.wantName || msg.SenderName != tt.wantSender ||
				msg.SenderID != tt.who.UserID || msg.SenderRole != string(tt.who.Role) || msg.SchoolID != "s1" {
				t.Errorf("message = %+v", msg)
			}
		})
	}
	t.Run("a message without a recipient or content is refused before any lookup", func(t *testing.T) {
		t.Parallel()
		f := newAccessFixture(t)
		for _, dto := range []service.SendDirectMessageDTO{{Content: "hi"}, {RecipientID: "t1", Content: " "}} {
			if _, err := f.acc.SendDirectMessage(ctx, callP1, dto); !errors.Is(err, domain.ErrInvalidDirectMessage) {
				t.Errorf("err = %v", err)
			}
		}
		if n := f.dir.calls.Load(); n != 0 {
			t.Errorf("lookups = %d, want 0", n)
		}
	})
	t.Run("inbox, conversation and read marking are the caller's own", func(t *testing.T) {
		t.Parallel()
		f := newAccessFixture(t)
		msg, err := f.acc.SendDirectMessage(ctx, callT1, service.SendDirectMessageDTO{RecipientID: "p1", Content: "hi"})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.acc.MarkMessageAsRead(ctx, callP2, msg.ID); !errors.Is(err, domain.ErrDirectMessageNotFound) {
			t.Errorf("another parent marked it read: %v", err)
		}
		if inbox, _ := f.acc.ListUserInbox(ctx, callP2); len(inbox) != 0 {
			t.Errorf("another parent's inbox = %d", len(inbox))
		}
		if conv, _ := f.acc.ListConversation(ctx, callP1, "t1"); len(conv) != 1 {
			t.Errorf("conversation = %d", len(conv))
		}
		if err := f.acc.MarkMessageAsRead(ctx, callP1, msg.ID); err != nil {
			t.Errorf("recipient: %v", err)
		}
	})
}

func TestCommunicationAccess_FailsClosedWhenRelationshipsAreUnreadable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newAccessFixture(t)
	f.repo.announcements["a"] = &domain.Announcement{ID: "a", SchoolID: "s1", Title: "t", Content: "c", TargetAudience: domain.AudienceAll}
	f.repo.events["e"] = &domain.CalendarEvent{ID: "e", SchoolID: "s1", Title: "t", TargetAudience: domain.AudienceAll}
	f.repo.streamPosts["p"] = &domain.ClassStreamPost{ID: "p", SchoolID: "s1", ClassID: "c1", TeacherID: "t1"}
	f.dir.down = true
	checks := map[string]func() error{
		"student announcements": func() error { _, err := f.acc.ListAnnouncements(ctx, callSt1, "", "", ""); return err },
		"parent announcement":   func() error { _, err := f.acc.GetAnnouncement(ctx, callP1, "a"); return err },
		"student events":        func() error { _, err := f.acc.ListCalendarEvents(ctx, callSt1, "", "", ""); return err },
		"parent event":          func() error { _, err := f.acc.GetCalendarEvent(ctx, callP1, "e"); return err },
		"parent feed":           func() error { _, err := f.acc.ExportICalFeed(ctx, callP1, ""); return err },
		"teacher stream":        func() error { _, err := f.acc.ListStreamPosts(ctx, callT1, "c1", ""); return err },
		"student post":          func() error { _, err := f.acc.GetStreamPost(ctx, callSt1, "p"); return err },
		"teacher new post": func() error {
			_, err := f.acc.CreateStreamPost(ctx, callT1, service.CreateStreamPostDTO{ClassID: "c1", Title: "t", Content: "c"})
			return err
		},
		"admin message": func() error {
			_, err := f.acc.SendDirectMessage(ctx, callAdmin, service.SendDirectMessageDTO{RecipientID: "p1", Content: "c"})
			return err
		},
		"parent message": func() error {
			_, err := f.acc.SendDirectMessage(ctx, callP1, service.SendDirectMessageDTO{RecipientID: "t1", Content: "c"})
			return err
		},
	}
	for name, check := range checks {
		if err := check(); !errors.Is(err, domain.ErrAccessUnavailable) {
			t.Errorf("%s: err = %v, want ErrAccessUnavailable", name, err)
		}
	}
	if len(f.repo.streamPosts) != 1 || len(f.repo.messages) != 0 {
		t.Error("a request that failed closed changed stored data")
	}

	t.Run("without lookup sources every check fails closed", func(t *testing.T) {
		acc := service.NewCommunicationAccess(newCommunicationServiceForTest(f.repo), nil, nil)
		if _, err := acc.ListStreamPosts(ctx, callT1, "c1", ""); !errors.Is(err, domain.ErrAccessUnavailable) {
			t.Errorf("teacher stream: %v", err)
		}
		if _, err := acc.ListAnnouncements(ctx, callSt1, "", "", ""); !errors.Is(err, domain.ErrAccessUnavailable) {
			t.Errorf("student announcements: %v", err)
		}
		if _, err := acc.SendDirectMessage(ctx, callAdmin, service.SendDirectMessageDTO{RecipientID: "p1", Content: "c"}); !errors.Is(err, domain.ErrAccessUnavailable) {
			t.Errorf("admin message: %v", err)
		}
		if list, err := acc.ListAnnouncements(ctx, callAdmin, "", "", ""); err != nil || len(list) != 1 {
			t.Errorf("admin reads need no lookup: %d, %v", len(list), err)
		}
	})
}
