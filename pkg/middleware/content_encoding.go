package middleware

import (
	"bytes"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/pkg/response"
)

// RefuseContentEncoding answers 415 to a request that names any encoding of its body. Reading such a
// body unpacks it without a size limit, so this must run before anything that reads one.
//
// It looks at every Content-Encoding header, as the one that decodes the body is not the one c.Get shows.
func RefuseContentEncoding(c *fiber.Ctx) error {
	for name, value := range c.Request().Header.All() {
		if strings.EqualFold(string(name), fiber.HeaderContentEncoding) && len(value) > 0 && string(value) != "identity" {
			return response.Error(c, fiber.StatusUnsupportedMediaType, "Compressed requests are not supported")
		}
	}
	return c.Next()
}

const (
	// maxJSONTokens is how many values, objects and arrays a JSON body may start, by its `,`, `{` and
	// `[` bytes. What a body costs once it is parsed depends on them more than on its length.
	maxJSONTokens = 20000
	// maxPublicBody and maxPublicJSONTokens bound a body on a public route, which the services encode
	// again for the identity provider, up to six times as long.
	maxPublicBody       = 16 * 1024
	maxPublicJSONTokens = 200
)

// RequireJSON answers 415 to a request with a body that isn't JSON, and 413 to a JSON body with too
// many values, so that no form, multipart or XML body is ever parsed. It must run before anything that
// reads a body. A request for which multipartOnly (optional) is true must have a multipart body instead.
func RequireJSON(multipartOnly func(c *fiber.Ctx) bool) fiber.Handler {
	return requireJSON(multipartOnly, false)
}

// RequireGatewayJSON is RequireJSON with a smaller limit for the routes that need no token.
func RequireGatewayJSON(multipartOnly func(c *fiber.Ctx) bool) fiber.Handler {
	return requireJSON(multipartOnly, true)
}

func requireJSON(multipartOnly func(c *fiber.Ctx) bool, limitPublic bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		header := &c.Request().Header
		mediaType, _, _ := strings.Cut(string(header.ContentType()), ";")
		mediaType = strings.TrimSpace(mediaType)
		if multipartOnly != nil && multipartOnly(c) {
			if hasBody(c) && !strings.EqualFold(mediaType, fiber.MIMEMultipartForm) {
				return unsupportedFormat(c)
			}
			return c.Next()
		}
		if !hasBody(c) {
			return c.Next()
		}
		if !strings.EqualFold(mediaType, fiber.MIMEApplicationJSON) {
			return unsupportedFormat(c)
		}
		// Not c.Body(), which would unpack the body. A JSON body is never parsed as a form before this.
		body := c.Request().Body()
		tokens := bytes.Count(body, []byte{','}) + bytes.Count(body, []byte{'{'}) + bytes.Count(body, []byte{'['})
		if tokens > maxJSONTokens || limitPublic && IsPublicRoute(c.Path()) && (len(body) > maxPublicBody || tokens > maxPublicJSONTokens) {
			return response.Error(c, fiber.StatusRequestEntityTooLarge, "Request is too large")
		}
		return c.Next()
	}
}

func unsupportedFormat(c *fiber.Ctx) error {
	return response.Error(c, fiber.StatusUnsupportedMediaType, "Unsupported request format")
}

// hasBody reports whether the request came with a body. A declared length answers for a form fasthttp
// parsed early, whose Body() would build it again.
func hasBody(c *fiber.Ctx) bool {
	return c.Request().Header.ContentLength() > 0 || len(c.Request().Body()) > 0
}
