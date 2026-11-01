package main

import (
	"log"
	"time"

	"github.com/ratanachh/skool-management/pkg/serviceapp"

	"github.com/gofiber/fiber/v2"
	"github.com/ratanachh/skool-management/internal/finance/handler"
	"github.com/ratanachh/skool-management/internal/finance/infrastructure"
	"github.com/ratanachh/skool-management/internal/finance/service"
	financeMigrations "github.com/ratanachh/skool-management/migrations/finance"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/middleware"
)

// @title           Skool Finance Service API
// @version         1.0.0
// @description     School fee structures, automated invoicing, payment collection (offline & online-gateway recording), discounts/scholarships, and financial reporting.
// @host            localhost:8000
// @BasePath        /api/v1
// @schemes         http https
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and a valid JWT access token.

func main() {
	rt, err := serviceapp.Start(serviceapp.Options{
		Name:       "finance-service",
		Title:      "Skool Finance Service",
		Migrations: financeMigrations.MigrationFiles,
		Streams: []serviceapp.Stream{
			{Name: "FINANCE_EVENTS", Subjects: []string{"skool.finance.>"}},
		},
	})
	if err != nil {
		log.Fatalf("Failed to start finance-service: %v", err)
	}
	cfg := rt.Config

	// Initialize Repository, member-service Client & Services
	financeRepo, err := infrastructure.NewPostgresFinanceRepository(rt.DB.Pool)
	if err != nil {
		log.Fatalf("Failed to initialize PostgreSQL finance repository: %v", err)
	}

	memberSvcClient := memberclient.NewClient(cfg.Services.MemberService.TargetURL("member-service", 8084), rt.ServiceTokenSigner())

	feeSvc := service.NewFeeService(financeRepo, financeRepo, rt.Outbox)
	invoiceSvc := service.NewInvoiceService(financeRepo, memberSvcClient, financeRepo, rt.Outbox)
	paymentSvc := service.NewPaymentService(financeRepo, financeRepo, rt.Outbox)
	reportSvc := service.NewReportService(financeRepo)

	// Setup Fiber Web Server
	app := rt.NewServer(fiber.Config{
		AppName:      "Skool Finance Service",
		ServerHeader: "Skool-Finance/1.0",
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	})

	api := app.Group("/api/v1")

	// Everything below is tenant data: a request without a school stops here.
	api.Use(middleware.RequireTenant())

	// Register Fee Structure & Discount Route Handlers
	feeHandler := handler.NewFeeHTTPHandler(feeSvc)
	feeHandler.RegisterRoutes(api)

	// Register Invoice, Payment & Financial Reporting Route Handlers
	invoiceHandler := handler.NewInvoiceHTTPHandler(invoiceSvc, paymentSvc, reportSvc)
	invoiceHandler.RegisterRoutes(api)

	// Register Student & Parent Portal Route Handlers
	portalHandler := handler.NewPortalHTTPHandler(invoiceSvc, paymentSvc, memberSvcClient)
	portalHandler.RegisterRoutes(api)

	if err := rt.Serve(app); err != nil {
		log.Fatalf("finance-service stopped: %v", err)
	}
}
