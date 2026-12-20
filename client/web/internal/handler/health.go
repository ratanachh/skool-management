package handler

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// DefaultPort is the port the web client listens on when PORT is empty.
const DefaultPort = "3000"

// ListenAddr returns the address the web client listens on for the PORT value port:
// ":3000" when it is empty, otherwise ":<port>" when it is a number from 1 to 65535.
func ListenAddr(port string) (string, error) {
	port = strings.TrimSpace(port)
	if port == "" {
		return ":" + DefaultPort, nil
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("PORT must be a number from 1 to 65535, got %q", port)
	}
	return ":" + strconv.Itoa(n), nil
}

// SetupHealthRoute adds GET /health. Register it before static files, the gateway proxy, auth and
// every page: it needs no session, tenant or gateway, and must not be rate-limited or cached.
func SetupHealthRoute(app *fiber.App) {
	app.Get("/health", Health)
}

// Health answers 200 while the web client is up.
//
//	@Summary		Web client liveness
//	@Description	Answers 200 while the web client process serves requests. Calls no gateway and needs no session.
//	@Tags			Health
//	@Produce		json
//	@Success		200	{object}	map[string]string
//	@Router			/health [get]
func Health(c *fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(fiber.Map{"status": "ok"})
}
