package handler

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/requestid"
	"github.com/gofiber/fiber/v2/utils"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"go.uber.org/zap"
)

// AccessLogMessage is the message of every access-log line, so the lines can be filtered out of
// the gateway's other logs.
const AccessLogMessage = "access"

// accessLogAPIPrefix is the group the access log is mounted on; covered paths are matched below it.
const accessLogAPIPrefix = "/api/v1"

// accessLoggedSegments are the first path segments (under /api/v1) of the routes that serve
// children's records: the parent and student portals, student records, invoices, payments
// and every route forwarded to assessment-service.
var accessLoggedSegments = map[string]struct{}{
	"parent":       {},
	"student":      {},
	"students":     {},
	"invoices":     {},
	"payments":     {},
	"assessment":   {},
	"assessments":  {},
	"attendance":   {},
	"grades":       {},
	"exams":        {},
	"homework":     {},
	"assignments":  {},
	"report-cards": {},
}

// IsAccessLogged reports whether a request path is one whose every access is logged.
// It matches whole segments, so "/api/v1/students" and "/api/v1/students/x" are covered but
// "/api/v1/studentsx" or "/api/v1/tenants/me" are not. It ignores case: the proxy forwards only
// the exact-case prefix, but an attempt with any other case ("/api/v1/EXAMS/x") is logged too.
func IsAccessLogged(path string) bool {
	prefix := accessLogAPIPrefix + "/"
	if len(path) < len(prefix) || !strings.EqualFold(path[:len(prefix)], prefix) {
		return false
	}
	segment, _, _ := strings.Cut(path[len(prefix):], "/")
	_, covered := accessLoggedSegments[strings.ToLower(segment)]
	return covered
}

// NewAccessLogMiddleware writes one line per request to a covered path (see IsAccessLogged), after
// the response, with exactly: time, tenant_id, user_id, role, method, path, status and
// request_id. It never logs a body, the query string, a header or anything about the person
// . Identity is read after the rest of the chain has run, so the line carries what the
// auth middleware verified; an unauthenticated request logs empty tenant, user and role.
//
// A nil log writes through the shared pkg/logger logger.
func NewAccessLogMiddleware(log *zap.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !IsAccessLogged(c.Path()) {
			return c.Next()
		}
		// Copied now: Fiber reuses the context's buffers once the handler returns.
		method := utils.CopyString(c.Method())
		path := utils.CopyString(c.Path())

		err := c.Next()

		status := c.Response().StatusCode()
		if err != nil {
			// The app's error handler sets the status only after this middleware returns.
			status = fiber.StatusInternalServerError
			if fiberErr, ok := errors.AsType[*fiber.Error](err); ok {
				status = fiberErr.Code
			}
		}

		userID := middleware.UserID(c)
		tenantID, role := "", ""
		// Without a verified user, a tenant on the request is only what the client named.
		if userID != "" {
			tenantID = middleware.TenantID(c)
			role = string(middleware.UserRole(c))
		}

		fields := []zap.Field{
			zap.String("time", time.Now().UTC().Format(time.RFC3339Nano)),
			zap.String("tenant_id", tenantID),
			zap.String("user_id", userID),
			zap.String("role", role),
			zap.String("method", method),
			zap.String("path", path),
			zap.Int("status", status),
			zap.String("request_id", RequestID(c)),
		}
		if log != nil {
			log.Info(AccessLogMessage, fields...)
		} else {
			logger.Info(AccessLogMessage, fields...)
		}
		return err
	}
}

// requestIDPattern accepts only a UUID as a client-supplied request ID, so the header can't carry
// a token, a name or anything else into the logs.
var requestIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// NewRequestIDMiddleware gives every request an X-Request-ID (Fiber's requestid middleware): a
// UUID the client sent is kept, anything else is replaced by a new one. The ID is set on the
// request, so the proxy forwards it to the downstream service, and on the response.
func NewRequestIDMiddleware() fiber.Handler {
	assign := requestid.New()
	return func(c *fiber.Ctx) error {
		// Copied: c.Get points into a header buffer the proxy may reuse before the access log runs.
		id := utils.CopyString(c.Get(fiber.HeaderXRequestID))
		if !requestIDPattern.MatchString(id) {
			id = utils.UUIDv4()
			c.Request().Header.Set(fiber.HeaderXRequestID, id)
		}
		c.Locals(requestIDLocal, id)
		return assign(c)
	}
}

// requestIDLocal is the c.Locals key holding the request ID as its own string.
type requestIDKey struct{}

var requestIDLocal = requestIDKey{}

// RequestID returns the request's ID as set by NewRequestIDMiddleware, or "" without it.
func RequestID(c *fiber.Ctx) string {
	id, _ := c.Locals(requestIDLocal).(string)
	return id
}
