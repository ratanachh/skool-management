package domain_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
)

type final struct{}

func (final) Error() string   { return "rejected" }
func (final) Transient() bool { return false }

func TestIsTransient(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain error", errors.New("broken"), false},
		{"marked", domain.Transient(errors.New("refused")), true},
		{"marked, then wrapped", fmt.Errorf("step: %w", domain.Transient(errors.New("refused"))), true},
		{"an error that says it is final", fmt.Errorf("step: %w", final{}), false},
	}
	for _, tt := range tests {
		if got := domain.IsTransient(tt.err); got != tt.want {
			t.Errorf("%s: IsTransient = %v, want %v", tt.name, got, tt.want)
		}
	}
	if domain.Transient(nil) != nil {
		t.Error("Transient(nil) is not nil")
	}
	cause := errors.New("refused")
	if err := domain.Transient(cause); !errors.Is(err, cause) || err.Error() != "refused" {
		t.Errorf("Transient hides its cause: %v", err)
	}
}
