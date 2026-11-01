package gateway

import (
	"slices"
	"strings"

	"github.com/ratanachh/skool-management/pkg/config"
)

// allowedOrigins builds the browser origins allowed to call the API: the ones in
// CORS_ALLOWED_ORIGINS, or just the web client when that isn't set. Everything else is refused.
// Requests carry bearer tokens rather than cookies, so credentialed CORS isn't needed.
func allowedOrigins(web config.WebConfig) func(origin string) bool {
	configured := web.AllowedOrigins
	if strings.TrimSpace(configured) == "" {
		configured = web.BaseURL
	}
	var origins []string
	for origin := range strings.SplitSeq(configured, ",") {
		if origin = normalizeOrigin(origin); origin != "" {
			origins = append(origins, origin)
		}
	}
	return func(origin string) bool {
		return slices.Contains(origins, normalizeOrigin(origin))
	}
}

func normalizeOrigin(origin string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(origin), "/"))
}

// trustedProxies parses the comma-separated addresses allowed to report a client's IP.
func trustedProxies(configured string) []string {
	var proxies []string
	for proxy := range strings.SplitSeq(configured, ",") {
		if proxy = strings.TrimSpace(proxy); proxy != "" {
			proxies = append(proxies, proxy)
		}
	}
	return proxies
}
