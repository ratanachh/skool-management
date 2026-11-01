package secretbox_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/pkg/secretbox"
)

const testKey = "secretbox-test-key-0123456789abcdef"

func newBox(t *testing.T, key string) *secretbox.Box {
	t.Helper()
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func TestNew_RejectsShortKeys(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"", "short", strings.Repeat("x", secretbox.MinKeyLength-1)} {
		if _, err := secretbox.New(key); !errors.Is(err, secretbox.ErrKeyTooShort) {
			t.Errorf("New(%q): err = %v", key, err)
		}
	}
}

func TestSealOpen(t *testing.T) {
	t.Parallel()
	box := newBox(t, testKey)

	t.Run("round trip hides the value", func(t *testing.T) {
		t.Parallel()
		sealed, err := box.Seal("s3cret-password")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(sealed, "enc:v1:") || strings.Contains(sealed, "s3cret-password") {
			t.Errorf("sealed = %q", sealed)
		}
		opened, err := box.Open(sealed)
		if err != nil || opened != "s3cret-password" {
			t.Errorf("opened = %q, err = %v", opened, err)
		}
	})
	t.Run("the same value encrypts differently each time", func(t *testing.T) {
		t.Parallel()
		first, _ := box.Seal("same")
		second, _ := box.Seal("same")
		if first == second {
			t.Error("a repeated nonce would reveal equal passwords")
		}
	})
	t.Run("empty stays empty", func(t *testing.T) {
		t.Parallel()
		sealed, err := box.Seal("")
		if err != nil || sealed != "" {
			t.Errorf("sealed = %q, err = %v", sealed, err)
		}
		opened, err := box.Open("")
		if err != nil || opened != "" {
			t.Errorf("opened = %q, err = %v", opened, err)
		}
	})
	t.Run("a value from before encryption reads as it is", func(t *testing.T) {
		t.Parallel()
		opened, err := box.Open("legacy-plain-password")
		if err != nil || opened != "legacy-plain-password" {
			t.Errorf("opened = %q, err = %v", opened, err)
		}
	})
}

func TestOpen_Refuses(t *testing.T) {
	t.Parallel()
	box := newBox(t, testKey)
	sealed, err := box.Seal("s3cret")
	if err != nil {
		t.Fatal(err)
	}
	middle := len(sealed) - 5
	flipped := byte('A')
	if sealed[middle] == 'A' {
		flipped = 'B'
	}

	tests := []struct {
		name  string
		box   *secretbox.Box
		value string
	}{
		{name: "another key", box: newBox(t, "another-key-0123456789abcdefghijkl"), value: sealed},
		{name: "tampered", box: box, value: sealed[:middle] + string(flipped) + sealed[middle+1:]},
		{name: "not base64", box: box, value: "enc:v1:!!!"},
		{name: "too short", box: box, value: "enc:v1:AAAA"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got, err := tt.box.Open(tt.value); err == nil {
				t.Errorf("Open = %q, want an error", got)
			}
		})
	}
}
