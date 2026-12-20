package domain_test

import (
	"errors"
	"testing"

	"github.com/ratanachh/skool-management/internal/member/domain"
)

func TestStudent_Validate(t *testing.T) {
	tests := []struct {
		name       string
		student    domain.Student
		wantErr    error
		wantStatus domain.StudentStatus
	}{
		{name: "defaults to enrolled", student: domain.Student{FirstName: "A", LastName: "B", AdmissionNumber: "ADM-1"}, wantStatus: domain.StudentStatusEnrolled},
		{name: "keeps a given status", student: domain.Student{FirstName: "A", LastName: "B", AdmissionNumber: "ADM-1", Status: domain.StudentStatusWithdrawn}, wantStatus: domain.StudentStatusWithdrawn},
		{name: "blank first name", student: domain.Student{FirstName: " ", LastName: "B", AdmissionNumber: "ADM-1"}, wantErr: domain.ErrInvalidStudentName},
		{name: "missing last name", student: domain.Student{FirstName: "A", AdmissionNumber: "ADM-1"}, wantErr: domain.ErrInvalidStudentName},
		{name: "missing admission number", student: domain.Student{FirstName: "A", LastName: "B"}, wantErr: domain.ErrInvalidStudentName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.student.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && tt.student.Status != tt.wantStatus {
				t.Errorf("status = %s, want %s", tt.student.Status, tt.wantStatus)
			}
		})
	}
}

func TestGuardian_Validate(t *testing.T) {
	tests := []struct {
		name             string
		guardian         domain.Guardian
		wantErr          error
		wantRelationship string
	}{
		{name: "defaults to legal guardian", guardian: domain.Guardian{FirstName: "A", LastName: "B"}, wantRelationship: "LEGAL_GUARDIAN"},
		{name: "keeps a given relationship", guardian: domain.Guardian{FirstName: "A", LastName: "B", Relationship: "MOTHER"}, wantRelationship: "MOTHER"},
		{name: "blank first name", guardian: domain.Guardian{FirstName: "", LastName: "B"}, wantErr: domain.ErrInvalidGuardianName},
		{name: "blank last name", guardian: domain.Guardian{FirstName: "A", LastName: "  "}, wantErr: domain.ErrInvalidGuardianName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.guardian.Validate()
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && tt.guardian.Relationship != tt.wantRelationship {
				t.Errorf("relationship = %s, want %s", tt.guardian.Relationship, tt.wantRelationship)
			}
		})
	}
}
