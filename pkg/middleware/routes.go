package middleware

import "strings"

// PublicRoutes contains endpoints that bypass JWT verification
var PublicRoutes = []string{
	"/api/v1/auth/login",
	"/api/v1/auth/refresh",
	"/api/v1/auth/forgot-password",
	"/api/v1/auth/reset-password",
	"/api/v1/auth/login-hint",
	"/api/v1/auth/parent-registration",
	"/api/v1/tenants/public",
	"/api/v1/admissions/public",
	"/api/v1/bulletins/public",
	"/api/v1/platform/maintenance/status",
	"/api/v1/platform/info",
	"/api/v1/assets/public",
	"/api/v1/health",
	"/api/v1/ready",
	"/storage",
	"/health",
	"/docs",
	"/swagger.json",
	"/openapi.json",
}

// IsPublicRoute checks if a request path should bypass JWT authentication
func IsPublicRoute(path string) bool {
	for _, publicPath := range PublicRoutes {
		if path == publicPath || strings.HasPrefix(path, publicPath+"/") {
			return true
		}
	}
	return false
}
