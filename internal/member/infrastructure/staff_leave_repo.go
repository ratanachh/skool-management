package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Staff Leaves
// -------------------------------------------------------------

// LockStaffLeaves takes a transaction-scoped advisory lock on (school, staff member). Every
// transaction filing a leave for the same staff member waits for the one holding it, so the
// overlap check and the insert that follows it run one request at a time. Without it, two
// concurrent inserts can wait on each other in the ex_staff_leave_active_dates exclusion
// constraint and PostgreSQL aborts one with a deadlock.
func (r *PostgresMemberRepository) LockStaffLeaves(ctx context.Context, schoolID string, staffID string) error {
	if _, ok := r.db.(pgx.Tx); !ok {
		return errors.New("lock staff leaves: must run inside a transaction")
	}
	if _, err := r.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('member.staff_leave:' || $1 || ':' || $2, 0))`, schoolID, staffID); err != nil {
		return fmt.Errorf("failed to lock staff leaves: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) CreateLeave(ctx context.Context, leave *domain.StaffLeave) error {
	query := `
		INSERT INTO staff_leaves (
			id, school_id, staff_id, leave_type, start_date, end_date, total_days,
			reason, status, applied_at, approved_by, rejection_reason, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`
	var approvedBy *string
	if leave.ApprovedBy != "" {
		approvedBy = &leave.ApprovedBy
	}

	_, err := r.db.Exec(ctx, query,
		leave.ID, leave.SchoolID, leave.StaffID, string(leave.LeaveType),
		leave.StartDate, leave.EndDate, leave.TotalDays, leave.Reason,
		string(leave.Status), leave.AppliedAt, approvedBy, leave.RejectionReason,
		leave.CreatedAt, leave.UpdatedAt,
	)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23P01" {
		return domain.ErrLeaveOverlap
	}
	if err != nil {
		return fmt.Errorf("failed to insert staff leave request: %w", err)
	}
	return nil
}

func (r *PostgresMemberRepository) GetLeave(ctx context.Context, schoolID string, id string) (*domain.StaffLeave, error) {
	query := `
		SELECT 
			l.id, l.school_id, l.staff_id, (s.first_name || ' ' || s.last_name) AS staff_name,
			l.leave_type, l.start_date, l.end_date, l.total_days, COALESCE(l.reason, ''),
			l.status, l.applied_at, COALESCE(l.approved_by, ''), COALESCE(l.rejection_reason, ''),
			l.created_at, l.updated_at
		FROM staff_leaves l
		INNER JOIN staff_members s ON l.staff_id = s.id
		WHERE l.id = $1 AND l.school_id = $2
	`
	var l domain.StaffLeave
	var lType, statusStr string

	err := r.db.QueryRow(ctx, query, id, schoolID).Scan(
		&l.ID, &l.SchoolID, &l.StaffID, &l.StaffName,
		&lType, &l.StartDate, &l.EndDate, &l.TotalDays, &l.Reason,
		&statusStr, &l.AppliedAt, &l.ApprovedBy, &l.RejectionReason,
		&l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrLeaveNotFound
		}
		return nil, fmt.Errorf("failed to get staff leave: %w", err)
	}

	l.LeaveType = domain.LeaveType(lType)
	l.Status = domain.LeaveStatus(statusStr)
	return &l, nil
}

func (r *PostgresMemberRepository) ListLeaves(ctx context.Context, schoolID string, staffID string, status string) ([]*domain.StaffLeave, error) {
	query := `
		SELECT 
			l.id, l.school_id, l.staff_id, (s.first_name || ' ' || s.last_name) AS staff_name,
			l.leave_type, l.start_date, l.end_date, l.total_days, COALESCE(l.reason, ''),
			l.status, l.applied_at, COALESCE(l.approved_by, ''), COALESCE(l.rejection_reason, ''),
			l.created_at, l.updated_at
		FROM staff_leaves l
		INNER JOIN staff_members s ON l.staff_id = s.id
		WHERE l.school_id = $1
		  AND (l.staff_id = $2 OR $2 = '')
		  AND (l.status = $3 OR $3 = '')
		ORDER BY l.applied_at DESC
	`
	rows, err := r.db.Query(ctx, query, schoolID, staffID, status)
	if err != nil {
		return nil, fmt.Errorf("failed to list staff leaves: %w", err)
	}
	defer rows.Close()

	var list []*domain.StaffLeave
	for rows.Next() {
		var l domain.StaffLeave
		var lType, statusStr string

		if err := rows.Scan(
			&l.ID, &l.SchoolID, &l.StaffID, &l.StaffName,
			&lType, &l.StartDate, &l.EndDate, &l.TotalDays, &l.Reason,
			&statusStr, &l.AppliedAt, &l.ApprovedBy, &l.RejectionReason,
			&l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, err
		}

		l.LeaveType = domain.LeaveType(lType)
		l.Status = domain.LeaveStatus(statusStr)
		list = append(list, &l)
	}
	return list, nil
}

// ListApprovedLeaves returns the APPROVED leaves of schoolID's staff among staffIDs that overlap
// from..to (dates, inclusive), only of leaveType unless it is empty.
func (r *PostgresMemberRepository) ListApprovedLeaves(ctx context.Context, schoolID string, staffIDs []string, from time.Time, to time.Time, leaveType domain.LeaveType) ([]domain.ApprovedLeave, error) {
	query := `
		SELECT staff_id, leave_type, start_date, end_date
		FROM staff_leaves
		WHERE school_id = $1
		  AND staff_id = ANY($2::text[])
		  AND status = $3
		  AND start_date <= $5::date AND end_date >= $4::date
		  AND (leave_type = $6 OR $6 = '')
		ORDER BY staff_id ASC, start_date ASC, id ASC
	`
	rows, err := r.db.Query(ctx, query, schoolID, staffIDs, string(domain.LeaveStatusApproved), from, to, string(leaveType))
	if err != nil {
		return nil, fmt.Errorf("failed to list approved leaves: %w", err)
	}
	leaves, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.ApprovedLeave, error) {
		var l domain.ApprovedLeave
		var lType string
		err := row.Scan(&l.StaffID, &lType, &l.StartDate, &l.EndDate)
		l.LeaveType = domain.LeaveType(lType)
		return l, err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list approved leaves: %w", err)
	}
	return leaves, nil
}

func (r *PostgresMemberRepository) UpdateLeaveStatus(ctx context.Context, schoolID string, id string, status domain.LeaveStatus, approvedBy string, rejectionReason string) error {
	query := `
		UPDATE staff_leaves
		SET status = $2, approved_by = $3, rejection_reason = $4, updated_at = NOW()
		WHERE id = $1 AND school_id = $5 AND status = 'PENDING'
	`
	var approvedByPtr *string
	if approvedBy != "" {
		approvedByPtr = &approvedBy
	}

	// The status guard makes the decision a compare-and-set: of parallel decisions, the row lock
	// lets exactly one update a PENDING row; the others re-check, find it decided, and change nothing.
	tag, err := r.db.Exec(ctx, query, id, string(status), approvedByPtr, rejectionReason, schoolID)
	if err != nil {
		return fmt.Errorf("failed to update leave status: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM staff_leaves WHERE id = $1 AND school_id = $2)`, id, schoolID).Scan(&exists); err != nil {
		return fmt.Errorf("failed to check leave: %w", err)
	}
	if exists {
		return domain.ErrLeaveAlreadyDecided
	}
	return domain.ErrLeaveNotFound
}
