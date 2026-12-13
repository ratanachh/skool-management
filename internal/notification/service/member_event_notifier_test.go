package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
)

// recordingAnnouncer records the announcements it's asked to create.
type recordingAnnouncer struct {
	schoolIDs []string
	created   []service.CreateAnnouncementDTO
	err       error
}

func (r *recordingAnnouncer) CreateAnnouncement(_ context.Context, schoolID string, dto service.CreateAnnouncementDTO) (*domain.Announcement, error) {
	if r.err != nil {
		return nil, r.err
	}
	r.schoolIDs = append(r.schoolIDs, schoolID)
	r.created = append(r.created, dto)
	return &domain.Announcement{}, nil
}

func memberEvent(t *testing.T, eventType string, payload any) eventbus.Event {
	t.Helper()
	evt, err := eventbus.NewEvent(eventType, "school-1", "member-service", payload)
	if err != nil {
		t.Fatal(err)
	}
	return evt
}

func TestMemberEventNotifier_HandleEvent(t *testing.T) {
	tests := []struct {
		name        string
		evt         func(t *testing.T) eventbus.Event
		wantTitle   string
		wantContent string
	}{
		{
			name: "leave approved",
			evt: func(t *testing.T) eventbus.Event {
				return memberEvent(t, service.EventMemberStaffLeaveApproved, map[string]string{"staff_name": "Sokha", "leave_type": "sick"})
			},
			wantTitle: "Leave approved: Sokha", wantContent: "Sokha's sick leave request has been approved.",
		},
		{
			name: "student enrolled",
			evt: func(t *testing.T) eventbus.Event {
				return memberEvent(t, service.EventMemberStudentEnrolled, map[string]string{"first_name": "Dara", "last_name": "Chan", "admission_number": "A-17"})
			},
			wantTitle: "New student enrolled: Dara Chan", wantContent: "Admission #A-17 enrolled.",
		},
		{
			name: "payroll paid",
			evt: func(t *testing.T) eventbus.Event {
				return memberEvent(t, service.EventPayrollRunPaid, map[string]string{"run_id": "run-9"})
			},
			wantTitle: "Payroll disbursed", wantContent: "Payroll run run-9 has been marked as paid.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			announcer := &recordingAnnouncer{}
			if err := service.NewMemberEventNotifier(announcer).HandleEvent(context.Background(), tt.evt(t)); err != nil {
				t.Fatal(err)
			}
			if len(announcer.created) != 1 {
				t.Fatalf("created %d announcements, want 1", len(announcer.created))
			}
			got := announcer.created[0]
			if announcer.schoolIDs[0] != "school-1" {
				t.Errorf("school = %q, want the event's tenant", announcer.schoolIDs[0])
			}
			if got.Title != tt.wantTitle || got.Content != tt.wantContent {
				t.Errorf("announcement = %q / %q, want %q / %q", got.Title, got.Content, tt.wantTitle, tt.wantContent)
			}
			if got.TargetAudience != domain.AudienceTeachers || got.Priority != domain.PriorityNormal || got.PublishedByUserID != "system" {
				t.Errorf("audience %q, priority %q, publisher %q: want teachers, normal, system", got.TargetAudience, got.Priority, got.PublishedByUserID)
			}
		})
	}
}

func TestMemberEventNotifier_Failures(t *testing.T) {
	t.Run("unknown event types are ignored", func(t *testing.T) {
		announcer := &recordingAnnouncer{}
		err := service.NewMemberEventNotifier(announcer).HandleEvent(context.Background(), memberEvent(t, "member.student.archived.v1", map[string]string{}))
		if err != nil || len(announcer.created) != 0 {
			t.Errorf("err = %v, announcements = %d; want nil, 0", err, len(announcer.created))
		}
	})
	for _, eventType := range []string{service.EventMemberStaffLeaveApproved, service.EventMemberStudentEnrolled, service.EventPayrollRunPaid} {
		t.Run("a malformed "+eventType+" payload is dropped for good", func(t *testing.T) {
			evt := memberEvent(t, eventType, map[string]string{})
			evt.Payload = json.RawMessage(`"not an object"`)
			announcer := &recordingAnnouncer{}
			err := service.NewMemberEventNotifier(announcer).HandleEvent(context.Background(), evt)
			if !errors.Is(err, eventbus.ErrPermanent) {
				t.Errorf("err = %v, want a permanent failure", err)
			}
			if len(announcer.created) != 0 {
				t.Errorf("announced %d times", len(announcer.created))
			}
		})
	}
	t.Run("the announcement goes to the event's school as a system notice", func(t *testing.T) {
		announcer := &recordingAnnouncer{}
		evt := memberEvent(t, service.EventMemberStudentEnrolled, map[string]string{"first_name": "A", "last_name": "B", "admission_number": "7"})
		evt.TenantID = "school-9"
		if err := service.NewMemberEventNotifier(announcer).HandleEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
		if len(announcer.schoolIDs) != 1 || announcer.schoolIDs[0] != "school-9" {
			t.Fatalf("school ids = %v", announcer.schoolIDs)
		}
		dto := announcer.created[0]
		if dto.Priority != domain.PriorityNormal || dto.TargetAudience != domain.AudienceTeachers || dto.PublishedByUserID == "" || dto.PublisherName == "" {
			t.Errorf("dto = %+v", dto)
		}
	})
	t.Run("a failed announcement is retried", func(t *testing.T) {
		dbDown := errors.New("db down")
		err := service.NewMemberEventNotifier(&recordingAnnouncer{err: dbDown}).HandleEvent(context.Background(),
			memberEvent(t, service.EventPayrollRunPaid, map[string]string{"run_id": "r"}))
		if !errors.Is(err, dbDown) || errors.Is(err, eventbus.ErrPermanent) {
			t.Errorf("err = %v, want the retryable store error", err)
		}
	})
}

// schoolStatuses answers tenant-service's status lookup from a map; a missing school is unknown.
type schoolStatuses map[string]string

func (s schoolStatuses) GetStatus(_ context.Context, tenantID string) (*tenantclient.Status, error) {
	status, ok := s[tenantID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", tenantclient.ErrTenantNotFound, tenantID)
	}
	return &tenantclient.Status{ID: tenantID, Status: status, InService: status == "ACTIVE" || status == "TRIAL"}, nil
}

// unreadableStatuses is tenant-service while it can't be reached.
type unreadableStatuses struct{}

func (unreadableStatuses) GetStatus(context.Context, string) (*tenantclient.Status, error) {
	return nil, errors.New("tenant-service unreachable")
}

func TestMemberEventNotifier_PausedForSchoolsOutOfService(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		status       string
		wantAnnounce bool
	}{
		{name: "an active school is notified", status: "ACTIVE", wantAnnounce: true},
		{name: "a trial school is notified", status: "TRIAL", wantAnnounce: true},
		{name: "a suspended school is skipped", status: "SUSPENDED"},
		{name: "a deactivated school is skipped", status: "DEACTIVATED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			announcer := &recordingAnnouncer{}
			gate := tenantclient.NewGate(schoolStatuses{"school-1": tt.status}, time.Minute)
			handle := gate.Events("notification-test", service.NewMemberEventNotifier(announcer).HandleEvent)

			for _, evt := range []eventbus.Event{
				memberEvent(t, service.EventMemberStudentEnrolled, map[string]string{"first_name": "Dara", "last_name": "Chan", "admission_number": "A-1"}),
				memberEvent(t, service.EventPayrollRunPaid, map[string]string{"run_id": "run-1"}),
			} {
				if err := handle(context.Background(), evt); err != nil {
					t.Fatalf("%s: err = %v, want the event acknowledged", evt.Type, err)
				}
			}

			wantCount := 0
			if tt.wantAnnounce {
				wantCount = 2
			}
			if len(announcer.created) != wantCount {
				t.Fatalf("announcements = %d, want %d", len(announcer.created), wantCount)
			}
		})
	}

	t.Run("an event is retried, not announced, while the status can't be read", func(t *testing.T) {
		t.Parallel()
		announcer := &recordingAnnouncer{}
		handle := tenantclient.NewGate(unreadableStatuses{}, time.Minute).Events("notification-test", service.NewMemberEventNotifier(announcer).HandleEvent)

		err := handle(context.Background(), memberEvent(t, service.EventPayrollRunPaid, map[string]string{"run_id": "run-1"}))
		if err == nil || errors.Is(err, eventbus.ErrPermanent) {
			t.Fatalf("err = %v, want a retryable error", err)
		}
		if len(announcer.created) != 0 {
			t.Fatalf("announced %d times while the school's status was unknown", len(announcer.created))
		}
	})
}
