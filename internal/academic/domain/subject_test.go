package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func TestSubjectValidate(t *testing.T) {
	t.Parallel()
	valid := func() domain.Subject {
		return domain.Subject{Code: "MATH", Name: "Mathematics", CreditHours: 1, WeeklyPeriods: 5, PassMarks: 50, MaxMarks: 100}
	}
	tests := []struct {
		name    string
		edit    func(s *domain.Subject)
		wantErr error
	}{
		{name: "a complete subject is valid", edit: func(*domain.Subject) {}},
		{name: "pass marks equal to max marks are valid", edit: func(s *domain.Subject) { s.PassMarks = 100 }},
		{name: "zero pass marks are valid", edit: func(s *domain.Subject) { s.PassMarks = 0 }},
		{name: "a blank code is refused", edit: func(s *domain.Subject) { s.Code = " " }, wantErr: domain.ErrInvalidSubjectCode},
		{name: "an empty name is refused", edit: func(s *domain.Subject) { s.Name = "" }, wantErr: domain.ErrInvalidSubjectCode},
		{name: "negative pass marks are refused", edit: func(s *domain.Subject) { s.PassMarks = -0.5 }, wantErr: domain.ErrInvalidMarksThreshold},
		{name: "max marks below pass marks are refused", edit: func(s *domain.Subject) { s.MaxMarks = 49.9 }, wantErr: domain.ErrInvalidMarksThreshold},
		{name: "zero credit hours are refused", edit: func(s *domain.Subject) { s.CreditHours = 0 }, wantErr: domain.ErrInvalidCreditHours},
		{name: "zero weekly periods are refused", edit: func(s *domain.Subject) { s.WeeklyPeriods = 0 }, wantErr: domain.ErrInvalidCreditHours},
		{name: "negative credit hours are refused", edit: func(s *domain.Subject) { s.CreditHours = -1 }, wantErr: domain.ErrInvalidCreditHours},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := valid()
			tt.edit(&s)
			assertValidation(t, s.Validate(), tt.wantErr, "")
		})
	}
}
