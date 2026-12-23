package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/payroll/domain"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

// EventStaffDeleted is member-service's event for a deleted staff member, the one member event
// payroll consumes (ADR-007, MEMBER_EVENTS).
const EventStaffDeleted = "member.staff.deleted.v1"

// staffDeletedPayload is the part of member-service's staff-deleted payload payroll reads.
type staffDeletedPayload struct {
	StaffID  string `json:"staff_id"`
	SchoolID string `json:"school_id"`
}

// HandleStaffDeleted applies decision 016 Q6 when member-service deletes a staff member: payslips
// stay (they carry the name and figures), and every active salary structure of that staff member
// ends, each with a payroll.salary_structure.updated.v1 event. Handling an event again ends nothing
// more, so a redelivery changes nothing. Other event types are ignored.
func (s *SalaryService) HandleStaffDeleted(ctx context.Context, evt eventbus.Event) error {
	if evt.Type != EventStaffDeleted {
		return nil
	}
	var payload staffDeletedPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		return eventbus.Permanent(fmt.Errorf("decode %s payload: %w", evt.Type, err))
	}
	// The school is the event's tenant; a payload naming another school is not trusted.
	if payload.StaffID == "" || evt.TenantID == "" || (payload.SchoolID != "" && payload.SchoolID != evt.TenantID) {
		return eventbus.Permanent(errors.New("staff-deleted event without a staff ID, or for another school than its tenant"))
	}
	schoolID := evt.TenantID
	return s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.PayrollRepository, tx pgx.Tx) error {
		ended, err := txRepo.EndActiveSalaryStructures(ctx, schoolID, payload.StaffID)
		if err != nil {
			return err
		}
		for _, ss := range ended {
			if err := publishPayrollEvent(ctx, s.outbox, tx, domain.EventSalaryStructureUpdated, schoolID, domain.SalaryStructureChangedPayload{
				SalaryStructureID: ss.ID, SchoolID: schoolID, StaffID: ss.StaffID, BaseSalary: ss.BaseSalary,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
