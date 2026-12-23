package domain

import (
	"time"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

// Staff records belong to member-service. Payroll reads what it pays from there (ADR-007) and keeps
// only staff IDs and the copies a payslip makes when it is generated.
var (
	// ErrStaffNotFound answers a staff ID that is unknown, of another school, or no longer exists,
	// and a user who is not staff of the school. The text is the one member-service answered.
	ErrStaffNotFound = apperr.New("staff member not found")
	// ErrStaffDirectoryUnavailable is returned when member-service cannot answer: payroll then
	// refuses the request (503) and writes nothing.
	ErrStaffDirectoryUnavailable = apperr.New("staff records are temporarily unavailable, please try again")
)

// LeaveTypeUnpaid is the leave type whose approved days are deducted from pay.
const LeaveTypeUnpaid = "UNPAID"

// StaffProfile is what payroll needs to pay a staff member: name, codes and bank details.
type StaffProfile struct {
	ID                    string
	FirstName             string
	LastName              string
	EmployeeCode          string
	Department            string
	Designation           string
	BankAccountHolderName string
	BankAccountNumber     string
	BankName              string
}

// StaffLeave is one approved leave of a staff member, dates at midnight UTC, both inclusive.
type StaffLeave struct {
	StaffID   string
	LeaveType string
	StartDate time.Time
	EndDate   time.Time
}
