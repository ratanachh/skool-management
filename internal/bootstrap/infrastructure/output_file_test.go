package infrastructure_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/internal/bootstrap/infrastructure"
)

func TestWriteOutputEnvFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "zitadel-bootstrap.env")
	if err := infrastructure.WriteOutputEnvFile(path, map[string]string{"ZITADEL_CLIENT_ID": "client-1", "ZITADEL_PROJECT_ID": "proj-1"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"ZITADEL_CLIENT_ID=client-1\n", "ZITADEL_PROJECT_ID=proj-1\n"} {
		if !strings.Contains(string(got), line) {
			t.Errorf("file lacks %q:\n%s", line, got)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}

	if err := infrastructure.WriteOutputEnvFile(filepath.Join(t.TempDir(), "missing", "x.env"), nil); err == nil {
		t.Error("expected an error for a directory that doesn't exist")
	}
}
