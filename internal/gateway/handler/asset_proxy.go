package handler

import (
	"net"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/proxy"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/middleware"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/response"
	"github.com/valyala/fasthttp"
)

const (
	// assetBufferedAnswer is the largest asset-service answer the gateway holds in memory. A larger
	// one, a file, is passed on to the client while it is read.
	assetBufferedAnswer = 64 * 1024
	// assetRequestTimeout bounds an asset request other than a download: an upload is stored within
	// asset-service's own 15 seconds.
	assetRequestTimeout = 20 * time.Second
	// assetSocketBuffer is the kernel's receive buffer on a connection to asset-service. Kept small,
	// a client that reads slowly holds asset-service back, so its slot limits keep counting the files
	// really being sent instead of ones parked in the gateway's socket buffers.
	assetSocketBuffer = 256 * 1024
	assetDialTimeout  = 3 * time.Second
)

// assetClient forwards to asset-service. Unlike the client of the other routes it streams answers
// above assetBufferedAnswer, so a file is never held whole in the gateway's memory. A request body
// is already bounded by the gateway's body limit (NewBodyLimit), and is passed on as it was read.
var assetClient = &fasthttp.Client{
	NoDefaultUserAgentHeader: true,
	DisablePathNormalizing:   true,
	StreamResponseBody:       true,
	MaxResponseBodySize:      assetBufferedAnswer,
	Dial:                     dialAsset,
}

// dialAsset connects to asset-service with a small receive buffer (assetSocketBuffer).
func dialAsset(addr string) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", addr, assetDialTimeout)
	if err != nil {
		return nil, err
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetReadBuffer(assetSocketBuffer)
	}
	return conn, nil
}

// errAssetForbidden is the answer asset-service gives a role that is not staff, byte for byte.
var errAssetForbidden = apperr.New("Forbidden")

// RegisterAssetRoleGuard checks the staff role on the protected asset routes before they are
// proxied: the same routes, the same rule (rbac.IsStaffRole) and the same answer as asset-service's
// own check, on the role the gateway has just verified. Mount it before the proxy routes.
func RegisterAssetRoleGuard(router fiber.Router, enablePresigned bool) {
	assets := router.Group("/assets")
	assets.Get("/private/*", requireAssetStaffRole)
	assets.Post("/upload", requireAssetStaffRole)
	if enablePresigned {
		assets.Post("/private/presign-download", requireAssetStaffRole)
		assets.Post("/upload/presign", requireAssetStaffRole)
		assets.Post("/upload/multipart/initiate", requireAssetStaffRole)
		assets.Post("/upload/multipart/presign-parts", requireAssetStaffRole)
		assets.Post("/upload/multipart/complete", requireAssetStaffRole)
		assets.Post("/upload/multipart/abort", requireAssetStaffRole)
	}
	assets.Delete("/*", requireAssetStaffRole)
}

func requireAssetStaffRole(c *fiber.Ctx) error {
	if !rbac.IsStaffRole(middleware.UserRole(c)) {
		// The failure headers of asset-service's answers: no caching, no sniffing.
		c.Set(fiber.HeaderCacheControl, "no-store")
		c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
		return response.FromError(c, fiber.StatusForbidden, errAssetForbidden)
	}
	return c.Next()
}

// assetTimeout is how long an asset request may take: a download as long as asset-service may take
// to send the file, plus the usual time to start answering.
func assetTimeout(c *fiber.Ctx, timeout time.Duration) time.Duration {
	if IsAssetDownload(c.Request().Header.Method(), c.Request().Header.RequestURI()) {
		return assetWriteTimeout + timeout
	}
	return max(timeout, assetRequestTimeout)
}

// headersAnswerLeavesOut are the headers of a forwarded answer that the gateway never adds back.
var headersAnswerLeavesOut = map[string]bool{
	fiber.HeaderContentType: true, fiber.HeaderContentLength: true, fiber.HeaderServer: true,
	fiber.HeaderDate: true, fiber.HeaderConnection: true, fiber.HeaderTransferEncoding: true,
}

// forwardAsset proxies a request to asset-service, streaming a large answer. Headers the gateway set
// on the answer before forwarding (CORS) are kept when asset-service sends none of that name, as
// they were when the gateway served these routes itself.
func forwardAsset(c *fiber.Ctx, destURL string, timeout time.Duration) error {
	type header struct{ key, value string }
	var kept []header
	for key, value := range c.Response().Header.All() {
		if name := string(key); !headersAnswerLeavesOut[name] {
			kept = append(kept, header{name, string(value)})
		}
	}
	if err := proxy.DoTimeout(c, destURL, timeout, assetClient); err != nil {
		return err
	}
	answer := &c.Response().Header
	var missing []header
	for _, h := range kept {
		if len(answer.Peek(h.key)) == 0 {
			missing = append(missing, h)
		}
	}
	for _, h := range missing {
		answer.Add(h.key, h.value)
	}
	return nil
}
