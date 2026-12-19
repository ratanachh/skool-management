package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/academicclient"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// Caller is the verified identity of a request, taken by the handler from the token
// (middleware.TenantID/UserID/UserRole), never from the body or URL.
type Caller struct {
	SchoolID string
	UserID   string
	Role     rbac.Role
}

func (c Caller) isAdmin() bool {
	return c.Role == rbac.RoleSchoolAdmin || c.Role == rbac.RoleSuperAdmin
}

// TeacherScopeSource returns a user's teaching grants (pkg/academicclient.Client.TeacherScope,
// authenticated with notification-service's service token; docs/arch/adr/004-teacher-scope.md).
type TeacherScopeSource interface {
	TeacherScope(ctx context.Context, schoolID string, userID string) (*academicclient.TeacherScope, error)
}

// MemberDirectory answers who a user is in a school (pkg/memberclient.Client, authenticated with
// notification-service's service token): a staff member, a student, or a parent and their children.
type MemberDirectory interface {
	StaffProfileByUser(ctx context.Context, schoolID string, userID string) (memberclient.StaffProfile, error)
	GetAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*memberclient.AuthorizedStudents, error)
	GetStudent(ctx context.Context, schoolID string, studentID string) (*memberclient.Student, error)
}

// CommunicationAccess is the only way user requests reach CommunicationService. It applies the
// school's rules: admins write announcements and calendar events; teachers post to their own
// classes' streams and change only their own posts; students and parents only read, and only
// what is meant for them; authors always come from the caller; messages from students and parents
// go only to their own classes' teachers and the school's admins. Every relationship it cannot read
// fails the request with domain.ErrAccessUnavailable.
type CommunicationAccess struct {
	svc     *CommunicationService
	scope   TeacherScopeSource
	members MemberDirectory
}

// NewCommunicationAccess wraps svc with the access rules. scope and members may be nil, which makes
// every check that needs them fail closed.
func NewCommunicationAccess(svc *CommunicationService, scope TeacherScopeSource, members MemberDirectory) *CommunicationAccess {
	return &CommunicationAccess{svc: svc, scope: scope, members: members}
}

func unavailable(err error) error {
	return fmt.Errorf("%w: %w", domain.ErrAccessUnavailable, err)
}

// teacherScope returns the classes and sections userID teaches. A user with no staff row, or with
// nothing assigned, gets an empty scope; every lookup failure is domain.ErrAccessUnavailable.
func (a *CommunicationAccess) teacherScope(ctx context.Context, schoolID string, userID string) (domain.ClassScope, error) {
	if a.scope == nil {
		return domain.ClassScope{}, unavailable(errors.New("teacher scope source is not configured"))
	}
	raw, err := a.scope.TeacherScope(ctx, schoolID, userID)
	if err != nil {
		return domain.ClassScope{}, unavailable(err)
	}
	if raw == nil {
		return domain.ClassScope{}, unavailable(errors.New("empty teacher scope answer"))
	}
	if raw.StaffID == "" {
		return domain.ClassScope{}, nil
	}
	grants := make([]domain.ClassSection, 0, len(raw.Grants)+len(raw.ClassWide))
	for _, g := range raw.Grants {
		grants = append(grants, domain.ClassSection{ClassID: g.ClassID, SectionID: g.SectionID})
	}
	for _, cs := range raw.ClassWide {
		grants = append(grants, domain.ClassSection{ClassID: cs.ClassID})
	}
	return domain.NewTeacherScope(grants), nil
}

// family is what member-service knows about a student or parent user: their role, the classes
// they (or their children) are enrolled in, and a display name (students only).
type family struct {
	role       rbac.Role
	enrolments []domain.ClassSection
	name       string
}

// lookupFamily resolves userID as a student or a parent of the school. A user who is neither gets
// a zero family and no error; every other failure is domain.ErrAccessUnavailable.
func (a *CommunicationAccess) lookupFamily(ctx context.Context, schoolID string, userID string) (family, error) {
	if a.members == nil {
		return family{}, unavailable(errors.New("member directory is not configured"))
	}
	authorized, err := a.members.GetAuthorizedStudents(ctx, schoolID, userID)
	if errors.Is(err, memberclient.ErrAccessDenied) {
		return family{}, nil
	}
	if err != nil {
		return family{}, unavailable(err)
	}
	if authorized == nil {
		return family{}, unavailable(errors.New("empty authorized students answer"))
	}
	f := family{role: rbac.Role(authorized.Role)}
	if f.role != rbac.RoleStudent && f.role != rbac.RoleParent {
		return family{}, nil
	}
	for _, id := range authorized.StudentIDs {
		st, err := a.members.GetStudent(ctx, schoolID, id)
		if err != nil {
			return family{}, unavailable(err)
		}
		f.enrolments = append(f.enrolments, domain.ClassSection{ClassID: st.ClassID, SectionID: st.SectionID})
		if f.role == rbac.RoleStudent {
			f.name = st.FullName()
		}
	}
	return f, nil
}

// ownFamily is lookupFamily for the caller, who must hold the same role in member-service as in
// their token; anything else counts as no classes at all.
func (a *CommunicationAccess) ownFamily(ctx context.Context, caller Caller) (family, error) {
	f, err := a.lookupFamily(ctx, caller.SchoolID, caller.UserID)
	if err != nil {
		return family{}, err
	}
	if f.role != caller.Role {
		return family{role: caller.Role}, nil
	}
	return f, nil
}

// audience resolves who the caller is for announcements and events.
func (a *CommunicationAccess) audience(ctx context.Context, caller Caller) (domain.Audience, error) {
	switch {
	case caller.isAdmin(), caller.Role == rbac.RoleTeacher:
		return domain.StaffAudience(), nil
	case caller.Role == rbac.RoleStudent, caller.Role == rbac.RoleParent:
		f, err := a.ownFamily(ctx, caller)
		if err != nil {
			return domain.Audience{}, err
		}
		if caller.Role == rbac.RoleStudent {
			return domain.StudentAudience(domain.NewMemberScope(f.enrolments)), nil
		}
		return domain.ParentAudience(domain.NewMemberScope(f.enrolments)), nil
	default:
		return domain.Audience{}, nil
	}
}

// announcementAudience resolves who the caller is for announcements. Unlike events, a teacher reads
// only what is meant for teachers or for a class they teach; admins read every announcement.
func (a *CommunicationAccess) announcementAudience(ctx context.Context, caller Caller) (domain.Audience, error) {
	if caller.Role != rbac.RoleTeacher {
		return a.audience(ctx, caller)
	}
	scope, err := a.teacherScope(ctx, caller.SchoolID, caller.UserID)
	if err != nil {
		return domain.Audience{}, err
	}
	return domain.TeacherAudience(scope), nil
}

// streamScope resolves which class streams the caller may read: admins every class, teachers the
// classes they teach, students their own class, parents their children's classes.
func (a *CommunicationAccess) streamScope(ctx context.Context, caller Caller) (domain.ClassScope, error) {
	switch {
	case caller.isAdmin():
		return domain.WholeSchoolScope(), nil
	case caller.Role == rbac.RoleTeacher:
		return a.teacherScope(ctx, caller.SchoolID, caller.UserID)
	case caller.Role == rbac.RoleStudent, caller.Role == rbac.RoleParent:
		f, err := a.ownFamily(ctx, caller)
		if err != nil {
			return domain.ClassScope{}, err
		}
		return domain.NewMemberScope(f.enrolments), nil
	default:
		return domain.ClassScope{}, nil
	}
}

// -------------------------------------------------------------
// Announcements: admins write, everyone reads what is meant for them.
// -------------------------------------------------------------

// CreateAnnouncement publishes an announcement as the caller, who must be an admin.
func (a *CommunicationAccess) CreateAnnouncement(ctx context.Context, caller Caller, dto CreateAnnouncementDTO) (*domain.Announcement, error) {
	if !caller.isAdmin() {
		return nil, domain.ErrForbidden
	}
	dto.PublishedByUserID = caller.UserID
	dto.PublisherName = ""
	return a.svc.CreateAnnouncement(ctx, caller.SchoolID, dto)
}

// GetAnnouncement returns an announcement the caller's audience may read; any other is not found.
func (a *CommunicationAccess) GetAnnouncement(ctx context.Context, caller Caller, id string) (*domain.Announcement, error) {
	ann, err := a.svc.GetAnnouncement(ctx, caller.SchoolID, id)
	if err != nil {
		return nil, err
	}
	if ann.ExpiresAt != nil && !caller.isAdmin() && !ann.ExpiresAt.After(time.Now()) {
		return nil, domain.ErrAnnouncementNotFound
	}
	who, err := a.announcementAudience(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !who.SeesAnnouncement(ann) {
		return nil, domain.ErrAnnouncementNotFound
	}
	return ann, nil
}

// ListAnnouncements lists the announcements the caller's audience may read. The filters only
// narrow that list: an audience filter never shows what the caller's own audience does not.
func (a *CommunicationAccess) ListAnnouncements(ctx context.Context, caller Caller, audience string, classID string, priority string) ([]*domain.Announcement, error) {
	who, err := a.announcementAudience(ctx, caller)
	if err != nil {
		return nil, err
	}
	list, err := a.svc.ListAnnouncements(ctx, caller.SchoolID, audience, classID, priority)
	if err != nil {
		return nil, err
	}
	visible := make([]*domain.Announcement, 0, len(list))
	for _, ann := range list {
		if who.SeesAnnouncement(ann) {
			visible = append(visible, ann)
		}
	}
	return visible, nil
}

// UpdateAnnouncement changes an announcement; only admins may.
func (a *CommunicationAccess) UpdateAnnouncement(ctx context.Context, caller Caller, id string, dto UpdateAnnouncementDTO) (*domain.Announcement, error) {
	if !caller.isAdmin() {
		return nil, domain.ErrForbidden
	}
	return a.svc.UpdateAnnouncement(ctx, caller.SchoolID, id, dto)
}

// DeleteAnnouncement deletes an announcement; only admins may.
func (a *CommunicationAccess) DeleteAnnouncement(ctx context.Context, caller Caller, id string) error {
	if !caller.isAdmin() {
		return domain.ErrForbidden
	}
	return a.svc.DeleteAnnouncement(ctx, caller.SchoolID, id)
}

// -------------------------------------------------------------
// Calendar events: admins write, everyone reads what is meant for them.
// -------------------------------------------------------------

// CreateCalendarEvent adds an event as the caller, who must be an admin.
func (a *CommunicationAccess) CreateCalendarEvent(ctx context.Context, caller Caller, dto CreateCalendarEventDTO) (*domain.CalendarEvent, error) {
	if !caller.isAdmin() {
		return nil, domain.ErrForbidden
	}
	dto.CreatedByUserID = caller.UserID
	return a.svc.CreateCalendarEvent(ctx, caller.SchoolID, dto)
}

// GetCalendarEvent returns an event the caller's audience may read; any other is not found.
func (a *CommunicationAccess) GetCalendarEvent(ctx context.Context, caller Caller, id string) (*domain.CalendarEvent, error) {
	ev, err := a.svc.GetCalendarEvent(ctx, caller.SchoolID, id)
	if err != nil {
		return nil, err
	}
	who, err := a.audience(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !who.SeesEvent(ev) {
		return nil, domain.ErrEventNotFound
	}
	return ev, nil
}

// ListCalendarEvents lists the events the caller's audience may read.
func (a *CommunicationAccess) ListCalendarEvents(ctx context.Context, caller Caller, eventType string, startDate string, endDate string) ([]*domain.CalendarEvent, error) {
	who, err := a.audience(ctx, caller)
	if err != nil {
		return nil, err
	}
	list, err := a.svc.ListCalendarEvents(ctx, caller.SchoolID, eventType, startDate, endDate)
	if err != nil {
		return nil, err
	}
	visible := make([]*domain.CalendarEvent, 0, len(list))
	for _, ev := range list {
		if who.SeesEvent(ev) {
			visible = append(visible, ev)
		}
	}
	return visible, nil
}

// UpdateCalendarEvent changes an event; only admins may.
func (a *CommunicationAccess) UpdateCalendarEvent(ctx context.Context, caller Caller, id string, dto UpdateCalendarEventDTO) (*domain.CalendarEvent, error) {
	if !caller.isAdmin() {
		return nil, domain.ErrForbidden
	}
	return a.svc.UpdateCalendarEvent(ctx, caller.SchoolID, id, dto)
}

// DeleteCalendarEvent deletes an event; only admins may.
func (a *CommunicationAccess) DeleteCalendarEvent(ctx context.Context, caller Caller, id string) error {
	if !caller.isAdmin() {
		return domain.ErrForbidden
	}
	return a.svc.DeleteCalendarEvent(ctx, caller.SchoolID, id)
}

// ExportICalFeed builds the iCalendar feed of the events the caller's audience may read.
func (a *CommunicationAccess) ExportICalFeed(ctx context.Context, caller Caller, schoolName string) (string, error) {
	events, err := a.ListCalendarEvents(ctx, caller, "", "", "")
	if err != nil {
		return "", err
	}
	return a.svc.icalFeed(schoolName, events), nil
}

// -------------------------------------------------------------
// Direct messages
// -------------------------------------------------------------

// party is a message sender or recipient as member-service knows them.
type party struct {
	role       string
	name       string
	enrolments []domain.ClassSection
}

// whoIs resolves userID in the school: a staff member (their staff role and name), else a student
// or parent. A user who is none of these gets a zero party and no error.
func (a *CommunicationAccess) whoIs(ctx context.Context, schoolID string, userID string) (party, error) {
	if a.members == nil {
		return party{}, unavailable(errors.New("member directory is not configured"))
	}
	profile, err := a.members.StaffProfileByUser(ctx, schoolID, userID)
	if err != nil {
		return party{}, unavailable(err)
	}
	if profile.StaffID != "" {
		return party{role: profile.Role, name: profile.Name}, nil
	}
	f, err := a.lookupFamily(ctx, schoolID, userID)
	if err != nil {
		return party{}, err
	}
	return party{role: string(f.role), name: f.name, enrolments: f.enrolments}, nil
}

// SendDirectMessage sends a message from the caller. Admins and teachers may message anyone in the
// school; a parent only the teachers of their children's classes and the school's admins; a student
// only their own teachers and the school's admins. The recipient's role and name, and the sender's
// name, are looked up here, never taken from the request.
func (a *CommunicationAccess) SendDirectMessage(ctx context.Context, caller Caller, dto SendDirectMessageDTO) (*domain.DirectMessage, error) {
	if strings.TrimSpace(dto.RecipientID) == "" || strings.TrimSpace(dto.Content) == "" || dto.RecipientID == caller.UserID {
		return nil, domain.ErrInvalidDirectMessage
	}
	staffSender := caller.isAdmin() || caller.Role == rbac.RoleTeacher
	familySender := caller.Role == rbac.RoleStudent || caller.Role == rbac.RoleParent
	if !staffSender && !familySender {
		return nil, domain.ErrForbidden
	}

	recipient, err := a.whoIs(ctx, caller.SchoolID, dto.RecipientID)
	if err != nil {
		return nil, err
	}
	var senderName string
	if staffSender {
		if recipient.role == "" {
			return nil, domain.ErrRecipientNotFound
		}
		profile, err := a.members.StaffProfileByUser(ctx, caller.SchoolID, caller.UserID)
		if err != nil {
			return nil, unavailable(err)
		}
		senderName = profile.Name
	} else {
		own, err := a.ownFamily(ctx, caller)
		if err != nil {
			return nil, err
		}
		if err := a.familyMayMessage(ctx, caller.SchoolID, dto.RecipientID, recipient, own.enrolments); err != nil {
			return nil, err
		}
		senderName = own.name
	}

	dto.RecipientRole = recipient.role
	dto.RecipientName = recipient.name
	return a.svc.SendDirectMessage(ctx, caller.SchoolID, caller.UserID, senderName, string(caller.Role), dto)
}

// familyMayMessage allows a student or parent to message the school's admins, and the teachers who
// teach one of enrolments (their own class, or their children's).
func (a *CommunicationAccess) familyMayMessage(ctx context.Context, schoolID string, recipientID string, recipient party, enrolments []domain.ClassSection) error {
	switch recipient.role {
	case string(rbac.RoleSchoolAdmin):
		return nil
	case string(rbac.RoleTeacher):
		scope, err := a.teacherScope(ctx, schoolID, recipientID)
		if err != nil {
			return err
		}
		if scope.Teaches(enrolments) {
			return nil
		}
	}
	return domain.ErrRecipientNotAllowed
}

// ListConversation lists the caller's messages with otherUserID.
func (a *CommunicationAccess) ListConversation(ctx context.Context, caller Caller, otherUserID string) ([]*domain.DirectMessage, error) {
	return a.svc.ListConversation(ctx, caller.SchoolID, caller.UserID, otherUserID)
}

// ListUserInbox lists the messages sent to the caller.
func (a *CommunicationAccess) ListUserInbox(ctx context.Context, caller Caller) ([]*domain.DirectMessage, error) {
	return a.svc.ListUserInbox(ctx, caller.SchoolID, caller.UserID)
}

// MarkMessageAsRead marks a message sent to the caller as read.
func (a *CommunicationAccess) MarkMessageAsRead(ctx context.Context, caller Caller, messageID string) error {
	return a.svc.MarkMessageAsRead(ctx, caller.SchoolID, messageID, caller.UserID)
}

// -------------------------------------------------------------
// Class streams: teachers post to their own classes, readers are the class.
// -------------------------------------------------------------

// CreateStreamPost posts to a class stream as the caller: an admin anywhere in the school, a
// teacher only in a class or section they teach.
func (a *CommunicationAccess) CreateStreamPost(ctx context.Context, caller Caller, dto CreateStreamPostDTO) (*domain.ClassStreamPost, error) {
	switch {
	case caller.isAdmin():
	case caller.Role == rbac.RoleTeacher:
		if strings.TrimSpace(dto.ClassID) == "" {
			return nil, domain.ErrInvalidStreamPost
		}
		scope, err := a.teacherScope(ctx, caller.SchoolID, caller.UserID)
		if err != nil {
			return nil, err
		}
		if !scope.WritesPost(dto.ClassID, dto.SectionID) {
			return nil, domain.ErrForbidden
		}
	default:
		return nil, domain.ErrForbidden
	}
	dto.TeacherID = caller.UserID
	dto.TeacherName = ""
	return a.svc.CreateStreamPost(ctx, caller.SchoolID, dto)
}

// GetStreamPost returns a post of a class stream the caller may read; any other is not found.
func (a *CommunicationAccess) GetStreamPost(ctx context.Context, caller Caller, id string) (*domain.ClassStreamPost, error) {
	post, err := a.svc.GetStreamPost(ctx, caller.SchoolID, id)
	if err != nil {
		return nil, err
	}
	scope, err := a.streamScope(ctx, caller)
	if err != nil {
		return nil, err
	}
	if !scope.ReadsPost(post.ClassID, post.SectionID) {
		return nil, domain.ErrStreamPostNotFound
	}
	return post, nil
}

// ListStreamPosts lists the posts of a class stream that the caller may read.
func (a *CommunicationAccess) ListStreamPosts(ctx context.Context, caller Caller, classID string, sectionID string) ([]*domain.ClassStreamPost, error) {
	scope, err := a.streamScope(ctx, caller)
	if err != nil {
		return nil, err
	}
	list, err := a.svc.ListStreamPosts(ctx, caller.SchoolID, classID, sectionID)
	if err != nil {
		return nil, err
	}
	visible := make([]*domain.ClassStreamPost, 0, len(list))
	for _, post := range list {
		if scope.ReadsPost(post.ClassID, post.SectionID) {
			visible = append(visible, post)
		}
	}
	return visible, nil
}

// DeleteStreamPost deletes a post: an admin any post of the school, a teacher only their own.
// Another teacher's post is not found.
func (a *CommunicationAccess) DeleteStreamPost(ctx context.Context, caller Caller, id string) error {
	switch {
	case caller.isAdmin():
	case caller.Role == rbac.RoleTeacher:
		post, err := a.svc.GetStreamPost(ctx, caller.SchoolID, id)
		if err != nil {
			return err
		}
		if post.TeacherID != caller.UserID {
			return domain.ErrStreamPostNotFound
		}
	default:
		return domain.ErrForbidden
	}
	return a.svc.DeleteStreamPost(ctx, caller.SchoolID, id)
}
