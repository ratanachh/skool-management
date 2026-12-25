package service_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/apperr"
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

	period, err := svc.CreatePeriod(ctx, schoolID, "actor-1", pDTO)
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
	_, err = svc.CreatePeriod(ctx, schoolID, "actor-1", invalidDTO)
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
	year, _ := svc.CreateAcademicYear(ctx, schoolID, "actor-1", service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	classA, _ := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{Name: "Grade 10", Code: "G10", GradeLevel: 10})
	classB, _ := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{Name: "Grade 11", Code: "G11", GradeLevel: 11})
	secA, _ := svc.CreateSection(ctx, schoolID, "actor-1", service.CreateSectionDTO{ClassID: classA.ID, Name: "A"})
	secB, _ := svc.CreateSection(ctx, schoolID, "actor-1", service.CreateSectionDTO{ClassID: classB.ID, Name: "B"})
	subj, _ := svc.CreateSubject(ctx, schoolID, "actor-1", service.CreateSubjectDTO{Code: "ENG-101", Name: "English"})

	period1, _ := svc.CreatePeriod(ctx, schoolID, "actor-1", service.CreatePeriodDTO{
		Name:         "Period 1",
		PeriodNumber: 1,
		StartTime:    "08:00",
		EndTime:      "08:50",
	})

	teacherID := "usr-teacher-john"
	room101 := "Room 101"

	// 1. Assign first slot successfully
	slot1, err := svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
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
	_, err = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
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
	_, err = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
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
	subjMath, _ := svc.CreateSubject(ctx, schoolID, "actor-1", service.CreateSubjectDTO{Code: "MATH-102", Name: "Math"})
	_, err = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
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

	year, _ := svc.CreateAcademicYear(ctx, schoolID, "actor-1", service.CreateAcademicYearDTO{
		Name:      "2026-2027",
		StartDate: time.Now(),
		EndDate:   time.Now().AddDate(1, 0, 0),
		IsCurrent: true,
	})
	class, _ := svc.CreateClass(ctx, schoolID, "actor-1", service.CreateClassDTO{Name: "Grade 12", Code: "G12", GradeLevel: 12})
	sec, _ := svc.CreateSection(ctx, schoolID, "actor-1", service.CreateSectionDTO{ClassID: class.ID, Name: "A"})
	subj, _ := svc.CreateSubject(ctx, schoolID, "actor-1", service.CreateSubjectDTO{Code: "PHY-101", Name: "Physics"})

	p1, _ := svc.CreatePeriod(ctx, schoolID, "actor-1", service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:50"})
	p2, _ := svc.CreatePeriod(ctx, schoolID, "actor-1", service.CreatePeriodDTO{Name: "Period 2", PeriodNumber: 2, StartTime: "09:00", EndTime: "09:50"})

	teacherID := "usr-teacher-einstein"

	_, _ = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
		AcademicYearID: year.ID,
		ClassID:        class.ID,
		SectionID:      sec.ID,
		SubjectID:      subj.ID,
		TeacherID:      teacherID,
		PeriodID:       p1.ID,
		DayOfWeek:      domain.DayMonday,
		RoomNumber:     "Lab 1",
	})

	_, _ = svc.AssignSlot(ctx, schoolID, "actor-1", service.AssignSlotDTO{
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
	grid, err := svc.GetClassTimetableGrid(ctx, schoolID, class.ID, sec.ID, "", "")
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

// Every period edit takes the periods key first, before it reads the period; a time or day change
// then takes every day key, sorted, so period writes and bookings never lock keys in opposite orders.
func TestUpdatePeriod_LocksThePeriodsKeyFirstAndEveryDayOnATimeChange(t *testing.T) {
	t.Parallel()
	const schoolID = "school-locks"
	tests := []struct {
		name string
		dto  service.UpdatePeriodDTO
		want []string
	}{
		{
			name: "time change locks the periods key, then every day sorted",
			dto:  service.UpdatePeriodDTO{StartTime: "08:05", EndTime: "08:55"},
			want: []string{"timetable:periods", "timetable:FRIDAY", "timetable:MONDAY", "timetable:SATURDAY", "timetable:SUNDAY", "timetable:THURSDAY", "timetable:TUESDAY", "timetable:WEDNESDAY"},
		},
		{
			name: "day change locks the periods key, then every day sorted",
			dto:  service.UpdatePeriodDTO{DayOfWeek: domain.DayFriday},
			want: []string{"timetable:periods", "timetable:FRIDAY", "timetable:MONDAY", "timetable:SATURDAY", "timetable:SUNDAY", "timetable:THURSDAY", "timetable:TUESDAY", "timetable:WEDNESDAY"},
		},
		{
			name: "rename takes the periods key only",
			dto:  service.UpdatePeriodDTO{Name: "Renamed"},
			want: []string{"timetable:periods"},
		},
		{
			name: "edit that changes nothing still reads under the periods key",
			dto:  service.UpdatePeriodDTO{Name: "P1"},
			want: []string{"timetable:periods"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			svc := newAcademicServiceForTest(repo)
			repo.periods["p1"] = &domain.TimetablePeriod{
				ID: "p1", SchoolID: schoolID, Name: "P1", PeriodNumber: 1,
				StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayMonday,
			}
			book := func(id string, period string, class string, day domain.DayOfWeek) {
				repo.slots[id] = &domain.TimetableSlot{
					ID: id, SchoolID: schoolID, ClassID: class, PeriodID: period, DayOfWeek: day,
				}
			}
			book("s1", "p1", "c1", domain.DayWednesday)
			book("s2", "p1", "c2", domain.DayMonday)
			book("s3", "p1", "c3", domain.DayTuesday)
			book("s4", "p1", "c4", domain.DayWednesday)
			book("other-period", "p2", "c5", domain.DayThursday)

			if _, err := svc.UpdatePeriod(context.Background(), schoolID, "actor-1", "p1", tt.dto); err != nil {
				t.Fatalf("UpdatePeriod() failed: %v", err)
			}
			if !slices.Equal(repo.lockedKeys, tt.want) {
				t.Errorf("locked %v, want %v", repo.lockedKeys, tt.want)
			}
		})
	}
}

// A teacher's slots on a date are those of the current academic year whose term, if any, covers the
// date: a past-year slot and an out-of-term slot on the same weekday are not listed.
func TestGetTeacherScheduleOnListsOnlySlotsHeldThatDay(t *testing.T) {
	const school, teacher = "school-a", "stf-1"
	day := func(s string) time.Time {
		d, err := time.Parse("2006-01-02", s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	build := func(withCurrentYear bool, withTerms bool) *mockAcademicRepository {
		repo := newMockAcademicRepository()
		repo.years["y-old"] = &domain.AcademicYear{ID: "y-old", SchoolID: school, StartDate: day("2025-09-01"), EndDate: day("2026-08-31")}
		repo.years["y-now"] = &domain.AcademicYear{ID: "y-now", SchoolID: school, IsCurrent: withCurrentYear, StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}
		// Another school's current year and term must not count.
		repo.years["y-b"] = &domain.AcademicYear{ID: "y-b", SchoolID: "school-b", IsCurrent: true, StartDate: day("2026-09-01"), EndDate: day("2027-08-31")}
		if withTerms {
			repo.terms["t1"] = &domain.AcademicTerm{ID: "t1", SchoolID: school, AcademicYearID: "y-now", StartDate: day("2026-09-01"), EndDate: day("2026-12-20")}
			repo.terms["t2"] = &domain.AcademicTerm{ID: "t2", SchoolID: school, AcademicYearID: "y-now", StartDate: day("2027-01-05"), EndDate: day("2027-06-30")}
		}
		for _, s := range []*domain.TimetableSlot{
			{ID: "now-noterm", AcademicYearID: "y-now"},
			{ID: "now-t1", AcademicYearID: "y-now", AcademicTermID: "t1"},
			{ID: "now-t2", AcademicYearID: "y-now", AcademicTermID: "t2"},
			{ID: "old-year", AcademicYearID: "y-old"},
			{ID: "now-other-day", AcademicYearID: "y-now", DayOfWeek: domain.DayFriday},
		} {
			s.SchoolID, s.TeacherID, s.PeriodID = school, teacher, "p1"
			if s.DayOfWeek == "" {
				s.DayOfWeek = domain.DayTuesday
			}
			repo.slots[s.ID] = s
		}
		return repo
	}
	tests := []struct {
		name        string
		currentYear bool
		terms       bool
		date        string
		want        []string
	}{
		{name: "a Term 1 Tuesday: current-year slots with no term or Term 1", currentYear: true, terms: true, date: "2026-12-15", want: []string{"now-noterm", "now-t1"}},
		{name: "a Term 2 Tuesday: Term 2 only", currentYear: true, terms: true, date: "2027-01-05", want: []string{"now-noterm", "now-t2"}},
		{name: "a Tuesday between terms: none", currentYear: true, terms: true, date: "2026-12-22", want: nil},
		{name: "a year with no terms, inside its dates: slots with no term", currentYear: true, terms: false, date: "2026-12-15", want: []string{"now-noterm"}},
		{name: "a year with no terms, outside its dates: none", currentYear: true, terms: false, date: "2027-09-07", want: nil},
		{name: "no current year: none", currentYear: false, terms: true, date: "2026-12-15", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newAcademicServiceForTest(build(tt.currentYear, tt.terms))
			got, err := svc.GetTeacherScheduleOn(context.Background(), school, teacher, day(tt.date))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, s := range got.Slots {
				ids = append(ids, s.ID)
			}
			slices.Sort(ids)
			if !slices.Equal(ids, tt.want) || got.TotalPeriods != len(tt.want) || got.Slots == nil {
				t.Errorf("slots = %v (total %d), want %v", ids, got.TotalPeriods, tt.want)
			}
		})
	}
}

// A period edit publishes academic.period.updated.v1 only when a stored value changes; a resent period
// writes nothing and publishes nothing.
func TestUpdatePeriod_PublishesOnlyWhenAValueChanges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		dto  service.UpdatePeriodDTO
		want int
	}{
		{"empty edit", service.UpdatePeriodDTO{}, 0},
		{"resent as stored", service.UpdatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45"}, 0},
		{"renamed", service.UpdatePeriodDTO{Name: "First period"}, 1},
		{"moved later", service.UpdatePeriodDTO{StartTime: "08:10", EndTime: "08:55"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			events := &mockOutboxAppender{}
			svc := service.NewAcademicService(repo, &mockTxRunner{repo: repo}, events, service.WithStaffDirectory(&mockStaffDirectory{}))
			period, err := svc.CreatePeriod(context.Background(), "s", "actor-1", service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45"})
			if err != nil {
				t.Fatal(err)
			}
			events.appended = nil
			saved, err := svc.UpdatePeriod(context.Background(), "s", "actor-1", period.ID, tt.dto)
			if err != nil {
				t.Fatal(err)
			}
			if n := len(events.events()); n != tt.want {
				t.Errorf("%d events, want %d", n, tt.want)
			}
			if saved == nil || saved.ID != period.ID {
				t.Errorf("answer = %+v, want the period", saved)
			}
		})
	}
}

// A period may not share time with another period of the school on a day both are on; the refusal
// names the other period. Only a change of time or day is checked, under the periods lock.
func TestPeriodWrites_RefuseOverlappingPeriods(t *testing.T) {
	t.Parallel()
	const schoolID = "school-overlap"
	seed := func(repo *mockAcademicRepository) {
		repo.periods["p1"] = &domain.TimetablePeriod{
			ID: "p1", SchoolID: schoolID, Name: "Period 1", PeriodNumber: 1,
			StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll,
		}
		repo.periods["p2"] = &domain.TimetablePeriod{
			ID: "p2", SchoolID: schoolID, Name: "Period 2", PeriodNumber: 2,
			StartTime: "09:00", EndTime: "09:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayMonday,
		}
		// Another school's period at the same time never blocks this school.
		repo.periods["other"] = &domain.TimetablePeriod{
			ID: "other", SchoolID: "school-other", Name: "Other", PeriodNumber: 3,
			StartTime: "10:00", EndTime: "10:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll,
		}
	}
	tests := []struct {
		name    string
		write   func(svc *service.AcademicService) error
		wantErr string
	}{
		{
			name: "create crossing an ALL period is refused",
			write: func(svc *service.AcademicService) error {
				_, err := svc.CreatePeriod(context.Background(), schoolID, "actor-1", service.CreatePeriodDTO{
					Name: "New", PeriodNumber: 5, StartTime: "08:30", EndTime: "09:10", DayOfWeek: domain.DayFriday,
				})
				return err
			},
			wantErr: "period times overlap another period: Period 1",
		},
		{
			name: "create on another day than a day period is allowed",
			write: func(svc *service.AcademicService) error {
				_, err := svc.CreatePeriod(context.Background(), schoolID, "actor-1", service.CreatePeriodDTO{
					Name: "New", PeriodNumber: 5, StartTime: "09:10", EndTime: "09:40", DayOfWeek: domain.DayTuesday,
				})
				return err
			},
		},
		{
			name: "create back to back is allowed",
			write: func(svc *service.AcademicService) error {
				_, err := svc.CreatePeriod(context.Background(), schoolID, "actor-1", service.CreatePeriodDTO{
					Name: "New", PeriodNumber: 5, StartTime: "08:50", EndTime: "09:00",
				})
				return err
			},
		},
		{
			name: "create at another school's time is allowed",
			write: func(svc *service.AcademicService) error {
				_, err := svc.CreatePeriod(context.Background(), schoolID, "actor-1", service.CreatePeriodDTO{
					Name: "New", PeriodNumber: 5, StartTime: "10:00", EndTime: "10:50",
				})
				return err
			},
		},
		{
			name: "edit moving onto another period is refused",
			write: func(svc *service.AcademicService) error {
				_, err := svc.UpdatePeriod(context.Background(), schoolID, "actor-1", "p2", service.UpdatePeriodDTO{StartTime: "08:40"})
				return err
			},
			wantErr: "period times overlap another period: Period 1",
		},
		{
			name: "edit within its own old times is allowed",
			write: func(svc *service.AcademicService) error {
				_, err := svc.UpdatePeriod(context.Background(), schoolID, "actor-1", "p2", service.UpdatePeriodDTO{EndTime: "09:40"})
				return err
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			seed(repo)
			err := tt.write(newAcademicServiceForTest(repo))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("write failed: %v", err)
				}
				return
			}
			if !errors.Is(err, domain.ErrPeriodOverlap) {
				t.Fatalf("err = %v, want ErrPeriodOverlap", err)
			}
			if msg, ok := apperr.Message(err); !ok || msg != tt.wantErr {
				t.Errorf("message = %q, want %q", msg, tt.wantErr)
			}
			if !slices.Contains(repo.lockedKeys, domain.TimetablePeriodsKey) {
				t.Errorf("locked %v, want the periods key", repo.lockedKeys)
			}
		})
	}
}

// A period write that cannot list the period's lessons fails with the cause wrapped and changes nothing.
func TestPeriodWrites_FailWhenTheLessonsCannotBeListed(t *testing.T) {
	t.Parallel()
	const schoolID = "school-list-err"
	cause := errors.New("db down")
	tests := []struct {
		name  string
		write func(svc *service.AcademicService) error
	}{
		{name: "delete", write: func(svc *service.AcademicService) error {
			return svc.DeletePeriod(context.Background(), schoolID, "actor-1", "p1")
		}},
		{name: "time change", write: func(svc *service.AcademicService) error {
			_, err := svc.UpdatePeriod(context.Background(), schoolID, "actor-1", "p1", service.UpdatePeriodDTO{StartTime: "08:10"})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			repo.periods["p1"] = &domain.TimetablePeriod{
				ID: "p1", SchoolID: schoolID, Name: "P1", PeriodNumber: 1,
				StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayMonday,
			}
			repo.listSlotsErr = cause
			if err := tt.write(newAcademicServiceForTest(repo)); !errors.Is(err, cause) {
				t.Fatalf("err = %v, want the list error wrapped", err)
			}
			if p := repo.periods["p1"]; p == nil || p.StartTime != "08:00" {
				t.Errorf("period after the failed write = %+v, want it unchanged", p)
			}
		})
	}
}

// A period with booked lessons is not deleted: the refusal counts them and the period stays. The
// delete holds the periods lock and then every day lock, so no booking starts meanwhile.
func TestDeletePeriod_RefusesAPeriodWithLessons(t *testing.T) {
	t.Parallel()
	const schoolID = "school-delete"
	tests := []struct {
		name    string
		lessons int
		wantErr string
	}{
		{name: "no lessons deletes"},
		{name: "one lesson is refused", lessons: 1, wantErr: "period has lessons in the timetable: 1 lesson"},
		{name: "three lessons are refused", lessons: 3, wantErr: "period has lessons in the timetable: 3 lessons"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMockAcademicRepository()
			repo.periods["p1"] = &domain.TimetablePeriod{
				ID: "p1", SchoolID: schoolID, Name: "Period 1", PeriodNumber: 1,
				StartTime: "08:00", EndTime: "08:50", Type: domain.PeriodTypeLesson, DayOfWeek: domain.DayAll,
			}
			for i := range tt.lessons {
				id := "s" + strconv.Itoa(i)
				repo.slots[id] = &domain.TimetableSlot{ID: id, SchoolID: schoolID, PeriodID: "p1", ClassID: id, DayOfWeek: domain.DayMonday}
			}
			// Another school's lesson in a period with the same ID never counts.
			repo.slots["other"] = &domain.TimetableSlot{ID: "other", SchoolID: "school-other", PeriodID: "p1", DayOfWeek: domain.DayMonday}

			err := newAcademicServiceForTest(repo).DeletePeriod(context.Background(), schoolID, "actor-1", "p1")
			_, stays := repo.periods["p1"]
			if tt.wantErr == "" {
				if err != nil || stays {
					t.Fatalf("DeletePeriod() = %v, period kept %v; want deleted", err, stays)
				}
			} else {
				if !errors.Is(err, domain.ErrPeriodInUse) {
					t.Fatalf("err = %v, want ErrPeriodInUse", err)
				}
				if msg, _ := apperr.Message(err); msg != tt.wantErr {
					t.Errorf("message = %q, want %q", msg, tt.wantErr)
				}
				if !stays {
					t.Error("refused period was deleted")
				}
			}
			want := []string{
				"timetable:periods", "timetable:FRIDAY", "timetable:MONDAY", "timetable:SATURDAY",
				"timetable:SUNDAY", "timetable:THURSDAY", "timetable:TUESDAY", "timetable:WEDNESDAY",
			}
			if !slices.Equal(repo.lockedKeys, want) {
				t.Errorf("locked %v, want %v", repo.lockedKeys, want)
			}
		})
	}
}
