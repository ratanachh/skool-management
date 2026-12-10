package testutil_test

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/pkg/testutil"
)

// TestDockerUnavailable runs the helper in a child test process, because failing or skipping would
// otherwise end this test too.
func TestDockerUnavailable(t *testing.T) {
	if os.Getenv("DOCKER_UNAVAILABLE_CHILD") != "" {
		testutil.DockerUnavailable(t, errors.New("no docker"))
		return
	}
	tests := []struct {
		name     string
		require  string
		wantFail bool
		wantText string
	}{
		{name: "skips on a developer's machine", wantText: "SKIP"},
		{name: "fails when integration tests are required", require: "true", wantFail: true, wantText: "needs Docker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestDockerUnavailable$", "-test.v")
			cmd.Env = append(os.Environ(), "DOCKER_UNAVAILABLE_CHILD=1", "REQUIRE_INTEGRATION_TESTS="+tt.require)
			out, err := cmd.CombinedOutput()
			if failed := err != nil; failed != tt.wantFail {
				t.Errorf("failed = %v, want %v\n%s", failed, tt.wantFail, out)
			}
			if !strings.Contains(string(out), tt.wantText) {
				t.Errorf("output lacks %q:\n%s", tt.wantText, out)
			}
		})
	}
}

// A start failure names the package whose tests could not get a database: go test runs each binary
// in its package directory.
func TestStartErrorNamesThePackage(t *testing.T) {
	if got, want := testutil.TestPackage(), "package ./pkg/testutil"; got != want {
		t.Errorf("TestPackage() = %q, want %q", got, want)
	}
}
