package layouts_test

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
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

// htmx4EventNames lists every event htmx 4.0.0 dispatches, taken from the
// dispatch strings in node_modules/htmx.org/dist/htmx.js. htmx 4 renamed the
// htmx 1/2 events (htmx:afterSwap, htmx:after-request, htmx:configRequest,
// htmx:load, ...); a listener on an old name never fires.
var htmx4EventNames = map[string]bool{
	"htmx:abort": true, "htmx:confirm": true, "htmx:error": true, "htmx:scope": true,
	"htmx:after:cleanup": true, "htmx:after:history:push": true, "htmx:after:history:replace": true,
	"htmx:after:history:update": true, "htmx:after:implicitInheritance": true, "htmx:after:init": true,
	"htmx:after:process": true, "htmx:after:request": true, "htmx:after:settle": true,
	"htmx:after:swap": true, "htmx:after:viewTransition": true,
	"htmx:before:cleanup": true, "htmx:before:history:restore": true, "htmx:before:history:update": true,
	"htmx:before:init": true, "htmx:before:morph:attr": true, "htmx:before:morph:node": true,
	"htmx:before:on:init": true, "htmx:before:process": true, "htmx:before:request": true,
	"htmx:before:response": true, "htmx:before:settle": true, "htmx:before:swap": true,
	"htmx:before:viewTransition": true, "htmx:config:request": true, "htmx:finally:request": true,
	"htmx:finally:swap": true, "htmx:response:error": true,
}

var htmxEventRef = regexp.MustCompile(`htmx:[A-Za-z][A-Za-z:-]*`)

// TestWebSource_UsesOnlyHtmx4EventNames fails when any template, script or
// page in client/web listens for an event name htmx 4 does not dispatch.
func TestWebSource_UsesOnlyHtmx4EventNames(t *testing.T) {
	root := filepath.Join("..", "..") // client/web
	var bad []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "vendor", ".git", "bin", "tmp":
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		switch {
		case strings.HasSuffix(name, "_test.go"), strings.HasSuffix(name, "_templ.go"):
			return nil
		case strings.HasSuffix(name, ".templ"), strings.HasSuffix(name, ".js"),
			strings.HasSuffix(name, ".html"), strings.HasSuffix(name, ".go"):
		default:
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(src), "\n") {
			for _, ref := range htmxEventRef.FindAllString(line, -1) {
				ref = strings.TrimRight(ref, ":-")
				if !htmx4EventNames[ref] && !strings.HasPrefix(ref, "htmx:process:") {
					bad = append(bad, path+":"+strconv.Itoa(i+1)+": "+ref)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk client/web: %v", err)
	}
	if len(bad) > 0 {
		t.Errorf("htmx 1/2 event names (never fired by htmx 4):\n%s", strings.Join(bad, "\n"))
	}
}
