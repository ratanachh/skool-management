// Package memberclienttest provides a fake member-service for tests of services that call it
// through pkg/memberclient. The fake enforces what the real one does: requests must target
// /api/v1/internal and carry a valid service token, and the tenant comes from that token.
package memberclienttest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
)

// Caller is the calling service NewClient signs as, and the only one NewServer trusts.
const Caller = "test-service"

const internalPrefix = "/api/v1/internal"

type tenantKey struct{}

// TenantID returns the tenant from the verified service token of a request served by NewServer.
func TenantID(r *http.Request) string {
	tenantID, _ := r.Context().Value(tenantKey{}).(string)
	return tenantID
}

// NewServer starts a fake member-service. Requests outside /api/v1/internal get 404 and requests
// without a valid service token get 401; the rest reach handler with the internal prefix stripped
// from r.URL.Path (e.g. "/students/authorized") and the token's tenant available via TenantID.
func NewServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	verifier := servicetokentest.ServiceVerifier("member-service", Caller)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, ok := strings.CutPrefix(r.URL.Path, internalPrefix)
		if !ok {
			http.NotFound(w, r)
			return
		}
		claims, err := verifier.Verify(r.Header.Get(servicetoken.Header))
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		r.URL.Path = path
		handler(w, r.WithContext(context.WithValue(r.Context(), tenantKey{}, claims.TenantID)))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// NewClient builds a memberclient.Client for baseURL that signs its calls as Caller.
func NewClient(baseURL string) *memberclient.Client {
	return memberclient.NewClient(baseURL, servicetokentest.ServiceSigner(Caller))
}
