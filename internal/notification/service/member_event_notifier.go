package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// Member-service events turned into announcements. Their payloads are mirrored locally rather
// than importing member-service's domain.
const (
	EventMemberStaffLeaveApproved = "member.staff.leave.approved.v1"
	EventMemberStudentEnrolled    = "member.student.enrolled.v1"
	EventPayrollRunPaid           = "payroll.run.paid.v1"
)

// systemPublisher is who announcements made from events are published as.
const (
	systemPublisherID   = "system"
	systemPublisherName = "Skool System"
)

// AnnouncementCreator creates an announcement for a school. Satisfied by *CommunicationService.
type AnnouncementCreator interface {
	CreateAnnouncement(ctx context.Context, schoolID string, dto CreateAnnouncementDTO) (*domain.Announcement, error)
}

// MemberEventNotifier posts an in-app announcement for the member-service and payroll events that
// have a natural one (leave approved, student enrolled, payroll paid).
type MemberEventNotifier struct {
	announcements AnnouncementCreator
}

func NewMemberEventNotifier(announcements AnnouncementCreator) *MemberEventNotifier {
	return &MemberEventNotifier{announcements: announcements}
}

// HandleEvent reacts to one event. Unknown event types are acknowledged and ignored, so future
// event types never block this consumer; a malformed payload is dropped as a permanent failure.
// CreateAnnouncement isn't idempotent, so wrap this handler in an outbox.Inbox to drop redeliveries.
func (n *MemberEventNotifier) HandleEvent(ctx context.Context, evt eventbus.Event) error {
	var dto CreateAnnouncementDTO
	switch evt.Type {
	case EventMemberStaffLeaveApproved:
		var p struct {
			StaffName string `json:"staff_name"`
			LeaveType string `json:"leave_type"`
		}
		if err := decodePayload(evt, &p); err != nil {
			return err
		}
		dto = CreateAnnouncementDTO{
			Title:   fmt.Sprintf("Leave approved: %s", p.StaffName),
			Content: fmt.Sprintf("%s's %s leave request has been approved.", p.StaffName, p.LeaveType),
		}

	case EventMemberStudentEnrolled:
		var p struct {
			FirstName       string `json:"first_name"`
			LastName        string `json:"last_name"`
			AdmissionNumber string `json:"admission_number"`
		}
		if err := decodePayload(evt, &p); err != nil {
			return err
		}
		dto = CreateAnnouncementDTO{
			Title:   fmt.Sprintf("New student enrolled: %s %s", p.FirstName, p.LastName),
			Content: fmt.Sprintf("Admission #%s enrolled.", p.AdmissionNumber),
		}

	case EventPayrollRunPaid:
		var p struct {
			RunID string `json:"run_id"`
		}
		if err := decodePayload(evt, &p); err != nil {
			return err
		}
		dto = CreateAnnouncementDTO{
			Title:   "Payroll disbursed",
			Content: fmt.Sprintf("Payroll run %s has been marked as paid.", p.RunID),
		}

	default:
		logger.Info("notification-service: ignoring unhandled event", zap.String("type", evt.Type))
		return nil
	}

	dto.Priority = domain.PriorityNormal
	dto.TargetAudience = domain.AudienceTeachers
	dto.PublishedByUserID = systemPublisherID
	dto.PublisherName = systemPublisherName
	if _, err := n.announcements.CreateAnnouncement(ctx, evt.TenantID, dto); err != nil {
		return fmt.Errorf("failed to announce %s event %s: %w", evt.Type, evt.ID, err)
	}
	return nil
}

// decodePayload unmarshals evt's payload into v, marking a malformed one as permanent.
func decodePayload(evt eventbus.Event, v any) error {
	if err := json.Unmarshal(evt.Payload, v); err != nil {
		return eventbus.Permanent(fmt.Errorf("failed to decode %s payload: %w", evt.Type, err))
	}
	return nil
}
