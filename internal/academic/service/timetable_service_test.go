package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
)

func TestAcademicService_TimetablePeriodsManagement(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// 1. Create Bell Schedule Period
	pDTO := service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
		Type:         domain.PeriodTypeLesson,
		DayOfWeek:    domain.DayAll,
	}

	period, err := svc.CreatePeriod(ctx, schoolID, pDTO)
	if err != nil {
		t.Fatalf("CreatePeriod() failed: %v", err)
	}

	if period.Name != "Period 1" {
		t.Errorf("Expected name 'Period 1', got '%s'", period.Name)
	}

	// 2. Unhappy path: End time before start time
	invalidDTO := service.CreatePeriodDTO{
		Name:      "Invalid Period",
		StartTime: "09:00",
		EndTime:   "08:00",
	}
	_, err = svc.CreatePeriod(ctx, schoolID, invalidDTO)
	if !errors.Is(err, domain.ErrInvalidTimeRange) {
		t.Errorf("Expected ErrInvalidTimeRange, got %v", err)
	}

	// 3. List periods
	periods, err := svc.ListPeriods(ctx, schoolID, "ALL")
	if err != nil || len(periods) != 1 {
		t.Fatalf("Expected 1 period, got %d (err: %v)", len(periods), err)
	}
}

func TestAcademicService_TimetableSlotAssignmentAndConflicts(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	// Setup prerequisites: Class, Section, Subject, Period, Year
	year, _ := svc.CreateAcademicYear(ctx, schoolID, service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	classA, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	classB, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	secA, _ := svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{ClassID: classA.ID, Name: "A"})
	secB, _ := svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{ClassID: classB.ID, Name: "B"})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "ENG-101", Name: "English"})

	period1, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
	})

	teacherID := "usr-teacher-john"
	room101 := "Room 101"

	// 1. Assign first slot successfully
	slot1, err := svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classA.ID,
		SectionID:      secA.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     room101,
	})
	if err != nil {
		t.Fatalf("AssignSlot() failed: %v", err)
	}
	if slot1 == nil {
		t.Fatal("Expected created slot, got nil")
	}

	// 2. Conflict Test: Teacher Clash (trying to assign same teacher to Class B at same period & day)
	_, err = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classB.ID,
		SectionID:      secB.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID, // Same teacher!
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 202",
	})
	if !errors.Is(err, domain.ErrTeacherConflict) {
		t.Errorf("Expected ErrTeacherConflict, got %v", err)
	}

	// 3. Conflict Test: Room Clash (trying to book Room 101 for Class B at same period & day)
	_, err = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classB.ID,
		SectionID:      secB.ID,
		SubjectID:      subj.ID,
		TeacherID:      "usr-teacher-sarah", // Different teacher
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     room101, // Same room!
	})
	if !errors.Is(err, domain.ErrRoomConflict) {
		t.Errorf("Expected ErrRoomConflict, got %v", err)
	}

	// 4. Conflict Test: Class Double-Booking (trying to assign another subject to Class A at same period & day)
	subjMath, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "MATH-102", Name: "Math"})
	_, err = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        classA.ID, // Same class
		SectionID:      secA.ID,
		SubjectID:      subjMath.ID,
		TeacherID:      "usr-teacher-sarah",
		PeriodID:       period1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Room 202",
	})
	if !errors.Is(err, domain.ErrClassSlotConflict) {
		t.Errorf("Expected ErrClassSlotConflict, got %v", err)
	}
}

func TestAcademicService_TimetableGridAndTeacherSchedule(t *testing.T) {
	repo := newMockAcademicRepository()
	svc := newAcademicServiceForTest(repo)
	ctx := context.Background()
	schoolID := "tenant-greenwood-uuid-001"

	year, _ := svc.CreateAcademicYear(ctx, schoolID, service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, service.CreateClassDTO{Name: "Grade 12", Code: "G12", GradeLevel: 12})
	sec, _ := svc.CreateSection(ctx, schoolID, service.CreateSectionDTO{ClassID: class.ID, Name: "A"})
	subj, _ := svc.CreateSubject(ctx, schoolID, service.CreateSubjectDTO{Code: "PHY-101", Name: "Physics"})

	p1, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50"})
	p2, _ := svc.CreatePeriod(ctx, schoolID, service.CreatePeriodDTO{Name: "Period 2", PeriodNumber: 2, StartTime: "09:00", EndTime: "09:50"})

	teacherID := "usr-teacher-einstein"

	_, _ = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Lab 1",
	})

	_, _ = svc.AssignSlot(ctx, schoolID, service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p2.ID,
		DayOfWeek:      domain.DayTuesday,
		RoomNumber:     "Lab 1",
	})

	// 1. Test Grid View
	grid, err := svc.GetClassTimetableGrid(ctx, schoolID, class.ID, sec.ID)
	if err != nil {
		t.Fatalf("GetClassTimetableGrid() failed: %v", err)
	}
	if grid.ClassName != "Grade 12" {
		t.Errorf("Expected class name 'Grade 12', got '%s'", grid.ClassName)
	}
	if len(grid.Schedule[domain.DayMonday]) != 1 {
		t.Errorf("Expected 1 slot on Monday, got %d", len(grid.Schedule[domain.DayMonday]))
	}

	// 2. Test Teacher Schedule Aggregation
	teacherSched, err := svc.GetTeacherSchedule(ctx, schoolID, teacherID)
	if err != nil {
		t.Fatalf("GetTeacherSchedule() failed: %v", err)
	}
	if teacherSched.TotalPeriods != 2 {
		t.Errorf("Expected 2 total periods for teacher, got %d", teacherSched.TotalPeriods)
	}
}
