package main

import (
	"log"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/asset/handler"
	"github.com/ratanachh/skool-management/internal/asset/infrastructure"
	"github.com/ratanachh/skool-management/internal/asset/service"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/serviceapp"
)

// @title           Skool Asset Service API
// @version         1.0.0
// @description     Tenant-isolated file storage: direct uploads, public and private downloads, pre-signed upload and download URLs. Reached only through the API gateway.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

const (
	defaultPublicBucket  = "skool-public"
	defaultPrivateBucket = "skool-private"
)

func main() {
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:      "asset-service",
		Title:     "Skool Asset Service",
		Stateless: true,
	})
	if err != nil {
		log.Fatalf("Failed to start asset-service: %v", err)
	}
	cfg := rt.Config

	store, err := infrastructure.NewObjectStore(cfg.Storage)
	if err != nil {
		log.Fatalf("Failed to start asset-service: %v", err)
	}
	publicBucket := cfg.Storage.PublicBucket
	if publicBucket == "" {
		publicBucket = defaultPublicBucket
	}
	privateBucket := cfg.Storage.PrivateBucket
	if privateBucket == "" {
		privateBucket = defaultPrivateBucket
	}
	// The platform's upload settings, read from tenant-service with asset-service's own service token.
	// It may read only those settings there (see internal/platform/handler).
	policies := platformclient.NewClient(cfg.Services.TenantService.TargetURL("tenant-service", 8082), rt.ServiceTokenSigner())
	assets := service.NewAssetService(store, service.AssetServiceConfig{
		PublicBucket:       publicBucket,
		PrivateBucket:      privateBucket,
		PresignedTTL:       cfg.Storage.PresignedTTL,
		MaxSmallUploadSize: cfg.Storage.MaxSmallUploadSize,
		MaxLargeUploadSize: cfg.Storage.MaxLargeUploadSize,
		UploadRules:        infrastructure.NewUploadPolicy(policies),
	})

	app := rt.NewServer(fiber.Config{
		AppName: "Skool Asset Service",
		// No ServerHeader: the gateway's own is sent, as when it served these routes itself.
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
	},
		serviceapp.WithMultipart(handler.IsAssetUpload),
		serviceapp.WithRequestLimits(handler.RequestLimits(cfg.Storage.MaxSmallUploadSize, rt.GatewayIdentityVerifier())),
	)
	handler.NewAssetHandler(assets, handler.WithPresignedRoutes(cfg.Storage.EnablePresignedRoutes)).RegisterRoutes(app.Group("/api/v1"))

	if err := rt.Serve(app); err != nil {
		log.Fatalf("asset-service stopped: %v", err)
	}
}
