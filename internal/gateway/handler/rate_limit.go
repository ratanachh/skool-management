package handler

import (
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/ratanachh/skool-management/pkg/response"
)

// PasswordResetWindow is the window for the per-IP limits on the public password-reset routes.
const PasswordResetWindow = 15 * time.Minute

const (
	ForgotPasswordMaxPerWindow     = 5
	ResetPasswordMaxPerWindow      = 10
	MFACodeMaxPerWindow            = 20
	ParentRegistrationMaxPerWindow = 5
)

// RegisterPasswordResetRateLimits throttles the public password-reset routes per client IP before
// they are proxied to auth-service. It must run at the gateway: behind it, auth-service only ever
// sees the gateway's own IP. Limits are in-memory, so each gateway replica counts separately.
func RegisterPasswordResetRateLimits(router fiber.Router) {
	router.Post("/auth/forgot-password", perIPLimiter(ForgotPasswordMaxPerWindow, "Too many password reset requests, please try again later"))
	router.Post("/auth/reset-password", perIPLimiter(ResetPasswordMaxPerWindow, "Too many password reset attempts, please try again later"))
	router.Post("/auth/login/mfa", perIPLimiter(MFACodeMaxPerWindow, "Too many sign-in attempts, please try again later"))
	router.Post("/auth/parent-registration", perIPLimiter(ParentRegistrationMaxPerWindow, "Too many registration requests, please try again later"))
	router.Post("/auth/parent-registration/confirm", perIPLimiter(ResetPasswordMaxPerWindow, "Too many registration attempts, please try again later"))
}

func perIPLimiter(max int, message string) fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        max,
		Expiration: PasswordResetWindow,
		KeyGenerator: func(c *fiber.Ctx) string {
			return c.IP()
		},
		LimitReached: func(c *fiber.Ctx) error {
			return response.Error(c, fiber.StatusTooManyRequests, message)
		},
	})
}
