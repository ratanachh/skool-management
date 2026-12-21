package handler

import (
	"errors"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/assessment/domain"
	"github.com/ratanachh/skool-management/internal/assessment/service"
	"github.com/ratanachh/skool-management/pkg/middleware"
)

// callerOf returns the verified identity of the request, from the token only. Handlers pass it to
// the service, whose teacher-scope resolver decides what the caller may act on (ADR-004 §2); no
// handler checks scope itself.
func callerOf(c *fiber.Ctx) service.Caller {
	return service.Caller{
		SchoolID: middleware.TenantID(c),
		UserID:   middleware.UserID(c),
		Role:     middleware.UserRole(c),
	}
}

// statusFor maps the errors of a staff request to their HTTP status (api contract, staff errors): 503 when
// the teacher's scope could not be resolved or the timetable cannot decide a period (FU-I2-17, FU-I2-24), 403 when it does not cover the request, 404 when the
// record is missing, of another school or not visible to the teacher, 400 for a pupil outside the
// class and other request errors named here, otherwise fallback.
func statusFor(err error, fallback int) int {
	switch {
	case errors.Is(err, domain.ErrScopeUnavailable), service.IsPeriodUndecided(err),
		errors.Is(err, domain.ErrAcademicYearUnavailable), errors.Is(err, domain.ErrSubjectUnavailable),
		errors.Is(err, domain.ErrTermUnavailable):
		return fiber.StatusServiceUnavailable
	case errors.Is(err, domain.ErrOutOfScope):
		return fiber.StatusForbidden
	case errors.Is(err, domain.ErrSubmissionChanged),
		errors.Is(err, domain.ErrExamAlreadyPublished),
		errors.Is(err, domain.ErrExamPublished),
		errors.Is(err, domain.ErrExamScheduleHasMarks):
		return fiber.StatusConflict
	case errors.Is(err, domain.ErrAssignmentNotFound),
		errors.Is(err, domain.ErrSubmissionNotFound),
		errors.Is(err, domain.ErrPeriodNotFound),
		errors.Is(err, domain.ErrExamNotFound),
		errors.Is(err, domain.ErrExamScheduleNotFound),
		errors.Is(err, domain.ErrClassNotFound),
		errors.Is(err, domain.ErrStudentNotFound),
		errors.Is(err, domain.ErrNoMarksForStudent):
		return fiber.StatusNotFound
	case errors.Is(err, domain.ErrStudentNotInClass),
		errors.Is(err, domain.ErrPeriodSubjectRequired),
		errors.Is(err, domain.ErrPeriodIDRequired),
		errors.Is(err, domain.ErrDailyWithPeriod),
		errors.Is(err, domain.ErrMarksOutOfRange),
		errors.Is(err, domain.ErrExamNoSchedules),
		errors.Is(err, domain.ErrSectionRequired),
		errors.Is(err, domain.ErrInvalidClassOrSection),
		errors.Is(err, domain.ErrInvalidAttendanceDate),
		errors.Is(err, domain.ErrInvalidAttendanceMode),
		errors.Is(err, domain.ErrAttendanceFutureDate),
		errors.Is(err, domain.ErrAttendanceTooOld),
		errors.Is(err, domain.ErrAttendanceOutsideYear),
		errors.Is(err, domain.ErrNoCurrentAcademicYear),
		errors.Is(err, domain.ErrSubjectArchived),
		errors.Is(err, domain.ErrSubjectUnknown),
		errors.Is(err, domain.ErrSubjectRequired),
		errors.Is(err, domain.ErrExamOutsideTerm),
		errors.Is(err, domain.ErrExamTermUnknown),
		errors.Is(err, domain.ErrInvalidExamDate):
		return fiber.StatusBadRequest
	default:
		return fallback
	}
}
