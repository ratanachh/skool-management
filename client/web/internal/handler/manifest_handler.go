package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/client"
	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/i18n"
	"github.com/ratanachh/skool-management/client/web/internal/session"
	errorPages "github.com/ratanachh/skool-management/client/web/views/pages/errors"
)

// BuildVersion may be set at build time with -ldflags. The BUILD_VERSION environment variable wins
// over it; with neither, the service worker's cache is named after a hash of the static files.
var BuildVersion = ""

// staticDir is where the server serves /static from, relative to the web client root.
const staticDir = "./static"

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

// ManifestHandler serves the per-school PWA manifest, root service worker, and offline fallback page.
type ManifestHandler struct {
	client       *client.GatewayClient
	swPath       string
	assetVersion string
}

// NewManifestHandler constructs a ManifestHandler using the given GatewayClient and the static
// files under ./static.
func NewManifestHandler(cli *client.GatewayClient) *ManifestHandler {
	return newManifestHandler(cli, staticDir)
}

func newManifestHandler(cli *client.GatewayClient, dir string) *ManifestHandler {
	version, err := staticAssetsVersion(dir)
	if err != nil {
		log.Printf("manifest: hashing static files failed: %v", err)
	}
	return &ManifestHandler{
		client:       cli,
		swPath:       filepath.Join(dir, "js", "sw.js"),
		assetVersion: version,
	}
}

// staticAssetsVersion hashes the path and content of every file under dir, so the service worker's
// cache name changes whenever a deploy changes any served static file, without deploy config.
func staticAssetsVersion(dir string) (string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("walk %s: %w", dir, err)
	}
	sort.Strings(paths)

	sum := sha256.New()
	for _, path := range paths {
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return "", fmt.Errorf("relative path of %s: %w", path, err)
		}
		if err := hashFile(sum, filepath.ToSlash(rel), path); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(sum.Sum(nil))[:16], nil
}

func hashFile(sum io.Writer, name string, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	// Name and size frame each file, so moving bytes between files changes the hash.
	if _, err := fmt.Fprintf(sum, "%s\x00%d\x00", name, info.Size()); err != nil {
		return fmt.Errorf("hash %s: %w", path, err)
	}
	if _, err := io.Copy(sum, f); err != nil {
		return fmt.Errorf("hash %s: %w", path, err)
	}
	return nil
}

// cacheVersion is the version baked into the service worker's cache name.
func (h *ManifestHandler) cacheVersion() string {
	if envVer := strings.TrimSpace(os.Getenv("BUILD_VERSION")); envVer != "" {
		return envVer
	}
	if v := strings.TrimSpace(BuildVersion); v != "" {
		return v
	}
	if h.assetVersion != "" {
		return h.assetVersion
	}
	return "dev"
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

// ServiceWorker serves /sw.js from the root with Cache-Control: no-cache and the cache version baked into its cache name.
func (h *ManifestHandler) ServiceWorker(c *fiber.Ctx) error {
	raw, err := os.ReadFile(h.swPath)
	if err != nil {
		return c.SendStatus(http.StatusNotFound)
	}
	body := strings.ReplaceAll(string(raw), "__BUILD_VERSION__", h.cacheVersion())
	c.Set(fiber.HeaderContentType, "application/javascript; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return c.SendString(body)
}

// Offline renders the generic offline fallback page. The service worker caches one copy per
// language with ?lang=, and otherwise the skool_lang cookie picks it.
func (h *ManifestHandler) Offline(c *fiber.Ctx) error {
	lang := c.Query("lang")
	if lang == "" {
		lang = c.Cookies("skool_lang", "en")
	}
	lang = normalizeManifestLang(lang)
	return Render(c, errorPages.Offline(lang))
}

func normalizeManifestLang(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "km") {
		return "km"
	}
	return "en"
}
