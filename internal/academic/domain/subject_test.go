package domain_test

import (
	"strings"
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

func TestSubjectValidate_LengthsMatchTheColumns(t *testing.T) {
	t.Parallel()
	subject := func(code string, name string) domain.Subject {
		return domain.Subject{Code: code, Name: name, CreditHours: 1, WeeklyPeriods: 1, MaxMarks: 100}
	}
	for _, tt := range []struct {
		name    string
		subject domain.Subject
		wantMsg string
	}{
		{"a 50-character code and 100-character name are valid", subject(strings.Repeat("c", 50), strings.Repeat("n", 100)), ""},
		{"a 51-character code is refused", subject(strings.Repeat("c", 51), "M"), "code must be at most 50"},
		{"a 101-character name is refused", subject("M", strings.Repeat("n", 101)), "name must be at most 100"},
		{"a 100-character Khmer name is valid", withNameKm(subject("M", "M"), strings.Repeat("ក", 100)), ""},
		{"a 101-character Khmer name is refused", withNameKm(subject("M", "M"), strings.Repeat("ក", 101)), "khmer name must be at most 100 characters"},
		{"no Khmer name is valid", subject("M", "M"), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertValidation(t, tt.subject.Validate(), nil, tt.wantMsg)
		})
	}
}

func withNameKm(s domain.Subject, nameKm string) domain.Subject {
	s.NameKm = nameKm
	return s
}

// A subject edit judges its code, name and Khmer name only: marks and credit hours are not part of it.
// The Khmer name counts characters, not bytes (a Khmer letter is 3 bytes).
func TestSubject_ValidateEditJudgesCodeAndNamesOnly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		subject domain.Subject
		ok      bool
	}{
		{"code and name, no marks", domain.Subject{Code: "MATH", Name: "Math"}, true},
		{"blank code", domain.Subject{Code: " ", Name: "Math"}, false},
		{"blank name", domain.Subject{Code: "MATH", Name: ""}, false},
		{"code too long", domain.Subject{Code: strings.Repeat("C", 300), Name: "Math"}, false},
		{"100-character Khmer name", domain.Subject{Code: "MATH", Name: "Math", NameKm: strings.Repeat("ក", 100)}, true},
		{"101-character Khmer name", domain.Subject{Code: "MATH", Name: "Math", NameKm: strings.Repeat("ក", 101)}, false},
	}
	for _, tt := range tests {
		if err := tt.subject.ValidateEdit(); (err == nil) != tt.ok {
			t.Errorf("%s: %v, want ok %v", tt.name, err, tt.ok)
		}
	}
}
