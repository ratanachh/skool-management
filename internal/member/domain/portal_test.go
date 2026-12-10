package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

func TestStudentLeaveRequest_Validate(t *testing.T) {
	day := time.Date(2026, 2, 9, 0, 0, 0, 0, time.UTC)
	valid := func() domain.StudentLeaveRequest {
		return domain.StudentLeaveRequest{SchoolID: "sch", StudentID: "std", Reason: "fever", StartDate: day, EndDate: day}
	}
	tests := []struct {
		name    string
		change  func(r *domain.StudentLeaveRequest)
		wantErr error
	}{
		{name: "valid request defaults to pending", change: func(_ *domain.StudentLeaveRequest) {}},
		{name: "missing school", change: func(r *domain.StudentLeaveRequest) { r.SchoolID = "" }, wantErr: domain.ErrInvalidLeaveRequest},
		{name: "missing student", change: func(r *domain.StudentLeaveRequest) { r.StudentID = " " }, wantErr: domain.ErrInvalidLeaveRequest},
		{name: "missing reason", change: func(r *domain.StudentLeaveRequest) { r.Reason = "" }, wantErr: domain.ErrInvalidLeaveRequest},
		{name: "missing start date", change: func(r *domain.StudentLeaveRequest) { r.StartDate = time.Time{} }, wantErr: domain.ErrInvalidLeaveRequest},
		{name: "missing end date", change: func(r *domain.StudentLeaveRequest) { r.EndDate = time.Time{} }, wantErr: domain.ErrInvalidLeaveRequest},
		{name: "ends before it starts", change: func(r *domain.StudentLeaveRequest) { r.EndDate = day.AddDate(0, 0, -1) }, wantErr: domain.ErrInvalidLeaveRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := valid()
			tt.change(&r)
			err := r.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && r.Status != domain.LeaveRequestStatusPending {
				t.Errorf("status = %s, want PENDING", r.Status)
			}
		})
	}
}

func TestPTMAppointment_Validate(t *testing.T) {
	at := time.Date(2026, 2, 9, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name         string
		appointment  domain.PTMAppointment
		wantErr      error
		wantDuration int
	}{
		{name: "defaults duration and status", appointment: domain.PTMAppointment{SchoolID: "s", StudentID: "st", StaffID: "t", RequestedAt: at}, wantDuration: 15},
		{name: "keeps a given duration", appointment: domain.PTMAppointment{SchoolID: "s", StudentID: "st", StaffID: "t", RequestedAt: at, DurationMinutes: 30}, wantDuration: 30},
		{name: "missing staff", appointment: domain.PTMAppointment{SchoolID: "s", StudentID: "st", RequestedAt: at}, wantErr: domain.ErrInvalidPTMRequest},
		{name: "missing school", appointment: domain.PTMAppointment{StudentID: "st", StaffID: "t", RequestedAt: at}, wantErr: domain.ErrInvalidPTMRequest},
		{name: "missing time", appointment: domain.PTMAppointment{SchoolID: "s", StudentID: "st", StaffID: "t"}, wantErr: domain.ErrInvalidPTMRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.appointment.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && (tt.appointment.DurationMinutes != tt.wantDuration || tt.appointment.Status != domain.PTMStatusRequested) {
				t.Errorf("appointment = %+v", tt.appointment)
			}
		})
	}
}
