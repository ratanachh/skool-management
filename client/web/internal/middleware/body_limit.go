package middleware

import (
	"bytes"
	"context"
	"errors"
	"html"
	"log"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/utils"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
	"github.com/ratanachh/skool-management/client/web/internal/session"
	"github.com/valyala/fasthttp"
)

const (
	// PublicBodyLimit is the largest body read for pages before sign-in, whoever asks.
	PublicBodyLimit = 8 * 1024
	// UnverifiedBodyLimit is the largest body read for other pages from a visitor the gateway has not accepted.
	UnverifiedBodyLimit = 96 * 1024
	// VerifiedBodyLimit is the largest body read from a visitor whose access token the gateway accepted.
	VerifiedBodyLimit = 256 * 1024
	// LogoBodyLimit is the largest body of a school logo upload: the file, and the form around it.
	LogoBodyLimit = 2*1024*1024 + 64*1024
	// BodyVerificationSlots is how many sessions may be checked at once to decide a body's limit.
	BodyVerificationSlots = 16

	// maxFields and maxPublicFields are how many fields a form may have. What a form costs once it is
	// parsed depends on them more than on its length.
	maxFields       = 1000
	maxPublicFields = 100

	// How many bytes, once decoded, a field may have before sign-in. Such a field is written again for
	// the gateway, where one byte can become six, and some are shown again in the page.
	maxPublicText     = 320
	maxPublicPassword = 1024
	maxPublicToken    = 2048
	maxPublicTenant   = 253 // a DNS name
	// maxPushEndpoint is the longest push endpoint the notification service stores; sign-out sends
	// this device's endpoint so its subscription is deleted.
	maxPushEndpoint = 1024
	maxFieldName    = 64
	tenantCookie    = "tenant_subdomain"

	logoReadTimeout = 60 * time.Second
	logoPath        = "/admin/settings/logo"

	// AssetWriteTimeout is how long one file answer may take to send through this server. It is a
	// hard end, not an idle time: 2 MB needs about 280 kbit/s.
	AssetWriteTimeout = 60 * time.Second
)

// AssetKind says which stored files a request reads, if any.
type AssetKind int

const (
	// NotAsset is every other request, the event stream included.
	NotAsset AssetKind = iota
	// PublicAsset is a GET or HEAD under /api/v1/assets/public/.
	PublicAsset
	// PrivateAsset is a GET or HEAD under /api/v1/assets/private/.
	PrivateAsset
)

// AssetDownload says which stored files a request reads. The path is decoded, cleaned and
// lower-cased first, as the router and the gateway match it in any case, so no way of writing
// it falls outside. The body-limit hook and the gateway proxy both use it.
func AssetDownload(method string, requestURI string) AssetKind {
	if method != fiber.MethodGet && method != fiber.MethodHead {
		return NotAsset
	}
	uri := fasthttp.AcquireURI()
	defer fasthttp.ReleaseURI(uri)
	// With a host, as the server parses it: a path starting "//" is a path, not a host.
	if err := uri.Parse([]byte("localhost"), []byte(requestURI)); err != nil {
		return NotAsset
	}
	path := utils.ToLower(string(uri.Path()))
	switch {
	case strings.HasPrefix(path, "/api/v1/assets/public/"):
		return PublicAsset
	case strings.HasPrefix(path, "/api/v1/assets/private/"):
		return PrivateAsset
	}
	return NotAsset
}

// SchoolAdminRoles are the roles that may use the school admin's pages.
var SchoolAdminRoles = []string{"admin", "school_admin"}

// NewBodyLimit decides how much of a request's body is read, once its headers have arrived and before
// its body has (fasthttp's HeaderReceived). It asks the gateway whether it accepts the session; it
// never refreshes one. It grants a size and nothing else. Whatever goes wrong gives the
// smaller limit.
//
// mocked is true when the gateway's answers may be mock data: such an answer never grants a logo.
//
// It must stay a limit on a buffered body: with StreamRequestBody on, fasthttp reads past it.
func NewBodyLimit(profiles ProfileFetcher, mocked bool) func(*fasthttp.RequestHeader) fasthttp.RequestConfig {
	slots := make(chan struct{}, BodyVerificationSlots)
	return func(header *fasthttp.RequestHeader) (granted fasthttp.RequestConfig) {
		unverified := fasthttp.RequestConfig{MaxRequestBodySize: PublicBodyLimit}
		granted = unverified
		// fasthttp runs this outside every recover, so a panic would end the process.
		defer func() {
			if r := recover(); r != nil {
				granted = unverified
				log.Printf("[web] deciding a request's body limit panicked: %T", r)
			}
		}()
		// Before any return, and kept by the panic path: this server has no write limit otherwise.
		if AssetDownload(string(header.Method()), string(header.RequestURI())) != NotAsset {
			unverified.WriteTimeout = AssetWriteTimeout
			granted = unverified
		}

		path, _, _ := strings.Cut(string(header.RequestURI()), "?")
		if !behindSignIn(path) && !isAPI(path) {
			return granted
		}
		unverified.MaxRequestBodySize = UnverifiedBodyLimit
		granted = unverified
		// -1 is a chunked body; -2 is no body at all.
		if length := header.ContentLength(); length != -1 && length <= UnverifiedBodyLimit {
			return granted
		}
		token := string(header.Cookie("access_token"))
		if token == "" {
			return granted
		}
		// Never waited for: the gateway may be slow or down.
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return granted
		}
		// FetchProfile bounds its own call.
		if _, err := profiles.FetchProfile(context.Background(), token); err != nil {
			return granted
		}
		granted.MaxRequestBodySize = VerifiedBodyLimit
		if !mocked && header.IsPost() && path == logoPath && isSchoolAdmin(token) {
			granted.MaxRequestBodySize = LogoBodyLimit
			granted.ReadTimeout = logoReadTimeout
		}
		return granted
	}
}

// behindSignIn reports whether a path, as the visitor sent it, can only reach pages behind sign-in. A
// path written in any unusual way is treated as a page before sign-in.
func behindSignIn(path string) bool {
	for _, prefix := range []string{"/admin/", "/teacher/", "/student/", "/parent/", "/superadmin/"} {
		if strings.HasPrefix(path, prefix) {
			return plainPath(path)
		}
	}
	return false
}

// isAPI reports whether a path is proxied to the gateway, where nothing here parses the body.
func isAPI(path string) bool {
	return strings.HasPrefix(path, "/api/v1/") && plainPath(path)
}

func plainPath(path string) bool {
	return !strings.ContainsAny(path, "%\\") && !strings.Contains(path, "//") && !strings.Contains(path, "..")
}

// CheckForm answers 415 to a body that is not a form, and 413 to a form of too many fields or, before
// sign-in, of too long ones. It must run before anything that reads a body. The gateway proxy parses no
// body, so it is left alone, unless mock data (mockMode) answers in its place. Only the logo upload may
// be multipart.
func CheckForm(mockMode bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		request := c.Request()
		proxied := !mockMode && strings.HasPrefix(c.Path(), "/api/v1/")
		raw, _, _ := strings.Cut(string(request.Header.RequestURI()), "?")
		public := !behindSignIn(c.Path()) || !behindSignIn(raw)
		if public && !proxied {
			// A handler falls back to it for a school that the form does not name.
			if len(request.Header.Cookie(tenantCookie)) > maxPublicTenant {
				request.Header.DelCookie(tenantCookie)
			}
			// Before the body: a form may be sent in the query alone.
			if !queryFits(c) {
				return TooLarge(c)
			}
		}
		// Content-Length answers for a form parsed early, whose Body() would build it again.
		if proxied || !hasBody(c) {
			return c.Next()
		}
		mediaType, _, _ := strings.Cut(string(request.Header.ContentType()), ";")
		mediaType = strings.TrimSpace(mediaType)
		if mediaType == fiber.MIMEMultipartForm && isLogoUpload(c) {
			return c.Next()
		}
		// In exactly this case: it is how the parsers match it.
		if mediaType != fiber.MIMEApplicationForm {
			return refuseRequest(c, fiber.StatusUnsupportedMediaType, "Unsupported request format", "request.unsupported")
		}
		allowed := maxFields
		if public {
			allowed = maxPublicFields
		}
		if fieldCount(c) > allowed || public && !fieldsFit(request.PostArgs()) {
			return TooLarge(c)
		}
		return c.Next()
	}
}

func hasBody(c *fiber.Ctx) bool {
	return c.Request().Header.ContentLength() > 0 || len(c.Request().Body()) > 0
}

// queryFits reports whether the query is one of a request before sign-in: not too many pairs and, for a
// request that posts a form, no field too long, as a form's values are looked for in the query first.
func queryFits(c *fiber.Ctx) bool {
	uri := c.Request().URI()
	// Counted before anything parses it.
	if bytes.Count(uri.QueryString(), []byte{'&'}) >= maxPublicFields {
		return false
	}
	switch c.Method() {
	case fiber.MethodGet, fiber.MethodHead, fiber.MethodOptions:
		if !hasBody(c) {
			return true
		}
	}
	return fieldsFit(uri.QueryArgs())
}

// fieldsFit reports whether every name and every value is short enough for a form before sign-in.
func fieldsFit(args *fasthttp.Args) bool {
	for name, value := range args.All() {
		allowed := maxPublicText
		switch string(name) {
		case "password", "new_password", "confirm_password":
			allowed = maxPublicPassword
		case "token":
			allowed = maxPublicToken
		case "subdomain", "tenant":
			allowed = maxPublicTenant
		case "push_endpoint":
			allowed = maxPushEndpoint
		}
		if len(name) > maxFieldName || len(value) > allowed {
			return false
		}
	}
	return true
}

// isLogoUpload follows the router: the path in any case, with or without an ending slash, and nothing
// below it.
func isLogoUpload(c *fiber.Ctx) bool {
	return c.Method() == fiber.MethodPost && strings.TrimRight(utils.ToLower(c.Path()), "/") == logoPath
}

// fieldCount counts the fields of a form's raw body, without parsing it.
func fieldCount(c *fiber.Ctx) int {
	return bytes.Count(c.Request().Body(), []byte{'&'}) + 1
}

// largeForm reports whether a request may only be read for a session the gateway accepted. For anyone
// else a form has the bounds of one before sign-in.
func largeForm(c *fiber.Ctx) bool {
	request := c.Request()
	mediaType, _, _ := strings.Cut(string(request.Header.ContentType()), ";")
	if strings.EqualFold(strings.TrimSpace(mediaType), fiber.MIMEMultipartForm) {
		return true
	}
	return len(request.Body()) > PublicBodyLimit || fieldCount(c) > maxPublicFields ||
		!queryFits(c) || !fieldsFit(request.PostArgs())
}

// TooLarge answers a request that is too large for this visitor or page.
func TooLarge(c *fiber.Ctx) error {
	return refuseRequest(c, fiber.StatusRequestEntityTooLarge, "Request is too large", "request.tooLarge")
}

// isSchoolAdmin reads the role of an access token the gateway has accepted.
func isSchoolAdmin(token string) bool {
	sess, err := session.ParseToken(token)
	if err != nil {
		return false
	}
	for _, role := range SchoolAdminRoles {
		if strings.EqualFold(sess.Role, role) {
			return true
		}
	}
	return false
}

// RefuseContentEncoding answers 415 to a request that names any encoding of its body. Reading such a
// body unpacks it without a size limit, so this must run before anything that reads one.
//
// It looks at every Content-Encoding header, as the one that decodes the body is not the one c.Get shows.
func RefuseContentEncoding(c *fiber.Ctx) error {
	for name, value := range c.Request().Header.All() {
		if strings.EqualFold(string(name), fiber.HeaderContentEncoding) && len(value) > 0 && string(value) != "identity" {
			return refuseRequest(c, fiber.StatusUnsupportedMediaType, "Compressed requests are not supported", "request.compressed")
		}
	}
	return c.Next()
}

// ErrorHandler answers a request over its body limit, and leaves every other error to fiber. It
// recovers for itself: fiber runs it outside the recover middleware for errors of reading a request.
func ErrorHandler(c *fiber.Ctx, err error) (result error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[web] answering a request error panicked: %T", r)
			result = fiber.ErrInternalServerError
		}
	}()
	var fiberErr *fiber.Error
	if errors.As(err, &fiberErr) && fiberErr.Code == fiber.StatusRequestEntityTooLarge {
		setRefusalSecurityHeaders(c)
		return TooLarge(c)
	}
	return fiber.DefaultErrorHandler(c, err)
}

// refuseRequest tells an API caller, an htmx form or a browser why its request was not read. Only
// fixed texts are sent, nothing from the request. An htmx form stays on the page with what was typed:
// the message is added to the page instead of replacing the form's target.
func refuseRequest(c *fiber.Ctx, status int, apiMessage string, textKey string) error {
	c.Status(status)
	if c.Path() == "/api/v1" || strings.HasPrefix(c.Path(), "/api/v1/") || strings.Contains(c.Get(fiber.HeaderAccept), fiber.MIMEApplicationJSON) {
		return c.JSON(fiber.Map{"success": false, "error": apiMessage})
	}
	lang := c.Cookies("skool_lang")
	if lang == "" {
		lang = platforminfo.DefaultLanguage()
	}
	if lang != "km" {
		lang = "en"
	}
	message := html.EscapeString(i18n.T(lang, textKey))
	c.Set(fiber.HeaderContentType, fiber.MIMETextHTMLCharsetUTF8)
	if c.Get("HX-Request") == "true" {
		c.Set("HX-Retarget", "body")
		c.Set("HX-Reswap", "beforeend")
		return c.SendString(`<div role="alert" data-click-action="dismiss" style="position:fixed;top:1rem;left:1rem;right:1rem;z-index:9999;padding:1rem;border-radius:.75rem;background:#9f1239;color:#fff;cursor:pointer">` + message + `</div>`)
	}
	return c.SendString(`<!DOCTYPE html><html lang="` + lang + `"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head><body><p role="alert">` + message + `</p></body></html>`)
}
