package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

// pushNow is 2026-12-15 20:00 UTC: already 2026-12-16 in Phnom Penh (UTC+7), the fallback school zone.
var pushNow = time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)

const (
	pushToday   = "2026-12-16" // the school's today
	pushUTCDate = "2026-12-15" // the server's (UTC) date, a past day for the school
)

// fakeMembers answers member-service lookups from fixed data per school and records the schools asked.
type fakeMembers struct {
	mu      sync.Mutex
	links   map[string]map[string]memberclient.StudentUsers // school -> student -> users
	classes map[string]map[string][]memberclient.Student    // school -> class -> students
	err     error
	asked   []string
}

func newFakeMembers() *fakeMembers {
	return &fakeMembers{links: map[string]map[string]memberclient.StudentUsers{}, classes: map[string]map[string][]memberclient.Student{}}
}

func (m *fakeMembers) link(school string, studentID string, studentUser string, guardians ...string) {
	if m.links[school] == nil {
		m.links[school] = map[string]memberclient.StudentUsers{}
	}
	m.links[school][studentID] = memberclient.StudentUsers{StudentID: studentID, StudentUserID: studentUser, GuardianUserIDs: guardians}
}

func (m *fakeMembers) GuardianUsersByStudents(_ context.Context, schoolID string, studentIDs []string) ([]memberclient.StudentUsers, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, schoolID)
	if m.err != nil {
		return nil, m.err
	}
	var out []memberclient.StudentUsers
	for _, id := range studentIDs {
		if link, ok := m.links[schoolID][id]; ok {
			out = append(out, link)
		}
	}
	return out, nil
}

func (m *fakeMembers) ListStudents(_ context.Context, schoolID string, classID string, _ string, _ string) ([]memberclient.Student, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asked = append(m.asked, schoolID)
	if m.err != nil {
		return nil, m.err
	}
	return m.classes[schoolID][classID], nil
}

func (m *fakeMembers) schoolsAsked() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.asked)
}

// zoneBySchool answers the school's saved time zone ("" = none saved).
type zoneBySchool map[string]string

func (z zoneBySchool) GetRegional(_ context.Context, tenantID string) (*tenantclient.Regional, error) {
	return &tenantclient.Regional{Timezone: z[tenantID]}, nil
}

// fakeNotices is the stored noticeboard, read back by the notifier per school.
type fakeNotices struct {
	mu    sync.Mutex
	byKey map[string]domain.Announcement // school|id
	err   error
}

func (s *fakeNotices) GetAnnouncement(_ context.Context, schoolID string, id string) (*domain.Announcement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	ann, ok := s.byKey[schoolID+"|"+id]
	if !ok {
		return nil, domain.ErrAnnouncementNotFound
	}
	return &ann, nil
}

func (s *fakeNotices) store(ann domain.Announcement) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byKey[ann.SchoolID+"|"+ann.ID] = ann
}

func (s *fakeNotices) remove(schoolID string, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byKey, schoolID+"|"+id)
}

type notifierFixture struct {
	repo     domain.PushDeliveryRepository
	sender   *recordingSender
	members  *fakeMembers
	notices  *fakeNotices
	notifier *service.PushNotifier
	rebuild  func(notices service.NoticeSource)
}

func newNotifierFixture(t *testing.T, repo domain.PushDeliveryRepository, zones zoneBySchool) *notifierFixture {
	t.Helper()
	f := &notifierFixture{repo: repo, sender: newRecordingSender(), members: newFakeMembers(), notices: &fakeNotices{byKey: map[string]domain.Announcement{}}}
	dispatcher := service.NewPushDispatcher(repo, f.sender, 4)
	dispatcher.SetTiming(time.Second, time.Millisecond)
	f.rebuild = func(notices service.NoticeSource) {
		f.notifier = service.NewPushNotifier(dispatcher, repo, f.members, notices, zones, []byte("topic-key-for-tests"))
		f.notifier.SetClock(func() time.Time { return pushNow })
	}
	f.rebuild(f.notices)
	return f
}

func (f *notifierFixture) handle(t *testing.T, evt eventbus.Event) {
	t.Helper()
	if err := f.notifier.HandleEvent(context.Background(), evt); err != nil {
		t.Fatalf("HandleEvent(%s): %v", evt.Type, err)
	}
}

// sentTo lists the subscription IDs pushed to, sorted.
func (f *notifierFixture) sentTo() []string {
	var ids []string
	for _, p := range f.sender.all() {
		ids = append(ids, p.sub.ID)
	}
	slices.Sort(ids)
	return ids
}

func pushEvent(t *testing.T, eventType string, tenantID string, payload any) eventbus.Event {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return eventbus.Event{ID: uuid.NewString(), Type: eventType, TenantID: tenantID, Source: "test", OccurredAt: pushNow, Payload: data}
}

func attendanceEvent(t *testing.T, school string, date string, mode string, absent []string, late []string) eventbus.Event {
	t.Helper()
	payload := map[string]any{"school_id": school, "class_id": "c1", "section_id": "s1", "date": date,
		"total_processed": 30, "absent_count": len(absent)}
	if mode != "" {
		payload["attendance_mode"] = mode
	}
	if absent != nil {
		payload["absent_student_ids"] = absent
	}
	if late != nil {
		payload["late_student_ids"] = late
	}
	return pushEvent(t, service.EventAttendanceRecorded, school, payload)
}

// decodedPayload is a payload as the service worker reads it, with every key kept.
func decodedPayload(t *testing.T, p sentPush) map[string]string {
	t.Helper()
	var keys map[string]string
	if err := json.Unmarshal(p.msg.Payload, &keys); err != nil {
		t.Fatalf("payload is not a flat JSON object: %v", err)
	}
	return keys
}

var topicPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// A DAILY record of today pushes to each absent pupil's guardians, with four keys, a relative URL,
// no name and an opaque topic; the pupil's own student subscription gets nothing.
func TestPushNotifier_DailyAbsencePushesToGuardians(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(
		pushSub("ps-mum", "school-a", "u-mum", "PARENT"),
		pushSub("ps-dad", "school-a", "u-dad", "PARENT"),
		pushSub("ps-kid", "school-a", "u-kid", "STUDENT"),
		pushSub("ps-other", "school-a", "u-other", "PARENT"),
	)
	f := newNotifierFixture(t, repo, nil)
	f.members.link("school-a", "st-1", "u-kid", "u-mum", "u-dad")
	f.members.link("school-a", "st-2", "", "u-other")

	f.handle(t, attendanceEvent(t, "school-a", pushToday, "DAILY", []string{"st-1"}, nil))

	if got := f.sentTo(); !slices.Equal(got, []string{"ps-dad", "ps-mum"}) {
		t.Fatalf("pushed to %v, want the two guardians", got)
	}
	for _, p := range f.sender.all() {
		keys := decodedPayload(t, p)
		if len(keys) != 4 || keys["type"] != "attendance.absent" || keys["url"] != "/parent/children/st-1/attendance" ||
			keys["title"] != "Attendance update" {
			t.Errorf("payload = %v", keys)
		}
		if !topicPattern.MatchString(p.msg.Topic) || strings.Contains(p.msg.Topic, "st-1") || strings.Contains(p.msg.Topic, "attendance") {
			t.Errorf("topic %q is not opaque", p.msg.Topic)
		}
	}
}

// PERIOD records, records of older producers (no mode or no pupil IDs) and other subjects send
// nothing and are acknowledged without an error (AC2, X4).
func TestPushNotifier_SendsNothingForPeriodAndOldEvents(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(pushSub("ps-mum", "school-a", "u-mum", "PARENT"))
	f := newNotifierFixture(t, repo, nil)
	f.members.link("school-a", "st-1", "", "u-mum")

	for name, evt := range map[string]eventbus.Event{
		"period record":             attendanceEvent(t, "school-a", pushToday, "PERIOD", []string{"st-1"}, nil),
		"old attendance, no mode":   attendanceEvent(t, "school-a", pushToday, "", []string{"st-1"}, nil),
		"old attendance, no ids":    attendanceEvent(t, "school-a", pushToday, "DAILY", nil, nil),
		"old exam, no schedules":    pushEvent(t, service.EventExamPublished, "school-a", map[string]any{"school_id": "school-a", "exam_id": "ex-1"}),
		"old batch, no invoices":    pushEvent(t, service.EventInvoicesBatchGenerated, "school-a", map[string]any{"school_id": "school-a", "class_id": "c1", "invoice_ids": []string{"inv-1"}}),
		"old overdue, no invoices":  pushEvent(t, service.EventInvoicesOverdueRefreshed, "school-a", map[string]any{"school_id": "school-a", "refreshed_count": 3}),
		"subject it does not push":  pushEvent(t, "assessment.submission.graded.v1", "school-a", map[string]any{"marks_obtained": 7}),
		"payload of another school": attendanceEvent(t, "school-b", pushToday, "DAILY", []string{"st-1"}, nil),
	} {
		if name == "payload of another school" {
			evt.TenantID = "school-a"
		}
		if err := f.notifier.HandleEvent(context.Background(), evt); err != nil {
			t.Errorf("%s: HandleEvent = %v, want nil", name, err)
		}
	}
	if got := f.sentTo(); len(got) != 0 {
		t.Errorf("pushed to %v, want nothing", got)
	}
}

// "Today" is the school's date in the zone it saved (Phnom Penh when none): a correction of a past
// day sends nothing (F-14a).
func TestPushNotifier_AttendancePushesOnlyForTheSchoolsToday(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		zone  string
		date  string
		sends bool
	}{
		{"fallback zone, school today", "", pushToday, true},
		{"fallback zone, server date is yesterday", "", pushUTCDate, false},
		{"saved UTC zone, its today", "UTC", pushUTCDate, true},
		{"saved UTC zone, tomorrow", "UTC", pushToday, false},
		{"last week's correction", "", "2026-12-09", false},
		{"unreadable zone falls back", "Not/AZone", pushToday, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMemoryDeliveryRepo(pushSub("ps-mum", "school-a", "u-mum", "PARENT"))
			f := newNotifierFixture(t, repo, zoneBySchool{"school-a": tt.zone})
			f.members.link("school-a", "st-1", "", "u-mum")
			f.handle(t, attendanceEvent(t, "school-a", tt.date, "DAILY", []string{"st-1"}, nil))
			if sent := len(f.sentTo()) == 1; sent != tt.sends {
				t.Errorf("sent = %v, want %v", sent, tt.sends)
			}
		})
	}
}

// A turned-off event sends nothing; late is off by default and sends only to guardians who turned
// it on (AC2, AC4).
func TestPushNotifier_HonoursPreferences(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(
		pushSub("ps-off", "school-a", "u-off", "PARENT"),
		pushSub("ps-default", "school-a", "u-default", "PARENT"),
		pushSub("ps-optin", "school-a", "u-optin", "PARENT"),
	)
	repo.overrides["school-a|u-off|attendance.absent"] = false
	repo.overrides["school-a|u-optin|attendance.late"] = true
	f := newNotifierFixture(t, repo, nil)
	f.members.link("school-a", "st-1", "", "u-off", "u-default", "u-optin")

	f.handle(t, attendanceEvent(t, "school-a", pushToday, "DAILY", []string{"st-1"}, nil))
	if got := f.sentTo(); !slices.Equal(got, []string{"ps-default", "ps-optin"}) {
		t.Errorf("absence pushed to %v, want everyone but the guardian who turned it off", got)
	}

	f2 := newNotifierFixture(t, repo, nil)
	f2.members.link("school-a", "st-1", "", "u-off", "u-default", "u-optin")
	f2.handle(t, attendanceEvent(t, "school-a", pushToday, "DAILY", nil, []string{"st-1"}))
	if got := f2.sentTo(); !slices.Equal(got, []string{"ps-optin"}) {
		t.Errorf("late pushed to %v, want only the guardian who opted in", got)
	}
}

// An exam published pushes once to each student (grades page) and guardian (the child's progress
// page) of the exam's classes; leavers get nothing, and no name reaches a payload.
func TestPushNotifier_ExamPublishedReachesStudentsAndGuardians(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(
		pushSub("ps-kid1", "school-a", "u-kid1", "STUDENT"),
		pushSub("ps-kid1-km", "school-a", "u-kid1", "STUDENT"),
		pushSub("ps-mum", "school-a", "u-mum", "PARENT"),
		pushSub("ps-left", "school-a", "u-left-parent", "PARENT"),
	)
	km := repo.sub("ps-kid1-km")
	km.Locale = "km"
	repo.subs["ps-kid1-km"] = km
	f := newNotifierFixture(t, repo, nil)
	f.members.classes["school-a"] = map[string][]memberclient.Student{
		"c1": {{ID: "st-1", FirstName: "Sokha", LastName: "Chan", Status: "ENROLLED"}, {ID: "st-left", FirstName: "Gone", Status: "WITHDRAWN"}},
		"c2": {{ID: "st-2", FirstName: "Dara", LastName: "Chan", Status: "PROMOTED"}},
	}
	f.members.link("school-a", "st-1", "u-kid1", "u-mum")
	f.members.link("school-a", "st-2", "", "u-mum")
	f.members.link("school-a", "st-left", "", "u-left-parent")

	f.handle(t, pushEvent(t, service.EventExamPublished, "school-a", map[string]any{
		"school_id": "school-a", "exam_id": "ex-1",
		"schedules": []map[string]string{{"class_id": "c1", "subject_id": "m"}, {"class_id": "c2", "subject_id": "m"}, {"class_id": "c1", "subject_id": "k"}},
	}))

	if got := f.sentTo(); !slices.Equal(got, []string{"ps-kid1", "ps-kid1-km", "ps-mum"}) {
		t.Fatalf("pushed to %v", got)
	}
	for _, p := range f.sender.all() {
		keys := decodedPayload(t, p)
		raw := string(p.msg.Payload)
		for _, name := range []string{"Sokha", "Dara", "Chan", "ex-1"} {
			if strings.Contains(raw, name) {
				t.Errorf("payload %s contains %q", raw, name)
			}
		}
		switch p.sub.ID {
		case "ps-kid1":
			if keys["url"] != "/student/grades" || keys["title"] != "New results" {
				t.Errorf("student payload = %v", keys)
			}
		case "ps-kid1-km":
			if keys["title"] != "លទ្ធផលថ្មី" {
				t.Errorf("km payload = %v", keys)
			}
		case "ps-mum":
			if !strings.HasPrefix(keys["url"], "/parent/children/st-") || !strings.HasSuffix(keys["url"], "/progress") {
				t.Errorf("guardian payload = %v", keys)
			}
		}
	}
}

// Invoices push neutral texts to the invoice's guardians; an overdue reminder goes at most once per
// 7 days per invoice and guardian, and only to those who opted in.
func TestPushNotifier_InvoicesAndOverdueReminders(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(pushSub("ps-mum", "school-a", "u-mum", "PARENT"), pushSub("ps-dad", "school-a", "u-dad", "PARENT"))
	repo.overrides["school-a|u-mum|invoice.overdue"] = true
	clock := pushNow
	repo.now = func() time.Time { return clock }
	f := newNotifierFixture(t, repo, nil)
	f.members.link("school-a", "st-1", "", "u-mum", "u-dad")
	invoices := []map[string]string{{"invoice_id": "inv-1", "student_id": "st-1"}}

	f.handle(t, pushEvent(t, service.EventInvoicesBatchGenerated, "school-a", map[string]any{"school_id": "school-a", "invoices": invoices}))
	sent := f.sender.all()
	if len(sent) != 2 {
		t.Fatalf("issued pushed %d, want 2", len(sent))
	}
	if keys := decodedPayload(t, sent[0]); keys["title"] != "School invoice update" || keys["url"] != "/parent/children/st-1/tuition" || keys["type"] != "invoice.issued" {
		t.Errorf("invoice payload = %v", keys)
	}

	overdue := func() int {
		before := len(f.sender.all())
		f.handle(t, pushEvent(t, service.EventInvoicesOverdueRefreshed, "school-a", map[string]any{"school_id": "school-a", "invoices": invoices}))
		return len(f.sender.all()) - before
	}
	if n := overdue(); n != 1 {
		t.Errorf("first overdue reminder pushed %d, want 1 (only the guardian who opted in)", n)
	}
	clock = clock.Add(6 * 24 * time.Hour)
	if n := overdue(); n != 0 {
		t.Errorf("reminder after 6 days pushed %d, want 0", n)
	}
	clock = clock.Add(2 * 24 * time.Hour)
	if n := overdue(); n != 1 {
		t.Errorf("reminder after 8 days pushed %d, want 1", n)
	}
}

// With push disabled every event is acknowledged and nothing is looked up or sent; a member-service
// failure is returned so the event is redelivered.
func TestPushNotifier_DisabledAndLookupFailure(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(pushSub("ps-mum", "school-a", "u-mum", "PARENT"))
	members := newFakeMembers()
	members.link("school-a", "st-1", "", "u-mum")
	disabled := service.NewPushNotifier(service.NewPushDispatcher(repo, nil, 1), repo, members, nil, nil, nil)
	if err := disabled.HandleEvent(context.Background(), attendanceEvent(t, "school-a", time.Now().In(time.FixedZone("ICT", 7*3600)).Format(time.DateOnly), "DAILY", []string{"st-1"}, nil)); err != nil {
		t.Errorf("disabled HandleEvent = %v", err)
	}
	if asked := members.schoolsAsked(); len(asked) != 0 {
		t.Errorf("disabled push looked up members: %v", asked)
	}

	f := newNotifierFixture(t, repo, nil)
	f.members.err = memberclient.ErrUnavailable
	err := f.notifier.HandleEvent(context.Background(), attendanceEvent(t, "school-a", pushToday, "DAILY", []string{"st-1"}, nil))
	if !errors.Is(err, memberclient.ErrUnavailable) || len(f.sentTo()) != 0 {
		t.Errorf("lookup failure: err %v, sent %v; want the error and nothing sent", err, f.sentTo())
	}
}

func noticeEvent(t *testing.T, school string, id string, audiences ...string) eventbus.Event {
	t.Helper()
	return pushEvent(t, domain.EventNoticePublished, school, domain.NoticePostedPayload{AnnouncementID: id, SchoolID: school, Audiences: audiences})
}

// storedNotice is a notice posted with notify on an hour before pushNow, for the given reader groups.
func storedNotice(school string, id string, audiences ...string) domain.Announcement {
	groups := make([]domain.TargetAudience, 0, len(audiences))
	for _, group := range audiences {
		groups = append(groups, domain.TargetAudience(group))
	}
	return domain.Announcement{
		ID: id, SchoolID: school, Title: "Sports day", Content: "Bring water.", Priority: domain.PriorityNormal,
		TargetAudience: domain.AudienceGroups, Audiences: groups, Notify: true,
		PublishedAt: pushNow.Add(-time.Hour), CreatedAt: pushNow.Add(-time.Hour), UpdatedAt: pushNow.Add(-time.Hour),
	}
}

// A notice posted with "notify" on sends one generic push to each subscribed user of its audience in
// its school whose notice preference is on; the payload has no notice text.
func TestPushNotifier_NoticePushesOnceToSubscribedAudience(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(
		pushSub("ps-mum-phone", "school-a", "u-mum", "PARENT"),
		pushSub("ps-mum-laptop", "school-a", "u-mum", "PARENT"),
		pushSub("ps-off", "school-a", "u-off", "PARENT"),
		pushSub("ps-kid", "school-a", "u-kid", "STUDENT"),
		pushSub("ps-other-school", "school-b", "u-b", "PARENT"),
	)
	repo.overrides["school-a|u-off|notice.posted"] = false
	f := newNotifierFixture(t, repo, nil)
	f.notices.store(storedNotice("school-a", "ann-1", "PARENTS", "TEACHERS"))

	f.handle(t, noticeEvent(t, "school-a", "ann-1", "PARENTS", "TEACHERS"))
	if got := f.sentTo(); !slices.Equal(got, []string{"ps-mum-laptop", "ps-mum-phone"}) {
		t.Fatalf("pushed to %v, want only the subscribed parent with notices on, on both devices", got)
	}
	for _, p := range f.sender.all() {
		keys := decodedPayload(t, p)
		if len(keys) != 4 || keys["type"] != "notice.posted" || keys["url"] != "/parent/notices" || keys["title"] != "New school notice" {
			t.Errorf("payload = %v", keys)
		}
		if !topicPattern.MatchString(p.msg.Topic) || strings.Contains(p.msg.Topic, "ann-1") {
			t.Errorf("topic %q is not opaque", p.msg.Topic)
		}
	}

	// The same event delivered again (a replay) sends nothing: the deliveries are already claimed.
	f.handle(t, noticeEvent(t, "school-a", "ann-1", "PARENTS", "TEACHERS"))
	if got := len(f.sender.all()); got != 2 {
		t.Errorf("after a replay %d pushes were sent, want still 2", got)
	}
}

func TestPushNotifier_NoticeAudienceDecidesWhoIsPushed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		school    string
		tenant    string
		audiences []string
		want      []string
	}{
		{"students only", "school-a", "school-a", []string{"STUDENTS"}, []string{"ps-kid"}},
		{"parents and students", "school-a", "school-a", []string{"PARENTS", "STUDENTS"}, []string{"ps-kid", "ps-mum"}},
		{"teachers have no push", "school-a", "school-a", []string{"TEACHERS"}, nil},
		{"no audience", "school-a", "school-a", nil, nil},
		{"payload of another school", "school-b", "school-a", []string{"PARENTS"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMemoryDeliveryRepo(
				pushSub("ps-mum", "school-a", "u-mum", "PARENT"),
				pushSub("ps-kid", "school-a", "u-kid", "STUDENT"),
				pushSub("ps-b", "school-b", "u-b", "PARENT"),
			)
			f := newNotifierFixture(t, repo, nil)
			f.notices.store(storedNotice("school-a", "ann-1", tt.audiences...))
			f.notices.store(storedNotice("school-b", "ann-1", tt.audiences...))
			// The payload names every group: only the stored row decides who is pushed.
			evt := noticeEvent(t, tt.school, "ann-1", "PARENTS", "STUDENTS", "TEACHERS")
			evt.TenantID = tt.tenant
			f.handle(t, evt)
			if got := f.sentTo(); !slices.Equal(got, tt.want) {
				t.Errorf("pushed to %v, want %v", got, tt.want)
			}
			for _, p := range f.sender.all() {
				if p.sub.Role == "STUDENT" && decodedPayload(t, p)["url"] != "/student/notices" {
					t.Errorf("student url = %q", decodedPayload(t, p)["url"])
				}
			}
		})
	}
}

// The notifier reads the notice back from the event's school before any push: a notice that is gone,
// has notify off, has expired or is older than the delivery claims are kept sends nothing, whatever
// the event says.
func TestPushNotifier_NoticeIsReadBackBeforePushing(t *testing.T) {
	t.Parallel()
	expired := pushNow.Add(-time.Minute)
	later := pushNow.Add(24 * time.Hour)
	for _, tt := range []struct {
		name  string
		setup func(f *notifierFixture)
		want  []string
	}{
		{"never stored", func(_ *notifierFixture) {}, nil},
		{"deleted before the event is consumed", func(f *notifierFixture) {
			f.notices.store(storedNotice("school-a", "ann-1", "PARENTS"))
			f.notices.remove("school-a", "ann-1")
		}, nil},
		{"stored in another school only", func(f *notifierFixture) {
			f.notices.store(storedNotice("school-b", "ann-1", "PARENTS"))
		}, nil},
		{"notify off", func(f *notifierFixture) {
			ann := storedNotice("school-a", "ann-1", "PARENTS")
			ann.Notify = false
			f.notices.store(ann)
		}, nil},
		{"expired", func(f *notifierFixture) {
			ann := storedNotice("school-a", "ann-1", "PARENTS")
			ann.ExpiresAt = &expired
			f.notices.store(ann)
		}, nil},
		{"older than the delivery claims are kept", func(f *notifierFixture) {
			ann := storedNotice("school-a", "ann-1", "PARENTS")
			ann.PublishedAt = pushNow.Add(-8*24*time.Hour - time.Minute)
			f.notices.store(ann)
		}, nil},
		{"a week old and not yet expired", func(f *notifierFixture) {
			ann := storedNotice("school-a", "ann-1", "PARENTS")
			ann.PublishedAt = pushNow.Add(-7 * 24 * time.Hour)
			ann.ExpiresAt = &later
			f.notices.store(ann)
		}, []string{"ps-mum"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMemoryDeliveryRepo(pushSub("ps-mum", "school-a", "u-mum", "PARENT"))
			f := newNotifierFixture(t, repo, nil)
			tt.setup(f)
			f.handle(t, noticeEvent(t, "school-a", "ann-1", "PARENTS", "STUDENTS"))
			if got := f.sentTo(); !slices.Equal(got, tt.want) {
				t.Errorf("pushed to %v, want %v", got, tt.want)
			}
		})
	}
}

// When the notice cannot be read the event is returned for redelivery and nothing is sent.
func TestPushNotifier_NoticeReadFailureSendsNothingAndRetries(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(pushSub("ps-mum", "school-a", "u-mum", "PARENT"))
	f := newNotifierFixture(t, repo, nil)
	f.notices.store(storedNotice("school-a", "ann-1", "PARENTS"))
	readErr := errors.New("database is down")
	f.notices.err = readErr
	err := f.notifier.HandleEvent(context.Background(), noticeEvent(t, "school-a", "ann-1", "PARENTS"))
	if !errors.Is(err, readErr) || len(f.sentTo()) != 0 {
		t.Errorf("read failure: err %v, sent %v; want the error and nothing sent", err, f.sentTo())
	}
}
