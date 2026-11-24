package gateway_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/gateway"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().String()
}

// waitFor polls cond until it holds, failing the test after a generous deadline. It waits on a state the
// test can observe; it never assumes how long the scheduler takes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		<-tick.C
	}
}

func accepting(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func TestServe_FinishesInFlightRequestsBeforeReturning(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/slow", func(c *fiber.Ctx) error {
		close(entered)
		<-release
		defer close(finished)
		return c.SendString("done")
	})
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- gateway.Serve(ctx, app, addr) }()
	waitFor(t, "the gateway accepts connections", func() bool { return accepting(addr) })

	body := make(chan string, 1)
	go func() {
		resp, err := http.Get(fmt.Sprintf("http://%s/slow", addr))
		if err != nil {
			body <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		body <- string(raw)
	}()
	<-entered

	// Stop the gateway while the request is held in its handler, and wait until shutdown has really
	// begun: the listener is closed and new connections are refused.
	cancel()
	waitFor(t, "the gateway stops accepting connections", func() bool { return !accepting(addr) })
	select {
	case err := <-served:
		t.Fatalf("Serve returned (%v) while a request was still in its handler", err)
	default:
	}

	close(release)
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Serve didn't return")
	}
	select {
	case <-finished:
	default:
		t.Error("Serve returned before the in-flight request's handler finished")
	}
	select {
	case got := <-body:
		if got != "done" {
			t.Errorf("in-flight request got %q", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the in-flight request got no response")
	}
}

func TestServe_ReportsAListenerFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	if err := gateway.Serve(context.Background(), app, listener.Addr().String()); err == nil {
		t.Error("expected an error for a port already in use")
	}
}
