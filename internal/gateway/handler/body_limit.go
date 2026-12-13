package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/utils"
	assetHandler "github.com/ratanachh/skool-management/internal/asset/handler"
	"github.com/ratanachh/skool-management/internal/gateway/service"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
)

const (
	// UnverifiedBodyLimit is the largest body read from a caller whose token is not verified.
	UnverifiedBodyLimit = 64 * 1024
	// VerifiedBodyLimit is the largest body read from a caller with a verified token.
	VerifiedBodyLimit = 1 << 20
	// BodyVerificationSlots is how many tokens may be verified at once to decide a body's limit.
	BodyVerificationSlots = 16

	bodyVerificationTimeout = 3 * time.Second
	uploadReadTimeout       = 60 * time.Second
	uploadPath              = "/api/v1/assets/upload"

	// AssetWriteTimeout is how long one file answer may take to send. It is a hard end, not an idle
	// time: 2 MB needs about 280 kbit/s.
	AssetWriteTimeout = 60 * time.Second
)

// assetWriteTimeout is AssetWriteTimeout; tests shorten it.
var assetWriteTimeout = AssetWriteTimeout

// NewBodyLimit decides how much of a request's body is read, once its headers have arrived and before
// its body has (fasthttp's HeaderReceived). It grants a size and nothing else: the auth middleware
// decides again after the read. Whatever goes wrong gives UnverifiedBodyLimit.
//
// It must stay a limit on a buffered body: with StreamRequestBody on, fasthttp reads past it.
func NewBodyLimit(auth *service.AuthService, uploadLimit int64) func(*fasthttp.RequestHeader) fasthttp.RequestConfig {
	return newBodyLimit(auth, uploadLimit, bodyVerificationTimeout)
}

func newBodyLimit(auth *service.AuthService, uploadLimit int64, verifyTimeout time.Duration) func(*fasthttp.RequestHeader) fasthttp.RequestConfig {
	uploadLimit = config.DirectUploadLimit(uploadLimit)
	slots := make(chan struct{}, BodyVerificationSlots)
	return func(header *fasthttp.RequestHeader) (granted fasthttp.RequestConfig) {
		unverified := fasthttp.RequestConfig{MaxRequestBodySize: UnverifiedBodyLimit}
		granted = unverified
		// fasthttp runs this outside every recover, so a panic would end the process.
		defer func() {
			if r := recover(); r != nil {
				granted = unverified
				logger.Error("Deciding a request's body limit panicked", zap.String("type", fmt.Sprintf("%T", r)))
			}
		}()
		// Before any return, and kept by the panic path: a file answer may take longer to send.
		if IsAssetDownload(header.Method(), header.RequestURI()) {
			unverified.WriteTimeout = assetWriteTimeout
			granted = unverified
		}

		// -1 is a chunked body; -2 is no body at all.
		if length := header.ContentLength(); length != -1 && length <= UnverifiedBodyLimit {
			return granted
		}
		authorization := string(header.Peek(fiber.HeaderAuthorization))
		if authorization == "" {
			return granted
		}
		// Never waited for: verifying can block on the identity provider, outside its context.
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return granted
		}
		ctx, cancel := context.WithTimeout(context.Background(), verifyTimeout)
		defer cancel()
		identity, err := auth.Authenticate(ctx, authorization)
		if err != nil {
			return granted
		}
		granted.MaxRequestBodySize = VerifiedBodyLimit
		path, _, _ := strings.Cut(string(header.RequestURI()), "?")
		if header.IsPost() && path == uploadPath && assetHandler.IsStaffRole(rbac.Role(identity.Role)) {
			granted.MaxRequestBodySize = int(uploadLimit)
			granted.ReadTimeout = uploadReadTimeout
		}
		return granted
	}
}

// IsAssetUpload reports whether a request is routed to the asset upload, which takes a file. It follows
// the router: the path in any case, with or without an ending slash, and nothing below it.
func IsAssetUpload(c *fiber.Ctx) bool {
	return c.Method() == fiber.MethodPost && strings.TrimRight(utils.ToLower(c.Path()), "/") == uploadPath
}

// IsAssetDownload reports whether a request reads a stored file: GET or HEAD under the public or
// private asset prefix. The path is decoded, cleaned and lower-cased first, as the router matches
// it in any case, so no way of writing it falls outside.
func IsAssetDownload(method []byte, requestURI []byte) bool {
	if string(method) != fiber.MethodGet && string(method) != fiber.MethodHead {
		return false
	}
	uri := fasthttp.AcquireURI()
	defer fasthttp.ReleaseURI(uri)
	// With a host, as the server parses it: a path starting "//" is a path, not a host.
	if err := uri.Parse([]byte("localhost"), requestURI); err != nil {
		return false
	}
	path := utils.ToLower(string(uri.Path()))
	return strings.HasPrefix(path, "/api/v1/assets/public/") || strings.HasPrefix(path, "/api/v1/assets/private/")
}

// ErrorHandler answers a request over its body limit, and leaves every other error to fiber. It
// recovers for itself: fiber runs it outside the recover middleware for errors of reading a request.
func ErrorHandler(c *fiber.Ctx, err error) (result error) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("Answering a request error panicked", zap.String("type", fmt.Sprintf("%T", r)))
			result = fiber.ErrInternalServerError
		}
	}()
	var fiberErr *fiber.Error
	if errors.As(err, &fiberErr) && fiberErr.Code == fiber.StatusRequestEntityTooLarge {
		return response.Error(c, fiber.StatusRequestEntityTooLarge, "Request is too large")
	}
	return fiber.DefaultErrorHandler(c, err)
}
