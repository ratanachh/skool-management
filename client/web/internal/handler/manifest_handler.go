package handler

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/session"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

// BuildVersion is injected at build time via -ldflags or BUILD_VERSION env var for service worker cache naming.
var BuildVersion = "dev"

type webManifest struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	ShortName       string         `json:"short_name"`
	StartURL        string         `json:"start_url"`
	Scope           string         `json:"scope"`
	Display         string         `json:"display"`
	Lang            string         `json:"lang"`
	Dir             string         `json:"dir"`
	ThemeColor      string         `json:"theme_color"`
	BackgroundColor string         `json:"background_color"`
	Icons           []manifestIcon `json:"icons"`
}

type manifestIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose,omitempty"`
}

// ManifestHandler serves the per-school PWA manifest, root service worker, and offline fallback page (INC2-09).
type ManifestHandler struct {
	client *client.GatewayClient
	swPath string
}

// NewManifestHandler constructs a ManifestHandler using the given GatewayClient.
func NewManifestHandler(cli *client.GatewayClient) *ManifestHandler {
	return &ManifestHandler{
		client: cli,
		swPath: "./static/js/sw.js",
	}
}

// SetupRoutes registers /manifest.webmanifest, /sw.js, and /offline on the root router.
func (h *ManifestHandler) SetupRoutes(router fiber.Router) {
	router.Get("/manifest.webmanifest", h.Manifest)
	router.Get("/sw.js", h.ServiceWorker)
	router.Get("/offline", h.Offline)
}

// Manifest renders the Web App Manifest per request, using the verified session's school name when signed in.
func (h *ManifestHandler) Manifest(c *fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.UserContext(), 5*time.Second)
	defer cancel()

	lang := normalizeManifestLang(c.Cookies("skool_lang", "en"))
	name := i18n.T(lang, "app.name")
	shortName := i18n.T(lang, "app.shortName")

	if schoolName := h.verifiedSchoolName(ctx, c); schoolName != "" {
		if n, sn := domain.FormatAppName(schoolName); n != "" {
			name = n
			shortName = sn
		}
	}

	m := webManifest{
		ID:              "/",
		Name:            name,
		ShortName:       shortName,
		StartURL:        "/",
		Scope:           "/",
		Display:         "standalone",
		Lang:            lang,
		Dir:             "ltr",
		ThemeColor:      "#0a0a0a",
		BackgroundColor: "#0a0a0a",
		Icons: []manifestIcon{
			{Src: "/static/icons/icon-192.png", Sizes: "192x192", Type: "image/png", Purpose: "any"},
			{Src: "/static/icons/icon-512.png", Sizes: "512x512", Type: "image/png", Purpose: "any"},
			{Src: "/static/icons/icon-512-maskable.png", Sizes: "512x512", Type: "image/png", Purpose: "maskable"},
		},
	}

	payload, err := json.Marshal(m)
	if err != nil {
		return c.SendStatus(http.StatusInternalServerError)
	}

	c.Set(fiber.HeaderContentType, "application/manifest+json; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Send(payload)
}

func (h *ManifestHandler) verifiedSchoolName(ctx context.Context, c *fiber.Ctx) string {
	if h.client == nil {
		return ""
	}
	sess := session.FromContext(c)
	if sess == nil || sess.Role == "" || (sess.ExpiresAt > 0 && time.Now().Unix() >= sess.ExpiresAt) {
		return ""
	}
	profile, err := h.client.FetchProfile(ctx, sess.RawToken)
	if err != nil || profile == nil {
		return ""
	}
	subdomain := strings.TrimSpace(profile.Subdomain)
	if subdomain == "" {
		subdomain = strings.TrimSpace(sess.TenantSubdomain)
	}
	if subdomain == "" {
		return ""
	}
	tenant, err := h.client.LookupTenant(ctx, subdomain)
	if err != nil {
		log.Printf("manifest: tenant lookup failed: %v", err)
		return ""
	}
	if tenant == nil {
		return ""
	}
	return strings.TrimSpace(tenant.SchoolName)
}

// ServiceWorker serves /sw.js from the root with Cache-Control: no-cache and the build version baked into its cache name.
func (h *ManifestHandler) ServiceWorker(c *fiber.Ctx) error {
	raw, err := os.ReadFile(h.swPath)
	if err != nil {
		return c.SendStatus(http.StatusNotFound)
	}
	ver := BuildVersion
	if envVer := strings.TrimSpace(os.Getenv("BUILD_VERSION")); envVer != "" {
		ver = envVer
	}
	body := strings.ReplaceAll(string(raw), "__BUILD_VERSION__", ver)
	c.Set(fiber.HeaderContentType, "application/javascript; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return c.SendString(body)
}

// Offline renders the generic offline fallback page in the user's skool_lang.
func (h *ManifestHandler) Offline(c *fiber.Ctx) error {
	lang := normalizeManifestLang(c.Cookies("skool_lang", "en"))
	return Render(c, errorPages.Offline(lang))
}

func normalizeManifestLang(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "km") {
		return "km"
	}
	return "en"
}
