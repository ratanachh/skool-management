package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/finance/domain"
	"github.com/ratanachh/skool-management/internal/finance/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
)

const otherSchoolID = "tenant-riverside-uuid-002"

// failingOutboxAppender rejects every event, so a service write that must be atomic with its
// outbox event has to be rolled back.
type failingOutboxAppender struct{}

func (failingOutboxAppender) Append(_ context.Context, _ pgx.Tx, _ eventbus.Event) error {
	return errors.New("outbox unavailable")
}

func newTestFeeService(repo *mockFinanceRepository) (*service.FeeService, *mockOutboxAppender) {
	ob := newOutboxAppender()
	return service.NewFeeService(repo, newTxRunner(repo), ob), ob
}

func validFeeStructureDTO() service.CreateFeeStructureDTO {
	return service.CreateFeeStructureDTO{
		AcademicYearID: testAcademicYearID, Name: "Term 1 Tuition", FeeHeadType: domain.FeeHeadTuition,
		Amount: 1000, Cycle: domain.FeeCycleTermly, LateFineType: domain.LateFineTypeFlat, LateFineValue: 25,
	}
}

func eventTypes(ob *mockOutboxAppender) []string {
	ob.mu.Lock()
	defer ob.mu.Unlock()
	types := make([]string, 0, len(ob.appended))
	for _, e := range ob.appended {
		types = append(types, e.Type)
	}
	return types
}

func TestFeeService_CreateFeeStructure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		mutate      func(dto *service.CreateFeeStructureDTO)
		wantErr     error
		wantAnyErr  bool
		wantDueDays int
	}{
		{name: "defaults the due day offset to 14", mutate: func(dto *service.CreateFeeStructureDTO) {}, wantDueDays: 14},
		{name: "keeps an explicit due day offset", mutate: func(dto *service.CreateFeeStructureDTO) { dto.DueDayOffset = 30 }, wantDueDays: 30},
		{name: "keeps a cent-precise amount", mutate: func(dto *service.CreateFeeStructureDTO) { dto.Amount = 99.99 }, wantDueDays: 14},
		{name: "rejects a zero amount", mutate: func(dto *service.CreateFeeStructureDTO) { dto.Amount = 0 }, wantErr: domain.ErrInvalidFeeAmount},
		{name: "rejects a negative amount", mutate: func(dto *service.CreateFeeStructureDTO) { dto.Amount = -50 }, wantErr: domain.ErrInvalidFeeAmount},
		{name: "rejects a missing name", mutate: func(dto *service.CreateFeeStructureDTO) { dto.Name = "" }, wantErr: domain.ErrInvalidFeeStructure},
		{name: "rejects an unknown cycle", mutate: func(dto *service.CreateFeeStructureDTO) { dto.Cycle = "WEEKLY" }, wantErr: domain.ErrInvalidFeeCycle},
		{name: "rejects an early bird percentage over 100", mutate: func(dto *service.CreateFeeStructureDTO) { dto.EarlyBirdDiscountPercentage = 120 }, wantAnyErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockFinanceRepository()
			svc, ob := newTestFeeService(repo)
			dto := validFeeStructureDTO()
			tt.mutate(&dto)

			fs, err := svc.CreateFeeStructure(context.Background(), testSchoolID, dto)
			if tt.wantErr != nil || tt.wantAnyErr {
				if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
					t.Fatalf("CreateFeeStructure() error = %v, want %v", err, tt.wantErr)
				}
				if len(repo.feeStructures) != 0 || len(eventTypes(ob)) != 0 {
					t.Fatal("an invalid fee structure must not be stored or announced")
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateFeeStructure() unexpected error: %v", err)
			}
			if fs.SchoolID != testSchoolID || !fs.IsActive || fs.Amount != dto.Amount || fs.DueDayOffset != tt.wantDueDays {
				t.Errorf("stored structure = %+v, want school %s, active, amount %v, due days %d", fs, testSchoolID, dto.Amount, tt.wantDueDays)
			}
			if got := eventTypes(ob); len(got) != 1 || got[0] != domain.EventFeeStructureCreated {
				t.Errorf("events = %v, want [%s]", got, domain.EventFeeStructureCreated)
			}
		})
	}
}

func TestFeeService_CreateFeeStructure_RollsBackWhenTheEventCannotBeWritten(t *testing.T) {
	t.Parallel()
	repo := newMockFinanceRepository()
	svc := service.NewFeeService(repo, newTxRunner(repo), failingOutboxAppender{})

	if _, err := svc.CreateFeeStructure(context.Background(), testSchoolID, validFeeStructureDTO()); err == nil {
		t.Fatal("CreateFeeStructure() succeeded although the outbox write failed")
	}
	if len(repo.feeStructures) != 0 {
		t.Error("the fee structure was kept although its event was never written")
	}
}

func TestFeeService_GetAndListFeeStructures_AreTenantScoped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc, _ := newTestFeeService(repo)

	own, err := svc.CreateFeeStructure(ctx, testSchoolID, validFeeStructureDTO())
	if err != nil {
		t.Fatalf("CreateFeeStructure() error: %v", err)
	}
	if _, err := svc.CreateFeeStructure(ctx, otherSchoolID, validFeeStructureDTO()); err != nil {
		t.Fatalf("CreateFeeStructure() for the other school error: %v", err)
	}

	if _, err := svc.GetFeeStructure(ctx, otherSchoolID, own.ID); !errors.Is(err, domain.ErrFeeStructureNotFound) {
		t.Errorf("GetFeeStructure() from another school error = %v, want ErrFeeStructureNotFound", err)
	}
	got, err := svc.GetFeeStructure(ctx, testSchoolID, own.ID)
	if err != nil || got.ID != own.ID {
		t.Errorf("GetFeeStructure() = %v, %v; want the school's own structure", got, err)
	}
	list, err := svc.ListFeeStructures(ctx, testSchoolID, "", "", false)
	if err != nil {
		t.Fatalf("ListFeeStructures() error: %v", err)
	}
	if len(list) != 1 || list[0].SchoolID != testSchoolID {
		t.Errorf("ListFeeStructures() = %d rows, want only the school's own 1", len(list))
	}
}

func TestFeeService_UpdateFeeStructure(t *testing.T) {
	t.Parallel()

	inactive := false
	tests := []struct {
		name       string
		schoolID   string
		missingID  bool
		dto        service.UpdateFeeStructureDTO
		wantErr    error
		wantAnyErr bool
		wantActive bool
		wantAmount float64
	}{
		{
			name: "updates the amount and keeps it active when is_active is omitted", schoolID: testSchoolID,
			dto:        service.UpdateFeeStructureDTO{Name: "Tuition v2", FeeHeadType: domain.FeeHeadTuition, Amount: 1250.5, Cycle: domain.FeeCycleTermly, DueDayOffset: 10},
			wantActive: true, wantAmount: 1250.5,
		},
		{
			name: "deactivates when is_active is false", schoolID: testSchoolID,
			dto:        service.UpdateFeeStructureDTO{Name: "Tuition", FeeHeadType: domain.FeeHeadTuition, Amount: 1000, Cycle: domain.FeeCycleTermly, IsActive: &inactive},
			wantActive: false, wantAmount: 1000,
		},
		{
			name: "another school cannot update it", schoolID: otherSchoolID,
			dto:     service.UpdateFeeStructureDTO{Name: "Hijack", Amount: 1, Cycle: domain.FeeCycleTermly},
			wantErr: domain.ErrFeeStructureNotFound,
		},
		{
			name: "unknown id is not found", schoolID: testSchoolID, missingID: true,
			dto:     service.UpdateFeeStructureDTO{Name: "x", Amount: 1, Cycle: domain.FeeCycleTermly},
			wantErr: domain.ErrFeeStructureNotFound,
		},
		{
			name: "a zero amount is rejected", schoolID: testSchoolID,
			dto:     service.UpdateFeeStructureDTO{Name: "Tuition", Amount: 0, Cycle: domain.FeeCycleTermly},
			wantErr: domain.ErrInvalidFeeAmount,
		},
		{
			name: "a negative due day offset is rejected", schoolID: testSchoolID,
			dto:        service.UpdateFeeStructureDTO{Name: "Tuition", Amount: 10, Cycle: domain.FeeCycleTermly, DueDayOffset: -1},
			wantAnyErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo := newMockFinanceRepository()
			svc, ob := newTestFeeService(repo)
			created, err := svc.CreateFeeStructure(ctx, testSchoolID, validFeeStructureDTO())
			if err != nil {
				t.Fatalf("CreateFeeStructure() error: %v", err)
			}
			id := created.ID
			if tt.missingID {
				id = "fs-does-not-exist"
			}

			got, err := svc.UpdateFeeStructure(ctx, tt.schoolID, id, tt.dto)
			if tt.wantErr != nil || tt.wantAnyErr {
				if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
					t.Fatalf("UpdateFeeStructure() error = %v, want %v", err, tt.wantErr)
				}
				stored, _ := repo.GetFeeStructure(ctx, testSchoolID, created.ID)
				if stored.Amount != created.Amount || stored.Name != created.Name {
					t.Errorf("a rejected update changed the stored row: %+v", stored)
				}
				if events := eventTypes(ob); len(events) != 1 {
					t.Errorf("events = %v, want only the create event", events)
				}
				return
			}
			if err != nil {
				t.Fatalf("UpdateFeeStructure() unexpected error: %v", err)
			}
			if got.Amount != tt.wantAmount || got.IsActive != tt.wantActive || got.Name != tt.dto.Name {
				t.Errorf("updated = %+v, want amount %v active %v name %q", got, tt.wantAmount, tt.wantActive, tt.dto.Name)
			}
			if events := eventTypes(ob); len(events) != 2 || events[1] != domain.EventFeeStructureUpdated {
				t.Errorf("events = %v, want create then %s", events, domain.EventFeeStructureUpdated)
			}
		})
	}
}

func TestFeeService_DeleteFeeStructure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		schoolID   string
		wantErr    error
		wantStored bool
	}{
		{name: "the owning school deletes it", schoolID: testSchoolID, wantStored: false},
		{name: "another school cannot delete it", schoolID: otherSchoolID, wantErr: domain.ErrFeeStructureNotFound, wantStored: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo := newMockFinanceRepository()
			svc, ob := newTestFeeService(repo)
			created, err := svc.CreateFeeStructure(ctx, testSchoolID, validFeeStructureDTO())
			if err != nil {
				t.Fatalf("CreateFeeStructure() error: %v", err)
			}

			err = svc.DeleteFeeStructure(ctx, tt.schoolID, created.ID)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("DeleteFeeStructure() error = %v, want %v", err, tt.wantErr)
			}
			_, getErr := repo.GetFeeStructure(ctx, testSchoolID, created.ID)
			if stored := getErr == nil; stored != tt.wantStored {
				t.Errorf("row still stored = %v, want %v", stored, tt.wantStored)
			}
			wantEvents := 1
			if tt.wantErr == nil {
				wantEvents = 2
			}
			if events := eventTypes(ob); len(events) != wantEvents {
				t.Errorf("events = %v, want %d", events, wantEvents)
			}
		})
	}
}

func TestFeeService_DeleteFeeStructure_KeepsTheRowWhenTheEventCannotBeWritten(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	created, err := service.NewFeeService(repo, newTxRunner(repo), newOutboxAppender()).CreateFeeStructure(ctx, testSchoolID, validFeeStructureDTO())
	if err != nil {
		t.Fatalf("CreateFeeStructure() error: %v", err)
	}
	svc := service.NewFeeService(repo, newTxRunner(repo), failingOutboxAppender{})
	if err := svc.DeleteFeeStructure(ctx, testSchoolID, created.ID); err == nil {
		t.Fatal("DeleteFeeStructure() succeeded although the outbox write failed")
	}
	if _, err := repo.GetFeeStructure(ctx, testSchoolID, created.ID); err != nil {
		t.Error("the fee structure was deleted although its event was never written")
	}
}

func TestFeeService_CreateStudentDiscount(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		dto      service.CreateStudentDiscountDTO
		wantErr  error
		wantName string
	}{
		{
			name:     "percentage scholarship defaults its reason and name",
			dto:      service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 15},
			wantName: "OTHER Discount",
		},
		{
			name:     "full 100 percent scholarship is allowed",
			dto:      service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 100, Reason: domain.DiscountReasonMerit},
			wantName: "MERIT Discount",
		},
		{
			name:     "flat concession keeps its name",
			dto:      service.CreateStudentDiscountDTO{StudentID: "std-1", Name: "Sibling", Type: domain.DiscountTypeFlat, Value: 50.25, Reason: domain.DiscountReasonSibling},
			wantName: "Sibling",
		},
		{name: "percentage over 100 is rejected", dto: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 100.5}, wantErr: domain.ErrInvalidDiscountValue},
		{name: "zero value is rejected", dto: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 0}, wantErr: domain.ErrInvalidDiscountValue},
		{name: "negative value is rejected", dto: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: -10}, wantErr: domain.ErrInvalidDiscountValue},
		{name: "unknown type is rejected", dto: service.CreateStudentDiscountDTO{StudentID: "std-1", Type: "VOUCHER", Value: 10}, wantErr: domain.ErrInvalidDiscountType},
		{name: "missing student is rejected", dto: service.CreateStudentDiscountDTO{Type: domain.DiscountTypeFlat, Value: 10}, wantErr: domain.ErrInvalidStudentDiscount},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockFinanceRepository()
			svc, ob := newTestFeeService(repo)

			d, err := svc.CreateStudentDiscount(context.Background(), testSchoolID, tt.dto)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("CreateStudentDiscount() error = %v, want %v", err, tt.wantErr)
				}
				if len(repo.discounts) != 0 || len(eventTypes(ob)) != 0 {
					t.Fatal("an invalid discount must not be stored or announced")
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateStudentDiscount() unexpected error: %v", err)
			}
			if d.SchoolID != testSchoolID || !d.IsActive || d.Value != tt.dto.Value || d.Name != tt.wantName {
				t.Errorf("stored discount = %+v, want school %s, active, value %v, name %q", d, testSchoolID, tt.dto.Value, tt.wantName)
			}
			if events := eventTypes(ob); len(events) != 1 || events[0] != domain.EventStudentDiscountCreated {
				t.Errorf("events = %v, want [%s]", events, domain.EventStudentDiscountCreated)
			}
		})
	}
}

func TestFeeService_UpdateStudentDiscount(t *testing.T) {
	t.Parallel()

	inactive := false
	tests := []struct {
		name       string
		schoolID   string
		dto        service.UpdateStudentDiscountDTO
		wantErr    error
		wantValue  float64
		wantActive bool
	}{
		{
			name: "changes the value and keeps it active", schoolID: testSchoolID,
			dto:       service.UpdateStudentDiscountDTO{Name: "Merit", Type: domain.DiscountTypePercentage, Value: 20, Reason: domain.DiscountReasonMerit},
			wantValue: 20, wantActive: true,
		},
		{
			name: "revokes the discount", schoolID: testSchoolID,
			dto:       service.UpdateStudentDiscountDTO{Name: "Merit", Type: domain.DiscountTypePercentage, Value: 15, Reason: domain.DiscountReasonMerit, IsActive: &inactive},
			wantValue: 15, wantActive: false,
		},
		{
			name: "another school cannot change it", schoolID: otherSchoolID,
			dto:     service.UpdateStudentDiscountDTO{Type: domain.DiscountTypePercentage, Value: 100},
			wantErr: domain.ErrStudentDiscountNotFound,
		},
		{
			name: "raising a percentage above 100 is rejected", schoolID: testSchoolID,
			dto:     service.UpdateStudentDiscountDTO{Type: domain.DiscountTypePercentage, Value: 101},
			wantErr: domain.ErrInvalidDiscountValue,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			repo := newMockFinanceRepository()
			svc, ob := newTestFeeService(repo)
			created, err := svc.CreateStudentDiscount(ctx, testSchoolID, service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypePercentage, Value: 15, Reason: domain.DiscountReasonMerit})
			if err != nil {
				t.Fatalf("CreateStudentDiscount() error: %v", err)
			}

			got, err := svc.UpdateStudentDiscount(ctx, tt.schoolID, created.ID, tt.dto)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("UpdateStudentDiscount() error = %v, want %v", err, tt.wantErr)
				}
				stored, _ := repo.GetStudentDiscount(ctx, testSchoolID, created.ID)
				if stored.Value != 15 || !stored.IsActive {
					t.Errorf("a rejected update changed the stored row: %+v", stored)
				}
				if events := eventTypes(ob); len(events) != 1 {
					t.Errorf("events = %v, want only the create event", events)
				}
				return
			}
			if err != nil {
				t.Fatalf("UpdateStudentDiscount() unexpected error: %v", err)
			}
			if got.Value != tt.wantValue || got.IsActive != tt.wantActive || got.StudentID != "std-1" {
				t.Errorf("updated = %+v, want value %v active %v for std-1", got, tt.wantValue, tt.wantActive)
			}
			if events := eventTypes(ob); len(events) != 2 || events[1] != domain.EventStudentDiscountUpdated {
				t.Errorf("events = %v, want create then %s", events, domain.EventStudentDiscountUpdated)
			}
		})
	}
}

func TestFeeService_ListAndDeleteStudentDiscounts_AreTenantScoped(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := newMockFinanceRepository()
	svc, ob := newTestFeeService(repo)
	dto := service.CreateStudentDiscountDTO{StudentID: "std-1", Type: domain.DiscountTypeFlat, Value: 30}
	own, err := svc.CreateStudentDiscount(ctx, testSchoolID, dto)
	if err != nil {
		t.Fatalf("CreateStudentDiscount() error: %v", err)
	}
	if _, err := svc.CreateStudentDiscount(ctx, otherSchoolID, dto); err != nil {
		t.Fatalf("CreateStudentDiscount() for the other school error: %v", err)
	}

	list, err := svc.ListStudentDiscounts(ctx, testSchoolID, "std-1", true)
	if err != nil {
		t.Fatalf("ListStudentDiscounts() error: %v", err)
	}
	if len(list) != 1 || list[0].ID != own.ID {
		t.Errorf("ListStudentDiscounts() returned %d rows, want only the school's own discount", len(list))
	}

	if err := svc.DeleteStudentDiscount(ctx, otherSchoolID, own.ID); !errors.Is(err, domain.ErrStudentDiscountNotFound) {
		t.Errorf("DeleteStudentDiscount() from another school error = %v, want ErrStudentDiscountNotFound", err)
	}
	if _, err := repo.GetStudentDiscount(ctx, testSchoolID, own.ID); err != nil {
		t.Fatal("another school's delete removed the discount")
	}
	if err := svc.DeleteStudentDiscount(ctx, testSchoolID, own.ID); err != nil {
		t.Fatalf("DeleteStudentDiscount() error: %v", err)
	}
	if _, err := repo.GetStudentDiscount(ctx, testSchoolID, own.ID); !errors.Is(err, domain.ErrStudentDiscountNotFound) {
		t.Error("the discount is still stored after its school deleted it")
	}
	if events := eventTypes(ob); events[len(events)-1] != domain.EventStudentDiscountDeleted {
		t.Errorf("last event = %s, want %s", events[len(events)-1], domain.EventStudentDiscountDeleted)
	}
}
