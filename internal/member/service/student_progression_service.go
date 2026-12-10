package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/member/domain"
)

// -------------------------------------------------------------
// Student Progression & Promotions
// -------------------------------------------------------------

func (s *MemberService) PromoteStudent(ctx context.Context, schoolID string, studentID string, dto PromoteStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	fromClassID, fromAcademicYearID := student.ClassID, student.AcademicYearID

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		progression := &domain.StudentProgression{
			ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID,
			StudentName:        fmt.Sprintf("%s %s", student.FirstName, student.LastName),
			FromAcademicYearID: fromAcademicYearID, ToAcademicYearID: dto.TargetAcademicYearID,
			FromClassID: fromClassID, ToClassID: dto.TargetClassID,
			FromSectionID: student.SectionID, ToSectionID: dto.TargetSectionID,
			Action: domain.ProgressionActionPromoted, Notes: dto.Notes, ProcessedBy: dto.ProcessedBy,
			CreatedAt: time.Now(),
		}
		if err := txRepo.RecordProgression(ctx, progression); err != nil {
			return err
		}

		student.AcademicYearID = dto.TargetAcademicYearID
		student.ClassID = dto.TargetClassID
		student.SectionID = dto.TargetSectionID
		student.Status = domain.StudentStatusPromoted
		student.UpdatedAt = time.Now()
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}

		return s.publish(ctx, tx, domain.EventStudentPromoted, schoolID, domain.StudentPromotedPayload{
			StudentID: student.ID, SchoolID: schoolID, FromClassID: fromClassID, ToClassID: dto.TargetClassID,
			FromAcademicYearID: fromAcademicYearID, ToAcademicYearID: dto.TargetAcademicYearID,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

// BatchPromoteStudents promotes the enrolled students of the source class (and section), or the
// named students of it. A batch with no source class is refused (domain.ErrSourceClassRequired),
// never widened to the whole school. Every named student must be a student of the school in the
// source class, else the batch is domain.ErrStudentNotFound and nothing changes; the database
// checks the school again for each row inside the one transaction (RecordProgression).
func (s *MemberService) BatchPromoteStudents(ctx context.Context, schoolID string, dto BatchPromoteDTO) (int, error) {
	if strings.TrimSpace(dto.SourceClassID) == "" {
		return 0, domain.ErrSourceClassRequired
	}
	students, err := s.repo.ListStudents(ctx, schoolID, dto.SourceClassID, dto.SourceSectionID, "")
	if err != nil {
		return 0, err
	}
	var studentIDs []string
	if len(dto.StudentIDs) > 0 {
		inSource := make(map[string]struct{}, len(students))
		for _, std := range students {
			inSource[std.ID] = struct{}{}
		}
		seen := make(map[string]struct{}, len(dto.StudentIDs))
		for _, id := range dto.StudentIDs {
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			if _, ok := inSource[id]; !ok {
				return 0, domain.ErrStudentNotFound
			}
			studentIDs = append(studentIDs, id)
		}
	} else {
		for _, std := range students {
			if std.Status == domain.StudentStatusEnrolled {
				studentIDs = append(studentIDs, std.ID)
			}
		}
	}

	if len(studentIDs) == 0 {
		return 0, nil
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		for _, id := range studentIDs {
			if err := txRepo.RecordProgression(ctx, &domain.StudentProgression{
				ID: uuid.New().String(), SchoolID: schoolID, StudentID: id,
				FromAcademicYearID: dto.SourceAcademicYearID, ToAcademicYearID: dto.TargetAcademicYearID,
				FromClassID: dto.SourceClassID, ToClassID: dto.TargetClassID,
				FromSectionID: dto.SourceSectionID, ToSectionID: dto.TargetSectionID,
				Action: domain.ProgressionActionPromoted, Notes: dto.Notes, ProcessedBy: dto.ProcessedBy,
				CreatedAt: time.Now(),
			}); err != nil {
				return err
			}
		}

		if err := txRepo.BatchUpdateClassSection(ctx, schoolID, studentIDs, dto.TargetAcademicYearID, dto.TargetClassID, dto.TargetSectionID, domain.StudentStatusPromoted); err != nil {
			return err
		}

		return s.publish(ctx, tx, domain.EventStudentBatchPromote, schoolID, domain.StudentBatchPromotedPayload{
			SchoolID: schoolID, StudentIDs: studentIDs, TargetClassID: dto.TargetClassID,
			TargetAcademicYearID: dto.TargetAcademicYearID, Count: len(studentIDs),
		})
	})
	if err != nil {
		return 0, err
	}
	return len(studentIDs), nil
}

func (s *MemberService) RetainStudent(ctx context.Context, schoolID string, studentID string, dto RetainStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		progression := &domain.StudentProgression{
			ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID,
			StudentName:        fmt.Sprintf("%s %s", student.FirstName, student.LastName),
			FromAcademicYearID: student.AcademicYearID, ToAcademicYearID: dto.AcademicYearID,
			FromClassID: student.ClassID, ToClassID: dto.ClassID,
			FromSectionID: student.SectionID, ToSectionID: dto.SectionID,
			Action: domain.ProgressionActionRetained, Notes: dto.Reason, ProcessedBy: dto.ProcessedBy,
			CreatedAt: time.Now(),
		}
		if err := txRepo.RecordProgression(ctx, progression); err != nil {
			return err
		}

		student.AcademicYearID = dto.AcademicYearID
		student.ClassID = dto.ClassID
		student.SectionID = dto.SectionID
		student.Status = domain.StudentStatusRetained
		student.UpdatedAt = time.Now()
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}

		return s.publish(ctx, tx, domain.EventStudentRetained, schoolID, domain.StudentRetainedPayload{
			StudentID: student.ID, SchoolID: schoolID, AcademicYearID: dto.AcademicYearID,
			ClassID: dto.ClassID, Reason: dto.Reason,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

func (s *MemberService) WithdrawStudent(ctx context.Context, schoolID string, studentID string, dto WithdrawStudentDTO) (*domain.Student, error) {
	student, err := s.repo.GetStudent(ctx, schoolID, studentID)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	student.TransferCertificateNo = dto.TransferCertNumber
	student.WithdrawalReason = dto.Reason
	student.WithdrawnAt = &now
	student.Status = domain.StudentStatusWithdrawn
	student.UpdatedAt = now

	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.MemberRepository, tx pgx.Tx) error {
		progression := &domain.StudentProgression{
			ID: uuid.New().String(), SchoolID: schoolID, StudentID: student.ID,
			StudentName:        fmt.Sprintf("%s %s", student.FirstName, student.LastName),
			FromAcademicYearID: student.AcademicYearID, FromClassID: student.ClassID, FromSectionID: student.SectionID,
			Action: domain.ProgressionActionTransferred, Notes: fmt.Sprintf("TC #%s - %s", dto.TransferCertNumber, dto.Reason),
			ProcessedBy: dto.ProcessedBy, CreatedAt: now,
		}
		if err := txRepo.RecordProgression(ctx, progression); err != nil {
			return err
		}
		if err := txRepo.UpdateStudent(ctx, student); err != nil {
			return err
		}
		return s.publish(ctx, tx, domain.EventStudentWithdrawn, schoolID, domain.StudentWithdrawnPayload{
			StudentID: student.ID, SchoolID: schoolID, TransferCertNumber: dto.TransferCertNumber, Reason: dto.Reason,
		})
	})
	if err != nil {
		return nil, err
	}
	return student, nil
}

func (s *MemberService) ListStudentProgressions(ctx context.Context, schoolID string, studentID string) ([]*domain.StudentProgression, error) {
	return s.repo.ListStudentProgressions(ctx, schoolID, studentID)
}
