package academic_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
	"github.com/ratanachh/skool-management/internal/academic/service"
	"github.com/ratanachh/skool-management/pkg/config"
)

const eventsTestSchoolID = "tenant-greenwood-uuid-001"

// TestAcademicService_EventsAppendedForEveryWiredAction is a table-driven check that each of
// academic-service's mutating methods appends exactly the expected outbox event, exercising the
// service through its public API, mirroring internal/member/events_test.go.
func TestAcademicService_EventsAppendedForEveryWiredAction(t *testing.T) {
	newSvc := func() (*service.AcademicService, *mockOutboxAppender) {
		repo := newMockAcademicRepository()
		outboxMock := &mockOutboxAppender{}
		svc := service.NewAcademicService(&config.Config{}, repo, &mockTxRunner{repo: repo}, outboxMock)
		return svc, outboxMock
	}

	t.Run("CreateAcademicYear (not current) emits academic.academic_year.created.v1 only", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, err := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, service.CreateAcademicYearDTO{
			Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0),
		})
		if err != nil {
			t.Fatalf("CreateAcademicYear() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicYearCreated, func(payload domain.AcademicYearChangedPayload) {
			if payload.AcademicYearID != year.ID || payload.IsCurrent {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateAcademicYear (current) emits exactly one created event capturing is_current", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, err := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, service.CreateAcademicYearDTO{
			Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0), IsCurrent: true,
		})
		if err != nil {
			t.Fatalf("CreateAcademicYear() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicYearCreated, func(payload domain.AcademicYearChangedPayload) {
			if payload.AcademicYearID != year.ID || !payload.IsCurrent {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("SetActiveAcademicYear emits academic.academic_year.activated.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, service.CreateAcademicYearDTO{
			Name: "2027-2028", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0),
		})
		outboxMock.appended = nil
		if err := svc.SetActiveAcademicYear(context.Background(), eventsTestSchoolID, year.ID); err != nil {
			t.Fatalf("SetActiveAcademicYear() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicYearActivated, func(payload domain.AcademicYearChangedPayload) {
			if payload.AcademicYearID != year.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateAcademicTerm emits academic.academic_term.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, service.CreateAcademicYearDTO{
			Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0),
		})
		outboxMock.appended = nil
		term, err := svc.CreateAcademicTerm(context.Background(), eventsTestSchoolID, service.CreateTermDTO{
			AcademicYearID: year.ID, Name: "Term 1", StartDate: time.Now(), EndDate: time.Now().AddDate(0, 4, 0),
		})
		if err != nil {
			t.Fatalf("CreateAcademicTerm() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventAcademicTermCreated, func(payload domain.AcademicTermCreatedPayload) {
			if payload.AcademicTermID != term.ID || payload.AcademicYearID != year.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateClass emits academic.class.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		class, err := svc.CreateClass(context.Background(), eventsTestSchoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		if err != nil {
			t.Fatalf("CreateClass() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventClassCreated, func(payload domain.ClassChangedPayload) {
			if payload.ClassID != class.ID || payload.Code != "G10" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateSection emits academic.section.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		outboxMock.appended = nil
		section, err := svc.CreateSection(context.Background(), eventsTestSchoolID, service.CreateSectionDTO{ClassID: class.ID, Name: "10A"})
		if err != nil {
			t.Fatalf("CreateSection() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSectionCreated, func(payload domain.SectionChangedPayload) {
			if payload.SectionID != section.ID || payload.ClassID != class.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("CreateSubject emits academic.subject.created.v1", func(t *testing.T) {
		svc, outboxMock := newSvc()
		subject, err := svc.CreateSubject(context.Background(), eventsTestSchoolID, service.CreateSubjectDTO{Code: "MATH-101", Name: "Mathematics"})
		if err != nil {
			t.Fatalf("CreateSubject() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSubjectCreated, func(payload domain.SubjectChangedPayload) {
			if payload.SubjectID != subject.ID || payload.Code != "MATH-101" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("AssignClassSubject then DeleteClassSubjectMapping emit assigned/unassigned events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		subject, _ := svc.CreateSubject(context.Background(), eventsTestSchoolID, service.CreateSubjectDTO{Code: "SCI-101", Name: "Science"})
		outboxMock.appended = nil

		mapping, err := svc.AssignClassSubject(context.Background(), eventsTestSchoolID, service.AssignClassSubjectDTO{ClassID: class.ID, SubjectID: subject.ID})
		if err != nil {
			t.Fatalf("AssignClassSubject() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventClassSubjectAssigned, func(payload domain.ClassSubjectMappingPayload) {
			if payload.MappingID != mapping.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteClassSubjectMapping(context.Background(), eventsTestSchoolID, mapping.ID); err != nil {
			t.Fatalf("DeleteClassSubjectMapping() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventClassSubjectUnassigned, func(payload domain.ClassSubjectMappingPayload) {
			if payload.MappingID != mapping.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("Period lifecycle emits created/updated/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		period, err := svc.CreatePeriod(context.Background(), eventsTestSchoolID, service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45"})
		if err != nil {
			t.Fatalf("CreatePeriod() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPeriodCreated, func(payload domain.PeriodChangedPayload) {
			if payload.PeriodID != period.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if _, err := svc.UpdatePeriod(context.Background(), eventsTestSchoolID, period.ID, service.UpdatePeriodDTO{Name: "Period 1 (renamed)"}); err != nil {
			t.Fatalf("UpdatePeriod() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPeriodUpdated, func(payload domain.PeriodChangedPayload) {
			if payload.PeriodID != period.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeletePeriod(context.Background(), eventsTestSchoolID, period.ID); err != nil {
			t.Fatalf("DeletePeriod() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventPeriodDeleted, func(payload domain.PeriodChangedPayload) {
			if payload.PeriodID != period.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("AssignSlot then DeleteSlot emit assigned/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, service.CreateAcademicYearDTO{Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0)})
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		subject, _ := svc.CreateSubject(context.Background(), eventsTestSchoolID, service.CreateSubjectDTO{Code: "ENG-101", Name: "English"})
		period, _ := svc.CreatePeriod(context.Background(), eventsTestSchoolID, service.CreatePeriodDTO{Name: "Period 1", PeriodNumber: 1, StartTime: "08:00", EndTime: "08:45"})
		outboxMock.appended = nil

		slot, err := svc.AssignSlot(context.Background(), eventsTestSchoolID, service.AssignSlotDTO{
			AcademicYearID: year.ID, ClassID: class.ID, SubjectID: subject.ID, PeriodID: period.ID, DayOfWeek: domain.DayMonday,
		})
		if err != nil {
			t.Fatalf("AssignSlot() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSlotAssigned, func(payload domain.SlotChangedPayload) {
			if payload.SlotID != slot.ID || payload.ClassID != class.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteSlot(context.Background(), eventsTestSchoolID, slot.ID); err != nil {
			t.Fatalf("DeleteSlot() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventSlotDeleted, func(payload domain.SlotChangedPayload) {
			if payload.SlotID != slot.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("Lesson plan lifecycle emits created/updated/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		year, _ := svc.CreateAcademicYear(context.Background(), eventsTestSchoolID, service.CreateAcademicYearDTO{Name: "2026-2027", StartDate: time.Now(), EndDate: time.Now().AddDate(1, 0, 0)})
		class, _ := svc.CreateClass(context.Background(), eventsTestSchoolID, service.CreateClassDTO{Name: "Grade 10", Code: "G10"})
		subject, _ := svc.CreateSubject(context.Background(), eventsTestSchoolID, service.CreateSubjectDTO{Code: "HIS-101", Name: "History"})
		outboxMock.appended = nil

		plan, err := svc.CreateLessonPlan(context.Background(), eventsTestSchoolID, service.CreateLessonPlanDTO{
			TeacherID: "staff-1", AcademicYearID: year.ID, ClassID: class.ID, SubjectID: subject.ID, Title: "Intro",
		})
		if err != nil {
			t.Fatalf("CreateLessonPlan() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventLessonPlanCreated, func(payload domain.LessonPlanChangedPayload) {
			if payload.LessonPlanID != plan.ID || payload.TeacherID != "staff-1" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if _, err := svc.UpdateLessonPlan(context.Background(), eventsTestSchoolID, plan.ID, service.UpdateLessonPlanDTO{Title: "Intro (revised)"}); err != nil {
			t.Fatalf("UpdateLessonPlan() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventLessonPlanUpdated, func(payload domain.LessonPlanChangedPayload) {
			if payload.LessonPlanID != plan.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteLessonPlan(context.Background(), eventsTestSchoolID, plan.ID); err != nil {
			t.Fatalf("DeleteLessonPlan() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventLessonPlanDeleted, func(payload domain.LessonPlanChangedPayload) {
			if payload.LessonPlanID != plan.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})

	t.Run("Study material lifecycle emits created/updated/deleted events", func(t *testing.T) {
		svc, outboxMock := newSvc()
		material, err := svc.CreateStudyMaterial(context.Background(), eventsTestSchoolID, service.CreateStudyMaterialDTO{
			TeacherID: "staff-2", SubjectID: "sub-1", Title: "Chapter 1 Notes", FileURL: "https://example.com/f.pdf",
		})
		if err != nil {
			t.Fatalf("CreateStudyMaterial() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudyMaterialCreated, func(payload domain.StudyMaterialChangedPayload) {
			if payload.StudyMaterialID != material.ID || payload.Title != "Chapter 1 Notes" {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if _, err := svc.UpdateStudyMaterial(context.Background(), eventsTestSchoolID, material.ID, service.UpdateStudyMaterialDTO{Title: "Chapter 1 Notes (v2)"}); err != nil {
			t.Fatalf("UpdateStudyMaterial() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudyMaterialUpdated, func(payload domain.StudyMaterialChangedPayload) {
			if payload.StudyMaterialID != material.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})

		outboxMock.appended = nil
		if err := svc.DeleteStudyMaterial(context.Background(), eventsTestSchoolID, material.ID); err != nil {
			t.Fatalf("DeleteStudyMaterial() failed: %v", err)
		}
		assertSingleEvent(t, outboxMock, domain.EventStudyMaterialDeleted, func(payload domain.StudyMaterialChangedPayload) {
			if payload.StudyMaterialID != material.ID {
				t.Errorf("unexpected payload: %+v", payload)
			}
		})
	})
}

// assertSingleEvent fails the test unless exactly one event of wantType was appended, then
// unmarshals its payload into a fresh T and hands it to check for field-level assertions.
func assertSingleEvent[T any](t *testing.T, outboxMock *mockOutboxAppender, wantType string, check func(T)) {
	t.Helper()
	events := outboxMock.events()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 appended event, got %d: %+v", len(events), events)
	}
	if events[0].Type != wantType {
		t.Fatalf("event Type = %q, want %q", events[0].Type, wantType)
	}
	var payload T
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatalf("failed to unmarshal payload: %v", err)
	}
	check(payload)
}
