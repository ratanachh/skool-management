package i18n_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ratanachh/skool-management/client/web/internal/i18n"
)

func TestLocaleParity(t *testing.T) {
	if err := i18n.ValidateParity(i18n.EmbeddedLocalesFS()); err != nil {
		t.Fatalf("embedded locales parity check failed: %v", err)
	}

	if dups := i18n.DuplicateKeys(); len(dups) > 0 {
		t.Fatalf("duplicate keys found in embedded locales: %v", dups)
	}
}

func TestLocaleParity_TempFixtures(t *testing.T) {
	t.Run("fails on missing key in km", func(t *testing.T) {
		fsys := fstest.MapFS{
			"locales/en.json": &fstest.MapFile{
				Data: []byte(`{"key1": "value1", "key2": "value2"}`),
			},
			"locales/km.json": &fstest.MapFile{
				Data: []byte(`{"key1": "តម្លៃ១"}`),
			},
		}

		err := i18n.ValidateParity(fsys)
		if err == nil {
			t.Fatal("expected parity error on missing km key, got nil")
		}
		if !strings.Contains(err.Error(), "key2") {
			t.Errorf("expected error mentioning key2, got: %v", err)
		}
	})

	t.Run("fails on empty or whitespace km value", func(t *testing.T) {
		fsys := fstest.MapFS{
			"locales/en.json": &fstest.MapFile{
				Data: []byte(`{"key1": "value1"}`),
			},
			"locales/km.json": &fstest.MapFile{
				Data: []byte(`{"key1": "   "}`),
			},
		}

		err := i18n.ValidateParity(fsys)
		if err == nil {
			t.Fatal("expected parity error on whitespace-only km value, got nil")
		}
		if !strings.Contains(err.Error(), "empty or whitespace-only") {
			t.Errorf("expected error mentioning whitespace, got: %v", err)
		}
	})

	t.Run("fails on duplicate key across area files", func(t *testing.T) {
		fsys := fstest.MapFS{
			"locales/en.json": &fstest.MapFile{
				Data: []byte(`{"finance.title": "Finance"}`),
			},
			"locales/km.json": &fstest.MapFile{
				Data: []byte(`{"finance.title": "ហិរញ្ញវត្ថុ"}`),
			},
			"locales/finance.en.json": &fstest.MapFile{
				Data: []byte(`{"finance.title": "Finance Overwrite"}`),
			},
			"locales/finance.km.json": &fstest.MapFile{
				Data: []byte(`{"finance.title": "ហិរញ្ញវត្ថុ"}`),
			},
		}

		err := i18n.ValidateParity(fsys)
		if err == nil {
			t.Fatal("expected parity error on duplicate key across files, got nil")
		}
		if !strings.Contains(err.Error(), "duplicate key") {
			t.Errorf("expected error mentioning duplicate key, got: %v", err)
		}
	})

	t.Run("fails on missing pair file", func(t *testing.T) {
		fsys := fstest.MapFS{
			"locales/en.json": &fstest.MapFile{
				Data: []byte(`{}`),
			},
			"locales/km.json": &fstest.MapFile{
				Data: []byte(`{}`),
			},
			"locales/area.en.json": &fstest.MapFile{
				Data: []byte(`{}`),
			},
		}

		err := i18n.ValidateParity(fsys)
		if err == nil {
			t.Fatal("expected error on missing km file pair, got nil")
		}
		if !strings.Contains(err.Error(), "missing km file") {
			t.Errorf("expected error mentioning missing km file, got: %v", err)
		}
	})
}
