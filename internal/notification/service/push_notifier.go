package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	_ "time/tzdata" // the school's zone is loaded by name; the binary must not depend on host zoneinfo

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"go.uber.org/zap"
)

// Producer events that cause a push (architecture I2-2.6). Their payloads are mirrored locally rather
// than importing the producers' domains.
const (
	EventAttendanceRecorded       = "assessment.attendance.recorded.v1"
	EventExamPublished            = "assessment.exam.published.v1"
	EventInvoicesBatchGenerated   = "finance.invoices.batch_generated.v1"
	EventInvoicesOverdueRefreshed = "finance.invoices.overdue_refreshed.v1"
)

// attendanceModeDaily is the only attendance mode that pushes: a PERIOD record would push once per lesson.
const attendanceModeDaily = "DAILY"

// StudentUsersSource resolves students to their linked users (pkg/memberclient.Client).
type StudentUsersSource interface {
	GuardianUsersByStudents(ctx context.Context, schoolID string, studentIDs []string) ([]memberclient.StudentUsers, error)
	ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]memberclient.Student, error)
}

// SchoolRegionalSource reads the time zone a school saved (pkg/tenantclient.Client).
type SchoolRegionalSource interface {
	GetRegional(ctx context.Context, tenantID string) (*tenantclient.Regional, error)
}

// NoticeSource reads a stored notice of one school (domain.CommunicationRepository).
type NoticeSource interface {
	GetAnnouncement(ctx context.Context, schoolID string, id string) (*domain.Announcement, error)
}

// PushNotifier turns assessment and finance events, and notices posted with "notify" on, into Web
// Push messages for the guardians and students they concern. Every lookup and every subscription read is scoped to the event's school.
// Events it does not push for, PERIOD attendance, past-day attendance and events of older producers
// without the pupil IDs are acknowledged and send nothing (X4).
type PushNotifier struct {
	dispatcher *PushDispatcher
	repo       domain.PushDeliveryRepository
	members    StudentUsersSource
	notices    NoticeSource
	zones      *schoolZones
	topicKey   []byte
}

// NewPushNotifier builds the notifier. notices is read back for every notice event; without it no
// notice pushes. topicKey keys the opaque Topic header (domain.DeriveTopicKey).
func NewPushNotifier(dispatcher *PushDispatcher, repo domain.PushDeliveryRepository, members StudentUsersSource, notices NoticeSource, regional SchoolRegionalSource, topicKey []byte) *PushNotifier {
	return &PushNotifier{
		dispatcher: dispatcher,
		repo:       repo,
		members:    members,
		notices:    notices,
		zones:      newSchoolZones(regional),
		topicKey:   topicKey,
	}
}

// SetClock replaces the notifier's clock (tests).
func (n *PushNotifier) SetClock(now func() time.Time) {
	n.zones.now = now
}

// HandleEvent pushes for one event. Wrap it in outbox.Inbox: a redelivered event is dropped there,
// and push_deliveries claims stop a second send even when the inbox does not (F-13a).
func (n *PushNotifier) HandleEvent(ctx context.Context, evt eventbus.Event) error {
	if !n.dispatcher.Enabled() {
		return nil
	}
	switch evt.Type {
	case EventAttendanceRecorded:
		return n.onAttendance(ctx, evt)
	case EventExamPublished:
		return n.onExamPublished(ctx, evt)
	case EventInvoicesBatchGenerated:
		return n.onInvoices(ctx, evt, domain.EventInvoiceIssued)
	case EventInvoicesOverdueRefreshed:
		return n.onInvoices(ctx, evt, domain.EventInvoiceOverdue)
	case domain.EventNoticePublished:
		return n.onNoticePosted(ctx, evt)
	default:
		return nil
	}
}

// pushRecipient is one user to notify about one subject.
type pushRecipient struct {
	userID    string
	role      rbac.Role
	event     domain.NotificationEvent
	url       string
	dedupKey  string
	topic     string
	repeating bool
}

// eventSchool returns the event's school, or "" when the payload names another school than the
// envelope (such an event is dropped, never sent to either school).
func eventSchool(evt eventbus.Event, payloadSchoolID string) string {
	if evt.TenantID == "" || (payloadSchoolID != "" && payloadSchoolID != evt.TenantID) {
		logger.Warn("Push: ignoring an event whose school is missing or does not match",
			zap.String("event_id", evt.ID), zap.String("type", evt.Type))
		return ""
	}
	return evt.TenantID
}

func (n *PushNotifier) onAttendance(ctx context.Context, evt eventbus.Event) error {
	var p struct {
		SchoolID         string   `json:"school_id"`
		Date             string   `json:"date"`
		AttendanceMode   string   `json:"attendance_mode"`
		AbsentStudentIDs []string `json:"absent_student_ids"`
		LateStudentIDs   []string `json:"late_student_ids"`
	}
	if err := decodePayload(evt, &p); err != nil {
		return err
	}
	schoolID := eventSchool(evt, p.SchoolID)
	if schoolID == "" || p.AttendanceMode != attendanceModeDaily {
		return nil
	}
	if len(p.AbsentStudentIDs) == 0 && len(p.LateStudentIDs) == 0 {
		return nil
	}
	// Only today's record pushes (F-14a): a correction of a past day sends nothing.
	if p.Date != n.zones.today(ctx, schoolID) {
		return nil
	}

	links, err := n.members.GuardianUsersByStudents(ctx, schoolID, append(append([]string{}, p.AbsentStudentIDs...), p.LateStudentIDs...))
	if err != nil {
		return fmt.Errorf("push: resolve guardians for attendance event %s: %w", evt.ID, err)
	}
	byStudent := indexStudentUsers(links)

	var recipients []pushRecipient
	add := func(event domain.NotificationEvent, studentIDs []string) {
		for _, studentID := range studentIDs {
			for _, userID := range byStudent[studentID].GuardianUserIDs {
				recipients = append(recipients, pushRecipient{
					userID:   userID,
					role:     rbac.RoleParent,
					event:    event,
					url:      domain.ChildAttendanceURL(studentID),
					dedupKey: domain.DeliveryKey(event, userID, studentID, p.Date),
					topic:    domain.PushTopic(n.topicKey, schoolID, event, studentID),
				})
			}
		}
	}
	add(domain.EventAttendanceAbsent, p.AbsentStudentIDs)
	add(domain.EventAttendanceLate, p.LateStudentIDs)
	return n.deliver(ctx, schoolID, recipients)
}

func (n *PushNotifier) onExamPublished(ctx context.Context, evt eventbus.Event) error {
	var p struct {
		SchoolID  string `json:"school_id"`
		ExamID    string `json:"exam_id"`
		Schedules []struct {
			ClassID string `json:"class_id"`
		} `json:"schedules"`
	}
	if err := decodePayload(evt, &p); err != nil {
		return err
	}
	schoolID := eventSchool(evt, p.SchoolID)
	if schoolID == "" || p.ExamID == "" || len(p.Schedules) == 0 {
		return nil
	}

	seenClass := map[string]bool{}
	seenStudent := map[string]bool{}
	var studentIDs []string
	for _, schedule := range p.Schedules {
		if schedule.ClassID == "" || seenClass[schedule.ClassID] {
			continue
		}
		seenClass[schedule.ClassID] = true
		students, err := n.members.ListStudents(ctx, schoolID, schedule.ClassID, "", "")
		if err != nil {
			return fmt.Errorf("push: list students for exam event %s: %w", evt.ID, err)
		}
		for _, student := range students {
			if student.Status == "WITHDRAWN" || student.Status == "GRADUATED" || seenStudent[student.ID] {
				continue
			}
			seenStudent[student.ID] = true
			studentIDs = append(studentIDs, student.ID)
		}
	}
	if len(studentIDs) == 0 {
		return nil
	}
	links, err := n.members.GuardianUsersByStudents(ctx, schoolID, studentIDs)
	if err != nil {
		return fmt.Errorf("push: resolve users for exam event %s: %w", evt.ID, err)
	}

	event := domain.EventExamPublished
	topic := domain.PushTopic(n.topicKey, schoolID, event, p.ExamID)
	var recipients []pushRecipient
	for _, link := range links {
		if link.StudentUserID != "" {
			recipients = append(recipients, pushRecipient{
				userID: link.StudentUserID, role: rbac.RoleStudent, event: event, url: domain.StudentGradesURL,
				dedupKey: domain.DeliveryKey(event, link.StudentUserID, p.ExamID), topic: topic,
			})
		}
		for _, userID := range link.GuardianUserIDs {
			recipients = append(recipients, pushRecipient{
				userID: userID, role: rbac.RoleParent, event: event, url: domain.ChildProgressURL(link.StudentID),
				dedupKey: domain.DeliveryKey(event, userID, p.ExamID), topic: topic,
			})
		}
	}
	return n.deliver(ctx, schoolID, recipients)
}

func (n *PushNotifier) onInvoices(ctx context.Context, evt eventbus.Event, event domain.NotificationEvent) error {
	var p struct {
		SchoolID string `json:"school_id"`
		Invoices []struct {
			InvoiceID string `json:"invoice_id"`
			StudentID string `json:"student_id"`
		} `json:"invoices"`
	}
	if err := decodePayload(evt, &p); err != nil {
		return err
	}
	schoolID := eventSchool(evt, p.SchoolID)
	if schoolID == "" || len(p.Invoices) == 0 {
		return nil
	}
	var studentIDs []string
	for _, invoice := range p.Invoices {
		if invoice.InvoiceID != "" && invoice.StudentID != "" {
			studentIDs = append(studentIDs, invoice.StudentID)
		}
	}
	if len(studentIDs) == 0 {
		return nil
	}
	links, err := n.members.GuardianUsersByStudents(ctx, schoolID, studentIDs)
	if err != nil {
		return fmt.Errorf("push: resolve guardians for invoice event %s: %w", evt.ID, err)
	}
	byStudent := indexStudentUsers(links)

	var recipients []pushRecipient
	for _, invoice := range p.Invoices {
		if invoice.InvoiceID == "" || invoice.StudentID == "" {
			continue
		}
		for _, userID := range byStudent[invoice.StudentID].GuardianUserIDs {
			recipients = append(recipients, pushRecipient{
				userID:    userID,
				role:      rbac.RoleParent,
				event:     event,
				url:       domain.ChildTuitionURL(invoice.StudentID),
				dedupKey:  domain.DeliveryKey(event, userID, invoice.InvoiceID),
				topic:     domain.PushTopic(n.topicKey, schoolID, event, invoice.StudentID),
				repeating: event == domain.EventInvoiceOverdue,
			})
		}
	}
	return n.deliver(ctx, schoolID, recipients)
}

func indexStudentUsers(links []memberclient.StudentUsers) map[string]memberclient.StudentUsers {
	byStudent := make(map[string]memberclient.StudentUsers, len(links))
	for _, link := range links {
		byStudent[link.StudentID] = link
	}
	return byStudent
}

// onNoticePosted pushes one generic "New school notice" to every subscribed parent or student of
// the notice's audience in its school. Teachers have no push subscriptions. The payload carries no
// title or body of the notice, and the delivery is claimed per (notice, user), so a redelivered event
// sends nothing twice.
//
// The event only names the notice: it is read back from the event's school, and its stored reader
// groups decide who is pushed. A notice that is gone, has notify off, has expired or is older than
// the delivery claims are kept sends nothing, so neither a late, a forged nor a re-published event
// can push for it.
func (n *PushNotifier) onNoticePosted(ctx context.Context, evt eventbus.Event) error {
	var p domain.NoticePostedPayload
	if err := decodePayload(evt, &p); err != nil {
		return err
	}
	schoolID := eventSchool(evt, p.SchoolID)
	if schoolID == "" || p.AnnouncementID == "" || n.notices == nil {
		return nil
	}
	notice, err := n.notices.GetAnnouncement(ctx, schoolID, p.AnnouncementID)
	if errors.Is(err, domain.ErrAnnouncementNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("push: read notice for event %s: %w", evt.ID, err)
	}
	if !noticeStillPushes(notice, n.zones.now()) {
		return nil
	}
	var roles []rbac.Role
	for _, group := range notice.Audiences {
		switch group {
		case domain.AudienceParents:
			roles = append(roles, rbac.RoleParent)
		case domain.AudienceStudents:
			roles = append(roles, rbac.RoleStudent)
		}
	}
	if len(roles) == 0 {
		return nil
	}
	subs, err := n.repo.ListSubscriptionsForRoles(ctx, schoolID, roles)
	if err != nil {
		return fmt.Errorf("push: list subscriptions for notice event %s: %w", evt.ID, err)
	}

	event := domain.EventNoticePosted
	topic := domain.PushTopic(n.topicKey, schoolID, event, notice.ID)
	seen := map[string]bool{}
	var recipients []pushRecipient
	for _, sub := range subs {
		key := sub.UserID + "|" + string(sub.Role)
		if seen[key] {
			continue
		}
		seen[key] = true
		recipients = append(recipients, pushRecipient{
			userID:   sub.UserID,
			role:     sub.Role,
			event:    event,
			url:      domain.NoticesURL(sub.Role),
			dedupKey: domain.DeliveryKey(event, sub.UserID, notice.ID),
			topic:    topic,
		})
	}
	return n.deliverTo(ctx, schoolID, recipients, subs)
}

// noticeStillPushes reports whether a stored notice may still be pushed at now: it was posted with
// notify on, has not expired, and is younger than pushDeliveryRetention. Past that age its delivery
// claims may already be pruned, so a push could repeat one already sent.
func noticeStillPushes(notice *domain.Announcement, now time.Time) bool {
	if !notice.Notify {
		return false
	}
	if notice.ExpiresAt != nil && !notice.ExpiresAt.After(now) {
		return false
	}
	return now.Sub(notice.PublishedAt) < pushDeliveryRetention
}

// deliver sends to each recipient's subscriptions in schoolID whose role matches the recipient and
// whose preference for the event is on, claiming each delivery before any send (F-13a).
func (n *PushNotifier) deliver(ctx context.Context, schoolID string, recipients []pushRecipient) error {
	if len(recipients) == 0 {
		return nil
	}
	subs, err := n.repo.ListSubscriptionsForUsers(ctx, schoolID, recipientUsers(recipients))
	if err != nil {
		return fmt.Errorf("push: %w", err)
	}
	return n.deliverTo(ctx, schoolID, recipients, subs)
}

// recipientUsers lists the distinct users of recipients in order.
func recipientUsers(recipients []pushRecipient) []string {
	userSet := map[string]bool{}
	var userIDs []string
	for _, r := range recipients {
		if !userSet[r.userID] {
			userSet[r.userID] = true
			userIDs = append(userIDs, r.userID)
		}
	}
	return userIDs
}

// deliverTo is deliver with the recipients' subscriptions already read.
func (n *PushNotifier) deliverTo(ctx context.Context, schoolID string, recipients []pushRecipient, subs []domain.PushSubscription) error {
	if len(recipients) == 0 {
		return nil
	}
	userIDs := recipientUsers(recipients)
	subsByUser := map[string][]domain.PushSubscription{}
	for _, sub := range subs {
		if sub.SchoolID != schoolID {
			continue // never send one school's push to another school's row
		}
		subsByUser[sub.UserID] = append(subsByUser[sub.UserID], sub)
	}

	overrides := map[domain.NotificationEvent]map[string]bool{}
	claimed := map[string]bool{}
	var jobs []pushJob
	for _, r := range recipients {
		if claimed[r.dedupKey] {
			continue
		}
		targets := n.enabledTargets(subsByUser[r.userID], r)
		if len(targets) == 0 {
			continue
		}
		if _, ok := overrides[r.event]; !ok {
			byUser, err := n.repo.PreferenceOverrides(ctx, schoolID, r.event, userIDs)
			if err != nil {
				return fmt.Errorf("push: %w", err)
			}
			overrides[r.event] = byUser
		}
		// A saved choice wins; without one the role's default applies (Q5).
		enabled, saved := overrides[r.event][r.userID]
		if !saved {
			enabled = defaultOn(r.role, r.event)
		}
		if !enabled {
			continue
		}

		var ok bool
		var err error
		if r.repeating {
			ok, err = n.repo.ClaimRepeatingDelivery(ctx, schoolID, r.dedupKey, domain.OverdueReminderInterval)
		} else {
			ok, err = n.repo.ClaimDelivery(ctx, schoolID, r.dedupKey)
		}
		if err != nil {
			return fmt.Errorf("push: %w", err)
		}
		claimed[r.dedupKey] = true
		if !ok {
			continue // already sent by an earlier or concurrent delivery
		}
		for _, sub := range targets {
			payload, err := domain.NewPushPayload(r.event, sub.Locale, r.url)
			if err != nil {
				return fmt.Errorf("push: %w", err)
			}
			data, err := payload.Encode()
			if err != nil {
				return fmt.Errorf("push: %w", err)
			}
			jobs = append(jobs, pushJob{sub: sub, msg: domain.PushMessage{Payload: data, Topic: r.topic}, event: r.event})
		}
	}
	n.dispatcher.sendAll(ctx, jobs)
	return nil
}

// enabledTargets keeps the subscriptions of the recipient's role that are offered the event.
func (n *PushNotifier) enabledTargets(subs []domain.PushSubscription, r pushRecipient) []domain.PushSubscription {
	var targets []domain.PushSubscription
	for _, sub := range subs {
		if sub.Role == r.role && domain.IsEventAllowedForRole(sub.Role, r.event) {
			targets = append(targets, sub)
		}
	}
	return targets
}

// defaultOn reports whether event is on by default for role.
func defaultOn(role rbac.Role, event domain.NotificationEvent) bool {
	for _, item := range domain.DefaultPreferencesForRole(role) {
		if item.Event == event {
			return item.Default
		}
	}
	return false
}

// FallbackPushSchoolZone is the zone used when a school saved none or its zone cannot be read.
const FallbackPushSchoolZone = "Asia/Phnom_Penh"

// schoolZoneCacheTTL bounds how long a school's zone is cached.
const schoolZoneCacheTTL = 5 * time.Minute

// schoolZones decides a school's "today" in the zone it saved (F-8), cached per school.
type schoolZones struct {
	regional SchoolRegionalSource
	fallback *time.Location
	now      func() time.Time

	mu    sync.Mutex
	cache map[string]cachedPushZone
}

type cachedPushZone struct {
	location *time.Location
	expires  time.Time
}

func newSchoolZones(regional SchoolRegionalSource) *schoolZones {
	fallback, err := time.LoadLocation(FallbackPushSchoolZone)
	if err != nil {
		fallback = time.FixedZone(FallbackPushSchoolZone, 7*60*60)
	}
	return &schoolZones{regional: regional, fallback: fallback, now: time.Now, cache: map[string]cachedPushZone{}}
}

// today is the school's current date as YYYY-MM-DD.
func (z *schoolZones) today(ctx context.Context, schoolID string) string {
	return z.now().In(z.location(ctx, schoolID)).Format(time.DateOnly)
}

func (z *schoolZones) location(ctx context.Context, schoolID string) *time.Location {
	now := z.now()
	z.mu.Lock()
	cached, ok := z.cache[schoolID]
	z.mu.Unlock()
	if ok && now.Before(cached.expires) {
		return cached.location
	}
	location := z.fallback
	if z.regional != nil {
		lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		regional, err := z.regional.GetRegional(lookupCtx, schoolID)
		cancel()
		switch {
		case err != nil || regional == nil:
			logger.Warn("Push: using the fallback school time zone", zap.String("school_id", schoolID))
		case regional.Timezone != "":
			if loaded, err := time.LoadLocation(regional.Timezone); err == nil {
				location = loaded
			}
		}
	}
	z.mu.Lock()
	z.cache[schoolID] = cachedPushZone{location: location, expires: now.Add(schoolZoneCacheTTL)}
	z.mu.Unlock()
	return location
}
