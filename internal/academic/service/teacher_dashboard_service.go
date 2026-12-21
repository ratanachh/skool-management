package service

import (
	"context"
	"fmt"
	"time"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

// -------------------------------------------------------------
// Teacher Academic Dashboard Aggregator
// -------------------------------------------------------------

func (s *AcademicService) GetTeacherDashboard(ctx context.Context, schoolID string, teacherID string, targetDate time.Time) (*domain.TeacherDashboard, error) {
	if targetDate.IsZero() {
		targetDate = time.Now()
	}

	// 1. Calculate DayOfWeek
	weekday := targetDate.Weekday()
	var day domain.DayOfWeek
	switch weekday {
	case time.Monday:
		day = domain.DayMonday
	case time.Tuesday:
		day = domain.DayTuesday
	case time.Wednesday:
		day = domain.DayWednesday
	case time.Thursday:
		day = domain.DayThursday
	case time.Friday:
		day = domain.DayFriday
	case time.Saturday:
		day = domain.DaySaturday
	default:
		day = domain.DayMonday
	}

	// 2. Fetch all periods and slots for this teacher
	allPeriods, err := s.repo.ListPeriods(ctx, schoolID, "")
	if err != nil {
		return nil, fmt.Errorf("failed fetching periods: %w", err)
	}

	slots, err := s.repo.ListSlots(ctx, schoolID, "", "", teacherID, string(day))
	if err != nil {
		return nil, fmt.Errorf("failed fetching teacher slots: %w", err)
	}

	periodMap := make(map[string]*domain.TimetablePeriod)
	for _, p := range allPeriods {
		periodMap[p.ID] = p
	}

	var todayPeriods []domain.TeacherScheduleSlot
	var currentPeriod, nextPeriod *domain.TeacherScheduleSlot

	currentTimeStr := targetDate.Format("15:04")

	for _, slot := range slots {
		p, exists := periodMap[slot.PeriodID]
		pName := slot.PeriodName
		pNum := slot.PeriodNumber
		startTime := slot.StartTime
		endTime := slot.EndTime

		if exists {
			pName = p.Name
			pNum = p.PeriodNumber
			startTime = p.StartTime
			endTime = p.EndTime
		}

		schedSlot := domain.TeacherScheduleSlot{
			SlotID:        slot.ID,
			DayOfWeek:     slot.DayOfWeek,
			PeriodID:      slot.PeriodID,
			PeriodName:    pName,
			PeriodNumber:  pNum,
			StartTime:     startTime,
			EndTime:       endTime,
			ClassID:       slot.ClassID,
			ClassName:     slot.ClassName,
			SectionID:     slot.SectionID,
			SectionName:   slot.SectionName,
			SubjectID:     slot.SubjectID,
			SubjectCode:   slot.SubjectCode,
			SubjectName:   slot.SubjectName,
			SubjectNameKm: slot.SubjectNameKm,
			RoomNumber:    slot.RoomNumber,
		}
		todayPeriods = append(todayPeriods, schedSlot)

		// Check if current period
		if startTime <= currentTimeStr && currentTimeStr <= endTime && currentPeriod == nil {
			cur := schedSlot
			currentPeriod = &cur
		} else if startTime > currentTimeStr && nextPeriod == nil {
			nxt := schedSlot
			nextPeriod = &nxt
		}
	}

	// 3. Fetch Lesson Plans for this teacher and calculate syllabus progress
	plans, err := s.repo.ListLessonPlans(ctx, schoolID, teacherID, "", "", "")
	if err != nil {
		plans = []*domain.LessonPlan{}
	}

	type subjProgressAccumulator struct {
		SubjectName   string
		SubjectNameKm string
		ClassName     string
		ClassID       string
		Total         int
		Completed     int
		TotalPct      int
	}
	progressMap := make(map[string]*subjProgressAccumulator)

	for _, lp := range plans {
		key := lp.SubjectID + ":" + lp.ClassID
		acc, ok := progressMap[key]
		if !ok {
			acc = &subjProgressAccumulator{
				SubjectName:   lp.SubjectName,
				SubjectNameKm: lp.SubjectNameKm,
				ClassID:       lp.ClassID,
				ClassName:     lp.ClassName,
			}
			progressMap[key] = acc
		}
		acc.Total++
		acc.TotalPct += lp.CompletionPercentage
		if lp.Status == domain.LessonPlanStatusCompleted || lp.CompletionPercentage >= 100 {
			acc.Completed++
		}
	}

	var syllabusProgress []domain.SyllabusSubjectProgress
	for subjIDClassID, acc := range progressMap {
		var subjID string
		for i, c := range subjIDClassID {
			if c == ':' {
				subjID = subjIDClassID[:i]
				break
			}
		}
		avgPct := 0.0
		if acc.Total > 0 {
			avgPct = float64(acc.TotalPct) / float64(acc.Total)
		}
		syllabusProgress = append(syllabusProgress, domain.SyllabusSubjectProgress{
			SubjectID:            subjID,
			SubjectName:          acc.SubjectName,
			SubjectNameKm:        acc.SubjectNameKm,
			ClassID:              acc.ClassID,
			ClassName:            acc.ClassName,
			TotalLessonPlans:     acc.Total,
			CompletedLessonPlans: acc.Completed,
			CompletionPercentage: avgPct,
		})
	}

	// 4. Fetch study materials published by this teacher
	materials, err := s.repo.ListStudyMaterials(ctx, schoolID, teacherID, "", "", "")
	if err != nil {
		materials = []*domain.StudyMaterial{}
	}

	return &domain.TeacherDashboard{
		TeacherID:            teacherID,
		TeacherName:          "",
		Date:                 targetDate.Format("2006-01-02"),
		DayOfWeek:            day,
		TodayPeriods:         todayPeriods,
		CurrentPeriod:        currentPeriod,
		NextPeriod:           nextPeriod,
		TotalTodayClasses:    len(todayPeriods),
		TotalLessonPlans:     len(plans),
		TotalStudyMaterials:  len(materials),
		SyllabusProgress:     syllabusProgress,
		PendingUngradedCount: 0,
	}, nil
}
