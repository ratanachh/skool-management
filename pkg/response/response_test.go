package response_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/response"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const secret = `ERROR: relation "classes" violates something at 10.0.0.5:5432`

// noTimeout makes app.Test wait for the handler to return instead of giving up after Fiber's default
// 1000 ms. A request that app.Test abandons keeps running, and could log after the test has moved on.
// The go test -timeout still bounds a handler that hangs.
const noTimeout = -1

// call runs handler and returns the status and decoded envelope. The handler has returned by the time
// call does.
func call(t *testing.T, handler fiber.Handler) (int, response.APIResponse, string) {
	t.Helper()
	app := fiber.New()
	app.Get("/things", handler)
	resp, err := app.Test(httptest.NewRequest(http.MethodGet, "/things", nil), noTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var body response.APIResponse
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return resp.StatusCode, body, string(raw)
}

func pgError(code string) error {
	return fmt.Errorf("failed to save: %w", &pgconn.PgError{Code: code, Message: secret, Detail: secret, ConstraintName: "uq_secret"})
}

func TestFromError(t *testing.T) {
	sentinel := apperr.New("class not found")

	tests := []struct {
		name        string
		status      int
		err         error
		wantStatus  int
		wantMessage string
		wantGeneric bool
		wantLogged  bool
	}{
		{name: "a client-safe error keeps the handler's status", status: 404, err: sentinel, wantStatus: 404, wantMessage: "class not found"},
		{name: "wrapping doesn't leak the wrapper's text", status: 404, err: fmt.Errorf("%s: %w", secret, sentinel), wantStatus: 404, wantMessage: "class not found"},
		{name: "a raw error beside a client-safe one stays hidden", status: 401, err: fmt.Errorf("%w: %w", sentinel, errors.New(secret)), wantStatus: 401, wantMessage: "class not found"},
		{name: "detail is shown", status: 409, err: apperr.WithDetail(sentinel, "Room 4"), wantStatus: 409, wantMessage: "class not found: Room 4"},
		{name: "a client-safe 5xx is logged", status: 503, err: sentinel, wantStatus: 503, wantMessage: "class not found", wantLogged: true},
		{name: "a raw error behind a 404 isn't a 404", status: 404, err: errors.New(secret), wantStatus: 500, wantGeneric: true, wantLogged: true},
		{name: "a raw error behind a 400 isn't a 400", status: 400, err: fmt.Errorf("failed: %w", errors.New(secret)), wantStatus: 500, wantGeneric: true, wantLogged: true},
		{name: "a raw 500", status: 500, err: errors.New(secret), wantStatus: 500, wantGeneric: true, wantLogged: true},
		{name: "another 5xx status is kept", status: 502, err: errors.New(secret), wantStatus: 502, wantGeneric: true, wantLogged: true},
		{name: "duplicate", status: 400, err: pgError("23505"), wantStatus: 409, wantMessage: "A record with these details already exists"},
		{name: "duplicate behind a 500 handler", status: 500, err: pgError("23505"), wantStatus: 409, wantMessage: "A record with these details already exists"},
		{name: "foreign key", status: 400, err: pgError("23503"), wantStatus: 400, wantMessage: "This request refers to a record that doesn't exist or is still in use"},
		{name: "not null", status: 400, err: pgError("23502"), wantStatus: 400, wantMessage: "This request is missing a required value or has a value that isn't allowed"},
		{name: "check", status: 400, err: pgError("23514"), wantStatus: 400, wantMessage: "This request is missing a required value or has a value that isn't allowed"},
		{name: "invalid uuid syntax", status: 404, err: pgError("22P02"), wantStatus: 400, wantMessage: "This request has a value in an invalid format"},
		{name: "value too long", status: 400, err: pgError("22001"), wantStatus: 400, wantMessage: "This request has a value in an invalid format"},
		{name: "missing table is our fault", status: 400, err: pgError("42P01"), wantStatus: 500, wantGeneric: true, wantLogged: true},
		{name: "server out of connections is our fault", status: 400, err: pgError("53300"), wantStatus: 500, wantGeneric: true, wantLogged: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			core, logs := observer.New(zap.ErrorLevel)
			previous := logger.Log
			logger.Log = zap.New(core)
			// call has waited for the handler, so nothing is still logging when this runs.
			t.Cleanup(func() { logger.Log = previous })

			status, body, raw := call(t, func(c *fiber.Ctx) error { return response.FromError(c, tt.status, tt.err) })

			if status != tt.wantStatus {
				t.Errorf("status = %d, want %d", status, tt.wantStatus)
			}
			if body.Success {
				t.Error("success must be false")
			}
			if tt.wantGeneric && (body.Error == "" || strings.Contains(strings.ToLower(body.Error), "error:")) {
				t.Errorf("message = %q, want a generic one", body.Error)
			}
			if !tt.wantGeneric && body.Error != tt.wantMessage {
				t.Errorf("message = %q, want %q", body.Error, tt.wantMessage)
			}
			for _, leak := range []string{secret, "uq_secret", "10.0.0.5", "SQLSTATE"} {
				if strings.Contains(raw, leak) {
					t.Errorf("response leaks %q: %s", leak, raw)
				}
			}
			if got := logs.Len() == 1; got != tt.wantLogged {
				t.Fatalf("logged = %d entries, want logged %v", logs.Len(), tt.wantLogged)
			}
			if tt.wantLogged {
				fields := logs.All()[0].ContextMap()
				if fields["path"] != "/things" || fields["method"] != "GET" || fields["error"] == nil {
					t.Errorf("log fields = %v, want the route and the real error", fields)
				}
			}
		})
	}
}

func TestEnvelopes(t *testing.T) {
	tests := []struct {
		name       string
		handler    fiber.Handler
		wantStatus int
		wantOK     bool
	}{
		{name: "Success", handler: func(c *fiber.Ctx) error { return response.Success(c, "x") }, wantStatus: 200, wantOK: true},
		{name: "Created", handler: func(c *fiber.Ctx) error { return response.Created(c, "x") }, wantStatus: 201, wantOK: true},
		{name: "Accepted", handler: func(c *fiber.Ctx) error { return response.Accepted(c, "x") }, wantStatus: 202, wantOK: true},
		{name: "Error", handler: func(c *fiber.Ctx) error { return response.Error(c, 418, "teapot") }, wantStatus: 418},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body, _ := call(t, tt.handler)
			if status != tt.wantStatus || body.Success != tt.wantOK {
				t.Errorf("status %d success %v, want %d %v", status, body.Success, tt.wantStatus, tt.wantOK)
			}
		})
	}
}

func TestPaginated(t *testing.T) {
	tests := []struct {
		name           string
		total          int64
		pageSize       int
		wantTotalPages float64
	}{
		{name: "exact pages", total: 40, pageSize: 20, wantTotalPages: 2},
		{name: "partial last page", total: 41, pageSize: 20, wantTotalPages: 3},
		{name: "empty", total: 0, pageSize: 20, wantTotalPages: 0},
		{name: "zero page size doesn't divide by zero", total: 5, pageSize: 0, wantTotalPages: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body, _ := call(t, func(c *fiber.Ctx) error {
				return response.Paginated(c, []string{"x"}, tt.total, 2, tt.pageSize)
			})
			meta, ok := body.Meta.(map[string]any)
			if status != 200 || !ok {
				t.Fatalf("status %d meta %v", status, body.Meta)
			}
			if meta["total"] != float64(tt.total) || meta["page"] != float64(2) || meta["page_size"] != float64(tt.pageSize) || meta["total_pages"] != tt.wantTotalPages {
				t.Errorf("meta = %v", meta)
			}
		})
	}
}
