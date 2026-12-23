package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/internal/payroll/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

func staffDeletedEvent(t *testing.T, tenantID string, payload map[string]string) eventbus.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return eventbus.Event{ID: "evt-1", Type: service.EventStaffDeleted, TenantID: tenantID, Source: "member-service", Payload: raw}
}

// Decision 016 Q6: when member-service deletes a staff member, their payslips stay and their active
// salary structures end; nobody else's change. Handling the event again changes nothing more.
func TestSalaryService_StaffDeletedKeepsPayslipsAndEndsActiveStructures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.giveSalary(t, "st-1", 1000)
	f.giveSalary(t, "st-1", 1200) // supersedes the first: one active, one inactive
	f.giveSalary(t, "st-2", 1500)
	res, err := f.payroll.GenerateBatchPayrollRun(ctx, school, service.GenerateBatchPayrollRunDTO{PeriodLabel: "Sep", PeriodStart: day(1), PeriodEnd: day(30)})
	if err != nil {
		t.Fatal(err)
	}
	// Another school's structure for a staff ID that is the same by accident is not touched.
	f.repo.salaries["other-ss"] = &domain.SalaryStructure{ID: "other-ss", SchoolID: "other", StaffID: "st-1", BaseSalary: 1, IsActive: true}
	payslipsBefore := len(f.repo.payslips)
	eventsBefore := len(f.outbox.events())

	evt := staffDeletedEvent(t, school, map[string]string{"staff_id": "st-1", "school_id": school})
	if err := f.salary.HandleStaffDeleted(ctx, evt); err != nil {
		t.Fatalf("handle: %v", err)
	}

	for _, ss := range f.repo.salaries {
		wantActive := ss.StaffID == "st-2" || ss.SchoolID == "other"
		if ss.IsActive != wantActive {
			t.Errorf("structure %s of %s/%s active = %v, want %v", ss.ID, ss.SchoolID, ss.StaffID, ss.IsActive, wantActive)
		}
	}
	if len(f.repo.payslips) != payslipsBefore {
		t.Errorf("payslips = %d, want %d kept", len(f.repo.payslips), payslipsBefore)
	}
	slips, err := f.payroll.ListPayslipsByRun(ctx, school, res.Run.ID)
	if err != nil || len(slips) != 2 {
		t.Errorf("run payslips = %d (%v), want both kept", len(slips), err)
	}
	ended := f.outbox.events()[eventsBefore:]
	if len(ended) != 1 || ended[0].Type != domain.EventSalaryStructureUpdated || ended[0].TenantID != school {
		t.Fatalf("events = %+v, want one %s for %s", ended, domain.EventSalaryStructureUpdated, school)
	}

	// A redelivery ends nothing more and publishes nothing.
	if err := f.salary.HandleStaffDeleted(ctx, evt); err != nil {
		t.Fatalf("handle again: %v", err)
	}
	if got := len(f.outbox.events()); got != eventsBefore+1 {
		t.Errorf("events after a redelivery = %d, want %d", got, eventsBefore+1)
	}
}

// Only a well-formed staff-deleted event of the event's own school changes anything; a malformed one
// is dropped (permanent) rather than retried, and other member events are ignored.
func TestSalaryService_StaffDeletedRefusesMalformedOrForeignEvents(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		evt           func(t *testing.T) eventbus.Event
		wantPermanent bool
	}{
		{name: "another member event is ignored", evt: func(t *testing.T) eventbus.Event {
			e := staffDeletedEvent(t, school, map[string]string{"staff_id": "st-1"})
			e.Type = "member.staff.updated.v1"
			return e
		}},
		{name: "payload that does not decode", wantPermanent: true, evt: func(t *testing.T) eventbus.Event {
			e := staffDeletedEvent(t, school, nil)
			e.Payload = json.RawMessage(`"not an object"`)
			return e
		}},
		{name: "no staff ID", wantPermanent: true, evt: func(t *testing.T) eventbus.Event {
			return staffDeletedEvent(t, school, map[string]string{"school_id": school})
		}},
		{name: "no tenant", wantPermanent: true, evt: func(t *testing.T) eventbus.Event {
			return staffDeletedEvent(t, "", map[string]string{"staff_id": "st-1", "school_id": school})
		}},
		{name: "payload names another school than the tenant", wantPermanent: true, evt: func(t *testing.T) eventbus.Event {
			return staffDeletedEvent(t, "other", map[string]string{"staff_id": "st-1", "school_id": school})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.giveSalary(t, "st-1", 1000)
			eventsBefore := len(f.outbox.events())

			err := f.salary.HandleStaffDeleted(context.Background(), tt.evt(t))
			if got := errors.Is(err, eventbus.ErrPermanent); got != tt.wantPermanent {
				t.Fatalf("err = %v, want permanent = %v", err, tt.wantPermanent)
			}
			if !tt.wantPermanent && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			for _, ss := range f.repo.salaries {
				if !ss.IsActive {
					t.Errorf("structure %s ended", ss.ID)
				}
			}
			if len(f.outbox.events()) != eventsBefore {
				t.Error("an event was published")
			}
		})
	}
}
