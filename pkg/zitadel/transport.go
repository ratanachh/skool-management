package zitadel

import (
	"net/http"
	"time"
)

// hostOverrideTransport rewrites the Host header on every outgoing request to a fixed value
// while leaving the actual TCP dial target (determined by the request URL) untouched.
//
// This exists because Zitadel's instance-resolution middleware matches an incoming request
// against the instance's registered ExternalDomain by HTTP Host header — not by whatever
// docker-network hostname was actually used to reach the container. Confirmed empirically this
// session: renaming the Zitadel service from "zitadel" to "zitadel-api" in docker-compose.yml
// broke every internal caller with "Instance not found", even on a freshly bootstrapped instance
// with identical config and even when a throwaway container was named exactly "zitadel" again —
// a fresh instance's projections.instance_domains table only ever contains the literal
// ZITADEL_EXTERNALDOMAIN value (here "localhost") plus an auto-generated "<slug>.localhost"
// subdomain, never the caller's own hostname. This matches Zitadel's own official reference
// compose (github.com/zitadel/zitadel/deploy/compose/docker-compose.yml), which sets this exact
// Host-header override on its login container via CUSTOM_REQUEST_HEADERS — confirming this is
// the intended pattern, not a workaround.
type hostOverrideTransport struct {
	host string
	base http.RoundTripper
}

func (t *hostOverrideTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Host = t.host
	return t.base.RoundTrip(req)
}

// newHTTPClient builds an *http.Client with the given timeout, optionally rewriting the Host
// header of every outgoing request to hostHeader. An empty hostHeader leaves the client's
// default behavior (Host header matches the request URL) untouched — the right choice whenever
// the caller's network hostname already matches Zitadel's registered ExternalDomain.
func newHTTPClient(timeout time.Duration, hostHeader string) *http.Client {
	c := &http.Client{Timeout: timeout}
	if hostHeader != "" {
		c.Transport = &hostOverrideTransport{host: hostHeader, base: http.DefaultTransport}
	}
	return c
}
