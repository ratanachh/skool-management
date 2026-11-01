// Package response writes the JSON envelope every API endpoint answers with.
package response

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// genericErrorMessage is all a client learns about a failure with no client-safe message.
const genericErrorMessage = "Something went wrong on our side, please try again"

type APIResponse struct {
	Success bool        `json:"success"`
	Data    interface{} `json:"data,omitempty"`
	Error   string      `json:"error,omitempty"`
	Meta    interface{} `json:"meta,omitempty"`
}

func Success(c *fiber.Ctx, data interface{}) error {
	return c.Status(fiber.StatusOK).JSON(APIResponse{
		Success: true,
		Data:    data,
	})
}

func Created(c *fiber.Ctx, data interface{}) error {
	return c.Status(fiber.StatusCreated).JSON(APIResponse{
		Success: true,
		Data:    data,
	})
}

// Accepted reports that a request was taken on but not necessarily finished.
func Accepted(c *fiber.Ctx, data interface{}) error {
	return c.Status(fiber.StatusAccepted).JSON(APIResponse{
		Success: true,
		Data:    data,
	})
}

func Error(c *fiber.Ctx, status int, message string) error {
	return c.Status(status).JSON(APIResponse{
		Success: false,
		Error:   message,
	})
}

// FromError answers with err without ever showing a client internal detail:
//   - a client-safe error (see pkg/apperr) is sent with status and its own message;
//   - a database constraint violation is the client's mistake, so it gets a matching 4xx and a
//     fixed message rather than the database's text;
//   - anything else is logged and sent with a generic message. A 4xx status becomes a 500, because
//     the handler can't know it was the client's fault; a 5xx status is kept.
func FromError(c *fiber.Ctx, status int, err error) error {
	if message, ok := apperr.Message(err); ok {
		if status >= fiber.StatusInternalServerError {
			logFailure(c, status, err)
		}
		return Error(c, status, message)
	}
	if violationStatus, message, ok := databaseViolation(err); ok {
		return Error(c, violationStatus, message)
	}
	if status < fiber.StatusInternalServerError {
		status = fiber.StatusInternalServerError
	}
	logFailure(c, status, err)
	return Error(c, status, genericErrorMessage)
}

func logFailure(c *fiber.Ctx, status int, err error) {
	logger.Error("Request failed",
		zap.String("method", c.Method()),
		zap.String("path", c.Path()),
		zap.Int("status", status),
		zap.Error(err),
	)
}

// sqlStateError is satisfied by pgconn.PgError, without this package depending on a database driver.
type sqlStateError interface {
	error
	SQLState() string
}

// databaseViolation maps the Postgres errors a client's input can cause. See
// https://www.postgresql.org/docs/current/errcodes-appendix.html for the codes.
func databaseViolation(err error) (status int, message string, ok bool) {
	var dbErr sqlStateError
	if !errors.As(err, &dbErr) {
		return 0, "", false
	}
	code := dbErr.SQLState()
	switch {
	case code == "23505":
		return fiber.StatusConflict, "A record with these details already exists", true
	case code == "23503":
		return fiber.StatusBadRequest, "This request refers to a record that doesn't exist or is still in use", true
	case code == "23502" || code == "23514":
		return fiber.StatusBadRequest, "This request is missing a required value or has a value that isn't allowed", true
	case strings.HasPrefix(code, "22"):
		return fiber.StatusBadRequest, "This request has a value in an invalid format", true
	default:
		return 0, "", false
	}
}

func Paginated(c *fiber.Ctx, data interface{}, total int64, page int, pageSize int) error {
	totalPages := 0
	if pageSize > 0 {
		totalPages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	return c.Status(fiber.StatusOK).JSON(APIResponse{
		Success: true,
		Data:    data,
		Meta: fiber.Map{
			"total":       total,
			"page":        page,
			"page_size":   pageSize,
			"total_pages": totalPages,
		},
	})
}
