package layouts_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/views/layouts"
)

func TestBase_HTMLLang(t *testing.T) {
	t.Run("renders lang=km when Khmer context is provided", func(t *testing.T) {
		ctx := i18n.WithLang(context.Background(), "km")
		var buf bytes.Buffer
		err := layouts.Base("Test Title", "Test School").Render(ctx, &buf)
		if err != nil {
			t.Fatalf("failed to render Base: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, `<html lang="km">`) {
			t.Errorf("expected <html lang=\"km\"> in output, got: %s", out)
		}
	})

	t.Run("renders lang=en when English context is provided", func(t *testing.T) {
		ctx := i18n.WithLang(context.Background(), "en")
		var buf bytes.Buffer
		err := layouts.Base("Test Title", "Test School").Render(ctx, &buf)
		if err != nil {
			t.Fatalf("failed to render Base: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, `<html lang="en">`) {
			t.Errorf("expected <html lang=\"en\"> in output, got: %s", out)
		}
	})

	t.Run("defaults to lang=en when no language in context", func(t *testing.T) {
		var buf bytes.Buffer
		err := layouts.Base("Test Title", "Test School").Render(context.Background(), &buf)
		if err != nil {
			t.Fatalf("failed to render Base: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, `<html lang="en">`) {
			t.Errorf("expected <html lang=\"en\"> default in output, got: %s", out)
		}
	})
}
