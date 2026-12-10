package domain_test

import (
	"testing"

	"github.com/ratanachh/skool-management/internal/academic/domain"
)

func TestGradeClassValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		class   domain.GradeClass
		wantErr error
	}{
		{name: "a name and a code are valid", class: domain.GradeClass{Name: "Grade 10", Code: "G10"}},
		{name: "an empty name is refused", class: domain.GradeClass{Code: "G10"}, wantErr: domain.ErrInvalidClassCode},
		{name: "a blank code is refused", class: domain.GradeClass{Name: "Grade 10", Code: "  "}, wantErr: domain.ErrInvalidClassCode},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertValidation(t, tt.class.Validate(), tt.wantErr, "")
		})
	}
}

func TestSectionValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		section domain.Section
		wantErr error
		wantMsg string
	}{
		{name: "a capacity of one is valid", section: domain.Section{Name: "A", ClassID: "c1", Capacity: 1}},
		{name: "a blank name is refused", section: domain.Section{Name: " ", ClassID: "c1", Capacity: 30}, wantErr: domain.ErrInvalidSectionName},
		{name: "a missing class is refused", section: domain.Section{Name: "A", Capacity: 30}, wantMsg: "class ID is required"},
		{name: "a zero capacity is refused", section: domain.Section{Name: "A", ClassID: "c1"}, wantErr: domain.ErrInvalidCapacity},
		{name: "a negative capacity is refused", section: domain.Section{Name: "A", ClassID: "c1", Capacity: -1}, wantErr: domain.ErrInvalidCapacity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertValidation(t, tt.section.Validate(), tt.wantErr, tt.wantMsg)
		})
	}
}
