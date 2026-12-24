package domain

import (
	"context"
	"time"
)

type MemberRepository interface {
	// Staff Management
	CreateStaff(ctx context.Context, staff *StaffMember) error
	GetStaff(ctx context.Context, schoolID string, id string) (*StaffMember, error)
	// ListExistingStaffIDs returns the IDs among ids that are staff members of schoolID.
	ListExistingStaffIDs(ctx context.Context, schoolID string, ids []string) ([]string, error)
	// ListPayrollProfiles returns the payroll profiles of the staff members of schoolID among ids,
	// whatever their status; with no ids, those of every ACTIVE staff member. IDs of another school
	// or none are left out.
	ListPayrollProfiles(ctx context.Context, schoolID string, ids []string) ([]PayrollProfile, error)
	GetStaffByEmployeeCode(ctx context.Context, schoolID string, employeeCode string) (*StaffMember, error)
	ListStaff(ctx context.Context, schoolID string, department string, designation string, role string, status string) ([]*StaffMember, error)
	SearchStaff(ctx context.Context, schoolID string, filter StaffFilter) ([]*StaffMember, int64, error)
	GetStaffStats(ctx context.Context, schoolID string) (*StaffStats, error)
	UpdateStaff(ctx context.Context, staff *StaffMember) error
	DeleteStaff(ctx context.Context, schoolID string, id string) error

	// Staff Leaves
	// LockStaffLeaves serializes leave filing for one staff member of schoolID until the
	// transaction it runs in ends. It must run inside RunInTx.
	LockStaffLeaves(ctx context.Context, schoolID string, staffID string) error
	CreateLeave(ctx context.Context, leave *StaffLeave) error
	GetLeave(ctx context.Context, schoolID string, id string) (*StaffLeave, error)
	ListLeaves(ctx context.Context, schoolID string, staffID string, status string) ([]*StaffLeave, error)
	// ListApprovedLeaves returns the APPROVED leaves of schoolID's staff members among staffIDs that
	// overlap from..to (dates, inclusive), of leaveType only unless it is empty.
	ListApprovedLeaves(ctx context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType LeaveType) ([]ApprovedLeave, error)
	// UpdateLeaveStatus decides a PENDING leave. A leave of another school or none is
	// ErrLeaveNotFound; one already decided is ErrLeaveAlreadyDecided.
	UpdateLeaveStatus(ctx context.Context, schoolID string, id string, status LeaveStatus, approvedBy string, rejectionReason string) error

	// Performance Reviews
	CreateReview(ctx context.Context, review *PerformanceReview) error
	ListReviews(ctx context.Context, schoolID string, staffID string) ([]*PerformanceReview, error)

	// Student Admissions & Directory
	CreateStudent(ctx context.Context, student *Student) error
	GetStudent(ctx context.Context, schoolID string, id string) (*Student, error)
	ListStudents(ctx context.Context, schoolID string, classID string, sectionID string, status string) ([]*Student, error)
	SearchStudents(ctx context.Context, schoolID string, filter StudentFilter) ([]*Student, int64, error)
	GetStudentStats(ctx context.Context, schoolID string) (*StudentStats, error)
	UpdateStudent(ctx context.Context, student *Student) error
	BatchUpdateClassSection(ctx context.Context, schoolID string, studentIDs []string, targetAcademicYearID string, targetClassID string, targetSectionID string, status StudentStatus) error

	// Guardians & Sibling Associations
	CreateGuardian(ctx context.Context, guardian *Guardian) error
	GetGuardian(ctx context.Context, schoolID string, id string) (*Guardian, error)
	UpdateGuardian(ctx context.Context, guardian *Guardian) error
	// UpdateGuardianDetails saves the editable details of a guardian of guardian.SchoolID; its login
	// and primary flag are not written, so a parent registering at the same time keeps the login.
	UpdateGuardianDetails(ctx context.Context, guardian *Guardian) error
	ListGuardians(ctx context.Context, schoolID string, search string) ([]*Guardian, error)
	// LinkStudentGuardian links a student and a guardian of mapping.SchoolID; if either is not
	// of that school it stores nothing and returns ErrStudentNotFound or ErrGuardianNotFound.
	LinkStudentGuardian(ctx context.Context, mapping *StudentGuardian) error
	ListStudentGuardians(ctx context.Context, schoolID string, studentID string) ([]*Guardian, error)
	// UnlinkStudentGuardian removes the link between a student and a guardian of schoolID; when the
	// school has no such link it removes nothing and returns ErrGuardianNotFound. It also closes the
	// student's guardian claim, see GuardianClaimClosed.
	UnlinkStudentGuardian(ctx context.Context, schoolID string, studentID string, guardianID string) error
	// GuardianClaimClosed reports whether an admin has ever unlinked a guardian from the student of
	// schoolID, so that the contact on the student record no longer lets a parent register. In a
	// transaction the answer holds until it ends: an unlink waits for it.
	GuardianClaimClosed(ctx context.Context, schoolID string, studentID string) (bool, error)
	// ClearOtherPrimaryGuardians marks every guardian of the student but keepGuardianID as not primary.
	ClearOtherPrimaryGuardians(ctx context.Context, schoolID string, studentID string, keepGuardianID string) error
	ListGuardianStudents(ctx context.Context, schoolID string, guardianID string) ([]*Student, error)
	// ListGuardiansOfStudents lists, once each, the guardians of schoolID linked to any of studentIDs.
	ListGuardiansOfStudents(ctx context.Context, schoolID string, studentIDs []string) ([]*Guardian, error)
	// ListStudentUserLinks returns, for each of studentIDs that is a student of schoolID, the user IDs
	// linked to it (its own user and its guardians' users). A student with no linked user is omitted.
	ListStudentUserLinks(ctx context.Context, schoolID string, studentIDs []string) ([]StudentUserLinks, error)

	// Student Progression & Promotions
	// RecordProgression stores a progression of a student of progression.SchoolID; a student of
	// another school or none is ErrStudentNotFound and nothing is stored.
	RecordProgression(ctx context.Context, progression *StudentProgression) error
	ListStudentProgressions(ctx context.Context, schoolID string, studentID string) ([]*StudentProgression, error)

	// Self-Service Identity Resolution (Student & Parent Portals)
	GetStudentByUserID(ctx context.Context, schoolID string, userID string) (*Student, error)
	GetGuardianByUserID(ctx context.Context, schoolID string, userID string) (*Guardian, error)
	GetStaffByUserID(ctx context.Context, schoolID string, userID string) (*StaffMember, error)

	// Student Leave Requests (Parent Portal)
	CreateStudentLeaveRequest(ctx context.Context, leave *StudentLeaveRequest) error
	GetStudentLeaveRequest(ctx context.Context, schoolID string, id string) (*StudentLeaveRequest, error)
	ListStudentLeaveRequests(ctx context.Context, schoolID string, studentID string, status string) ([]*StudentLeaveRequest, error)
	// UpdateStudentLeaveRequestStatus decides a PENDING request. A request of another school or
	// none is ErrLeaveRequestNotFound; one already decided is ErrLeaveRequestAlreadyDecided.
	UpdateStudentLeaveRequestStatus(ctx context.Context, schoolID string, id string, status LeaveRequestStatus, reviewedByUserID string, rejectionReason string) error

	// Parent-Teacher Meeting Appointments (Parent Portal)
	CreatePTMAppointment(ctx context.Context, appointment *PTMAppointment) error
	GetPTMAppointment(ctx context.Context, schoolID string, id string) (*PTMAppointment, error)
	ListPTMAppointments(ctx context.Context, schoolID string, guardianID string, staffID string, status string) ([]*PTMAppointment, error)
	UpdatePTMAppointmentStatus(ctx context.Context, schoolID string, id string, status PTMStatus, teacherNotes string) error
}
