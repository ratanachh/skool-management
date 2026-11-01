package apperr_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/ratanachh/skool-management/pkg/apperr"
)

func TestMessage(t *testing.T) {
	t.Parallel()

	sentinel := apperr.New("class not found")
	raw := errors.New(`ERROR: relation "classes" does not exist (SQLSTATE 42P01)`)

	tests := []struct {
		name    string
		err     error
		want    string
		wantOK  bool
		matches error
	}{
		{name: "a sentinel", err: sentinel, want: "class not found", wantOK: true, matches: sentinel},
		{name: "a formatted error", err: apperr.Newf("invalid role: %s", "WIZARD"), want: "invalid role: WIZARD", wantOK: true},
		{name: "a raw error", err: raw},
		{name: "a wrapped raw error", err: fmt.Errorf("failed to load: %w", raw)},
		{name: "nil", err: nil},
		{name: "wrapping adds nothing to the message", err: fmt.Errorf("failed to load: %w", sentinel), want: "class not found", wantOK: true, matches: sentinel},
		{name: "a raw error beside a sentinel stays hidden", err: fmt.Errorf("%w: %w", sentinel, raw), want: "class not found", wantOK: true, matches: raw},
		{name: "detail is added and still matches", err: apperr.WithDetail(sentinel, "Room 4 is taken"), want: "class not found: Room 4 is taken", wantOK: true, matches: sentinel},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := apperr.Message(tt.err)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Message() = %q, %v, want %q, %v", got, ok, tt.want, tt.wantOK)
			}
			if tt.matches != nil && !errors.Is(tt.err, tt.matches) {
				t.Errorf("errors.Is(%v, %v) = false", tt.err, tt.matches)
			}
		})
	}
}
