package main

import (
	"context"
	"fmt"
	"log"
	"os/signal"
	"syscall"

	"github.com/ratanachh/skool-management/internal/gateway"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// @title           Skool Management API
// @version         1.0.0
// @description     Microservices API Gateway for Web & Mobile Clients. Any route can answer 413 when the request body is too large for its caller or route or has too many values, and 415 when the body is not application/json (multipart/form-data for the asset upload) or is compressed (any Content-Encoding other than identity).
// @termsOfService  https://skoolsaas.com/terms

// @contact.name    Skool Platform Support
// @contact.email   support@skoolsaas.com

// @license.name    Apache 2.0
// @license.url     http://www.apache.org/licenses/LICENSE-2.0.html

// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https

// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	cfg, err := config.LoadConfig("api-gateway")
	if err != nil {
		log.Fatalf("Failed to load gateway config: %v", err)
	}

	logger.InitLogger(cfg.AppEnv)
	logger.Info("Starting Skool API Gateway",
		zap.Int("port", cfg.Port),
		zap.String("env", cfg.AppEnv),
	)

	server := gateway.NewGatewayServer(cfg)
	app := server.SetupRoutes()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go server.WatchPermissionChanges(ctx, cfg.NATS.URL)
	go server.WatchTenantStatusChanges(ctx, cfg.NATS.URL)
	if err := gateway.Serve(ctx, app, fmt.Sprintf(":%d", cfg.Port)); err != nil {
		log.Fatalf("API Gateway exited with error: %v", err)
	}
}
