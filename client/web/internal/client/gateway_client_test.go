package client_test

import (
	"bytes"
	"context"
	"github.com/gofiber/fiber/v2"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

func TestNewGatewayClient_Initialization(t *testing.T) {
	cfg := &config.Config{
		GatewayURL: "http://gateway.example.com",
		DebugMode:  true,
	}

	gc := client.NewGatewayClient(cfg, nil)
	if gc == nil {
		t.Fatal("expected non-nil GatewayClient")
	}
	if gc.HTTPClient() == nil {
		t.Fatal("expected non-nil http.Client")
	}

	// Verify custom HTTP client constructor
	customHTTP := &http.Client{Timeout: 5 * time.Second}
	gcCustom := client.NewGatewayClientWithHTTP(cfg, customHTTP)
	if gcCustom.HTTPClient() != customHTTP {
		t.Fatalf("expected custom HTTP client, got %+v", gcCustom.HTTPClient())
	}
}

func TestGatewayClient_Do_TransportAndDebug(t *testing.T) {
	t.Run("Executes request and returns response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Custom-Header") != "skool" {
				t.Errorf("missing or invalid header: %s", r.Header.Get("X-Custom-Header"))
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		defer server.Close()

		gc := client.NewGatewayClient(&config.Config{
			GatewayURL: server.URL,
			DebugMode:  true, // Exercise debug logging branches
		}, nil)

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL+"/health", nil)
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}
		req.Header.Set("X-Custom-Header", "skool")

		resp, err := gc.Do(req)
		if err != nil {
			t.Fatalf("unexpected error executing request: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("failed reading response body: %v", err)
		}
		if !strings.Contains(string(body), `"status":"ok"`) {
			t.Fatalf("unexpected response body: %s", string(body))
		}
	})

	t.Run("Returns error when server unreachable", func(t *testing.T) {
		gc := client.NewGatewayClientWithHTTP(&config.Config{
			GatewayURL: "http://127.0.0.1:59999",
			DebugMode:  true,
		}, &http.Client{Timeout: 50 * time.Millisecond})

		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://127.0.0.1:59999/unreachable", nil)
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}

		_, err = gc.Do(req)
		if err == nil {
			t.Fatal("expected connection error, got nil")
		}
	})

	t.Run("Logs binary content as binary instead of raw bytes", func(t *testing.T) {
		var logBuf bytes.Buffer
		origOutput := log.Writer()
		log.SetOutput(&logBuf)
		defer log.SetOutput(origOutput)

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRsecretbinarydata"))
		}))
		defer server.Close()

		gc := client.NewGatewayClient(&config.Config{
			GatewayURL: server.URL,
			DebugMode:  true,
		}, nil)

		reqBody := []byte("--boundary\r\nContent-Disposition: form-data; name=\"logo\"; filename=\"test.png\"\r\nContent-Type: image/png\r\n\r\n\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRbinaryupload\r\n--boundary--\r\n")
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL+"/api/v1/assets/upload", bytes.NewReader(reqBody))
		if err != nil {
			t.Fatalf("failed to create request: %v", err)
		}
		req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")

		resp, err := gc.Do(req)
		if err != nil {
			t.Fatalf("unexpected error executing binary request: %v", err)
		}
		defer resp.Body.Close()

		logs := logBuf.String()
		if !strings.Contains(logs, "--- GATEWAY REQUEST ---") {
			t.Errorf("logs missing GATEWAY REQUEST: %s", logs)
		}
		if !strings.Contains(logs, "[binary content") {
			t.Errorf("expected request to log binary content placeholder, got: %s", logs)
		}
		if strings.Contains(logs, "binaryupload") {
			t.Errorf("logs should not contain raw binary payload of request")
		}
		if !strings.Contains(logs, "--- GATEWAY RESPONSE ---") {
			t.Errorf("logs missing GATEWAY RESPONSE: %s", logs)
		}
		if strings.Contains(logs, "secretbinarydata") {
			t.Errorf("logs should not contain raw binary payload of response")
		}
	})
}

// The address sent to the gateway must not change when the visitor's connection carries its next request.
func TestGatewayTransport_SendsItsOwnCopyOfTheClientIP(t *testing.T) {
	kept := &keepingTransport{kept: make(chan http.Header, 8)}
	transport := &client.GatewayTransport{Base: kept}
	// Without Immutable, so it is the transport's own copy that is tested.
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/", func(c *fiber.Ctx) error {
		req, err := http.NewRequestWithContext(client.WithClientIP(c.UserContext(), c.Get("X-Address")), http.MethodGet, "http://gateway/", nil)
		if err != nil {
			return err
		}
		_, err = transport.RoundTrip(req)
		return err
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()
	visitor := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
	defer visitor.CloseIdleConnections()
	for _, address := range []string{"203.0.113.7", "198.51.10.8", "192.0.200.9"} {
		req, _ := http.NewRequest(http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
		req.Header.Set("X-Address", address)
		resp, err := visitor.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body) // read to the end, so the connection is used again
		resp.Body.Close()
	}
	if got := (<-kept.kept).Get("X-Forwarded-For"); got != "203.0.113.7" {
		t.Errorf("the first call's address became %q", got)
	}
}

// The gateway refuses a body without a type, so every request that is built with a body states one.
func TestGatewayRequests_StateTheTypeOfTheirBody(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), name, source, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declared := range parsed.Decls {
			function, ok := declared.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || !strings.HasPrefix(selector.Sel.Name, "NewRequest") {
					return true
				}
				if body, isName := call.Args[len(call.Args)-1].(*ast.Ident); isName && body.Name == "nil" {
					return true
				}
				checked++
				if text := string(source[function.Pos()-parsed.FileStart : function.End()-parsed.FileStart]); !strings.Contains(text, `"Content-Type"`) {
					t.Errorf("%s: %s sends a body without a type", name, function.Name.Name)
				}
				return true
			})
		}
	}
	if checked < 10 {
		t.Errorf("only %d requests were checked", checked)
	}
}
