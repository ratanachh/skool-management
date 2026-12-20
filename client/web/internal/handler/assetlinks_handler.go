package handler

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/config"
)

type assetLinkTarget struct {
	Namespace              string   `json:"namespace"`
	PackageName            string   `json:"package_name"`
	SHA256CertFingerprints []string `json:"sha256_cert_fingerprints"`
}

type assetLinkStatement struct {
	Relation []string        `json:"relation"`
	Target   assetLinkTarget `json:"target"`
}

// AssetLinksHandler serves /.well-known/assetlinks.json for Android TWA domain verification.
type AssetLinksHandler struct {
	packageName  string
	fingerprints []string
}

// NewAssetLinksHandler constructs an AssetLinksHandler from cfg.
func NewAssetLinksHandler(cfg *config.Config) *AssetLinksHandler {
	if cfg == nil {
		return &AssetLinksHandler{}
	}
	return &AssetLinksHandler{
		packageName:  strings.TrimSpace(cfg.TWAPackageName),
		fingerprints: parseFingerprints(cfg.TWASigningFingerprint),
	}
}

func parseFingerprints(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// SetupRoutes registers /.well-known/assetlinks.json on the root router.
func (h *AssetLinksHandler) SetupRoutes(router fiber.Router) {
	router.Get("/.well-known/assetlinks.json", h.AssetLinks)
}

// AssetLinks serves Digital Asset Links JSON when both TWA_PACKAGE_NAME and TWA_SHA256_FINGERPRINT
// are configured, and returns 404 when either is unset.
func (h *AssetLinksHandler) AssetLinks(c *fiber.Ctx) error {
	if h.packageName == "" || len(h.fingerprints) == 0 {
		return c.SendStatus(http.StatusNotFound)
	}

	statements := []assetLinkStatement{
		{
			Relation: []string{"delegate_permission/common.handle_all_urls"},
			Target: assetLinkTarget{
				Namespace:              "android_app",
				PackageName:            h.packageName,
				SHA256CertFingerprints: h.fingerprints,
			},
		},
	}

	payload, err := json.Marshal(statements)
	if err != nil {
		return c.SendStatus(http.StatusInternalServerError)
	}

	c.Set(fiber.HeaderContentType, "application/json; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return c.Send(payload)
}
