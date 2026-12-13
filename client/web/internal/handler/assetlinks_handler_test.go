package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/client/web/internal/config"
	"github.com/ratanachh/skool-management/client/web/internal/handler"
)

type assetLinkResp struct {
	Relation []string `json:"relation"`
	Target   struct {
		Namespace              string   `json:"namespace"`
		PackageName            string   `json:"package_name"`
		SHA256CertFingerprints []string `json:"sha256_cert_fingerprints"`
	} `json:"target"`
}

func TestAssetLinksHandler(t *testing.T) {
	t.Parallel()

	const sampleFP = "14:6D:E9:83:C5:73:06:50:D8:EE:B9:95:2F:34:FC:64:16:A0:83:42:E6:1D:BE:A8:8A:04:96:B2:3F:CF:44:E5"
	const secondFP = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"

	tests := []struct {
		name             string
		cfg              *config.Config
		wantStatus       int
		wantPackage      string
		wantFingerprints []string
	}{
		{
			name:       "nil config returns 404",
			cfg:        nil,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "unset env returns 404",
			cfg:        &config.Config{},
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "only package name set returns 404",
			cfg:        &config.Config{TWAPackageName: "com.skool.app"},
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "only fingerprint set returns 404",
			cfg:        &config.Config{TWASigningFingerprint: sampleFP},
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "whitespace only returns 404",
			cfg:        &config.Config{TWAPackageName: "  ", TWASigningFingerprint: " , "},
			wantStatus: http.StatusNotFound,
		},
		{
			name:             "single fingerprint returns 200 assetlinks json",
			cfg:              &config.Config{TWAPackageName: " com.skool.app ", TWASigningFingerprint: " " + sampleFP + " "},
			wantStatus:       http.StatusOK,
			wantPackage:      "com.skool.app",
			wantFingerprints: []string{sampleFP},
		},
		{
			name:             "multiple comma-separated fingerprints",
			cfg:              &config.Config{TWAPackageName: "com.skool.app", TWASigningFingerprint: sampleFP + " , " + secondFP + ","},
			wantStatus:       http.StatusOK,
			wantPackage:      "com.skool.app",
			wantFingerprints: []string{sampleFP, secondFP},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			app := fiber.New()
			handler.NewAssetLinksHandler(tt.cfg).SetupRoutes(app)

			req := httptest.NewRequest(http.MethodGet, "/.well-known/assetlinks.json", nil)
			res, err := app.Test(req)
			if err != nil {
				t.Fatalf("GET /.well-known/assetlinks.json: %v", err)
			}
			defer res.Body.Close()

			if res.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", res.StatusCode, tt.wantStatus)
			}
			if tt.wantStatus != http.StatusOK {
				return
			}

			if ct := res.Header.Get(fiber.HeaderContentType); !strings.Contains(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json", ct)
			}
			if cc := res.Header.Get(fiber.HeaderCacheControl); cc != "no-cache" {
				t.Fatalf("Cache-Control = %q, want no-cache", cc)
			}

			var got []assetLinkResp
			if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
				t.Fatalf("decode assetlinks.json: %v", err)
			}
			if len(got) != 1 {
				t.Fatalf("len(statements) = %d, want 1", len(got))
			}
			if !reflect.DeepEqual(got[0].Relation, []string{"delegate_permission/common.handle_all_urls"}) {
				t.Fatalf("relation = %v", got[0].Relation)
			}
			if got[0].Target.Namespace != "android_app" {
				t.Fatalf("namespace = %q, want android_app", got[0].Target.Namespace)
			}
			if got[0].Target.PackageName != tt.wantPackage {
				t.Fatalf("package_name = %q, want %q", got[0].Target.PackageName, tt.wantPackage)
			}
			if !reflect.DeepEqual(got[0].Target.SHA256CertFingerprints, tt.wantFingerprints) {
				t.Fatalf("fingerprints = %v, want %v", got[0].Target.SHA256CertFingerprints, tt.wantFingerprints)
			}
		})
	}
}
