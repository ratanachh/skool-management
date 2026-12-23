package handler

import (
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/utils"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
)

const (
	// DefaultBodyLimit is the body every request but a file upload may carry.
	DefaultBodyLimit = 1 << 20
	// UploadReadTimeout is how long reading an upload's body may take.
	UploadReadTimeout = 60 * time.Second
	// AssetWriteTimeout is how long one file answer may take to send. It is a hard end, not an idle
	// time: 2 MB needs about 280 kbit/s. The API gateway gives a download the same time.
	AssetWriteTimeout = 60 * time.Second

	uploadPath = "/api/v1/assets/upload"
)

// IdentityVerifier checks the API gateway's signed identity assertion. Satisfied by
// *servicetoken.IdentityVerifier.
type IdentityVerifier interface {
	VerifyIdentity(token string) (*servicetoken.Claims, error)
}

// RequestLimits decides how much of a request's body is read and how long it may take, once its
// headers have arrived and before its body has (fasthttp's HeaderReceived). Only an upload that
// carries a valid gateway identity assertion gets the upload limit, so a caller going around the
// gateway can't make the service read a large body; the route's role check runs after the read.
// Whatever goes wrong gives DefaultBodyLimit.
func RequestLimits(uploadLimit int64, gateway IdentityVerifier) func(*fasthttp.RequestHeader) fasthttp.RequestConfig {
	uploadLimit = config.DirectUploadLimit(uploadLimit)
	return func(header *fasthttp.RequestHeader) (granted fasthttp.RequestConfig) {
		fallback := fasthttp.RequestConfig{MaxRequestBodySize: DefaultBodyLimit}
		granted = fallback
		// fasthttp runs this outside every recover, so a panic would end the process.
		defer func() {
			if r := recover(); r != nil {
				granted = fallback
				logger.Error("Deciding a request's body limit panicked", zap.String("type", fmt.Sprintf("%T", r)))
			}
		}()
		if IsAssetDownload(header.Method(), header.RequestURI()) {
			fallback.WriteTimeout = AssetWriteTimeout
			granted = fallback
			return granted
		}
		path, _, _ := strings.Cut(string(header.RequestURI()), "?")
		if !header.IsPost() || strings.TrimRight(utils.ToLower(path), "/") != uploadPath {
			return granted
		}
		assertion := string(header.Peek(servicetoken.GatewayHeader))
		if assertion == "" || gateway == nil {
			return granted
		}
		if claims, err := gateway.VerifyIdentity(assertion); err != nil || claims.UserID == "" {
			return granted
		}
		granted.MaxRequestBodySize = int(uploadLimit)
		granted.ReadTimeout = UploadReadTimeout
		return granted
	}
}

// IsAssetUpload reports whether a request is routed to the asset upload, which takes a file: the
// path in any case, with or without an ending slash, and nothing below it.
func IsAssetUpload(c *fiber.Ctx) bool {
	return c.Method() == fiber.MethodPost && strings.TrimRight(utils.ToLower(c.Path()), "/") == uploadPath
}

// IsAssetDownload reports whether a request reads a stored file: GET or HEAD under the public or
// private asset prefix. The path is decoded and lower-cased first, as the router matches it in any
// case, so no way of writing it falls outside.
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
