package testutil_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/ratanachh/skool-management/pkg/testutil"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"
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
	t.Run("at module root", func(t *testing.T) {
		t.Chdir(filepath.Join("..", ".."))
		if got, want := testutil.TestPackage(), "package ./."; got != want {
			t.Errorf("TestPackage() at root = %q, want %q", got, want)
		}
	})
	t.Run("outside any module", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := testutil.TestPackage(), "package "+wd; got != want {
			t.Errorf("TestPackage() outside module = %q, want %q", got, want)
		}
	})
}

func TestPostgresStartError(t *testing.T) {
	sentinel := errors.New("container start failed")
	err := testutil.PostgresStartError(sentinel)
	if !errors.Is(err, sentinel) {
		t.Errorf("PostgresStartError did not wrap %v: %v", sentinel, err)
	}
	for _, want := range []string{"package ./pkg/testutil", "VERIFY_PARALLEL=2 make verify"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("PostgresStartError = %q, want substring %q", err.Error(), want)
		}
	}
}

type fakeWaitTarget struct {
	wait.StrategyTarget
	port network.Port
	logs string
}

func (f fakeWaitTarget) Host(context.Context) (string, error) {
	return "127.0.0.1", nil
}

func (f fakeWaitTarget) MappedPort(context.Context, string) (network.Port, error) {
	return f.port, nil
}

func (f fakeWaitTarget) Logs(context.Context) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(f.logs)), nil
}

func (f fakeWaitTarget) State(context.Context) (*container.State, error) {
	return &container.State{Running: true}, nil
}

func (f fakeWaitTarget) Exec(context.Context, []string, ...tcexec.ProcessOption) (int, io.Reader, error) {
	return 0, nil, nil
}

func TestPostgresReady(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	mappedPort := network.MustParsePort(strconv.Itoa(portNum) + "/tcp")

	readyLogs := "init: database system is ready to accept connections\n" +
		"main: database system is ready to accept connections\n"

	t.Run("succeeds after second log line and listening port", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := testutil.PostgresReady().WaitUntilReady(ctx, fakeWaitTarget{port: mappedPort, logs: readyLogs}); err != nil {
			t.Fatalf("WaitUntilReady() = %v, want nil", err)
		}
	})

	t.Run("waits when only init log line is present", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		oneLog := "init: database system is ready to accept connections\n"
		if err := testutil.PostgresReady().WaitUntilReady(ctx, fakeWaitTarget{port: mappedPort, logs: oneLog}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("WaitUntilReady() = %v, want context.DeadlineExceeded", err)
		}
	})
}
