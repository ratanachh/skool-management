package handler_test

import (
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/asset/handler"
	"github.com/ratanachh/skool-management/pkg/servicetoken"
	"github.com/ratanachh/skool-management/pkg/servicetoken/servicetokentest"
	"github.com/valyala/fasthttp"
)

func signedIdentity(t *testing.T, signer *servicetoken.IdentitySigner, audience string, userID string) string {
	t.Helper()
	token, err := signer.SignIdentity(audience, servicetoken.Identity{UserID: userID, TenantID: "tenant_abc", ClientIP: "203.0.113.7"})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// Only an upload the gateway vouches for may carry a file-sized body; a download may take longer to send.
func TestRequestLimits(t *testing.T) {
	t.Parallel()
	const uploadLimit = 4 << 20
	limits := handler.RequestLimits(uploadLimit, servicetokentest.Verifier("asset-service"))
	user := signedIdentity(t, servicetokentest.Signer(), "asset-service", "user_1")
	anonymous := signedIdentity(t, servicetokentest.Signer(), "asset-service", "")
	forged := signedIdentity(t, servicetokentest.ForeignSigner(), "asset-service", "user_1")
	otherAudience := signedIdentity(t, servicetokentest.Signer(), "member-service", "user_1")
	tests := []struct {
		name      string
		method    string
		uri       string
		assertion string
		wantBody  int
		wantRead  time.Duration
		wantWrite time.Duration
	}{
		{name: "upload vouched for by the gateway", method: "POST", uri: "/api/v1/assets/upload", assertion: user, wantBody: uploadLimit, wantRead: handler.UploadReadTimeout},
		{name: "upload path in another case with a slash", method: "POST", uri: "/API/v1/Assets/Upload/?x=1", assertion: user, wantBody: uploadLimit, wantRead: handler.UploadReadTimeout},
		{name: "upload without an assertion", method: "POST", uri: "/api/v1/assets/upload", wantBody: handler.DefaultBodyLimit},
		{name: "upload with an anonymous assertion", method: "POST", uri: "/api/v1/assets/upload", assertion: anonymous, wantBody: handler.DefaultBodyLimit},
		{name: "upload with an assertion not signed by the gateway", method: "POST", uri: "/api/v1/assets/upload", assertion: forged, wantBody: handler.DefaultBodyLimit},
		{name: "upload with an assertion for another service", method: "POST", uri: "/api/v1/assets/upload", assertion: otherAudience, wantBody: handler.DefaultBodyLimit},
		{name: "other post", method: "POST", uri: "/api/v1/assets/upload/presign", assertion: user, wantBody: handler.DefaultBodyLimit},
		{name: "put to the upload path", method: "PUT", uri: "/api/v1/assets/upload", assertion: user, wantBody: handler.DefaultBodyLimit},
		{name: "public download", method: "GET", uri: "/api/v1/assets/public/tenant_abc/logo.png", wantBody: handler.DefaultBodyLimit, wantWrite: handler.AssetWriteTimeout},
		{name: "private head in another case", method: "HEAD", uri: "/api/v1/ASSETS/private/tenant_abc/a.pdf", wantBody: handler.DefaultBodyLimit, wantWrite: handler.AssetWriteTimeout},
		{name: "encoded download path", method: "GET", uri: "/api/v1/assets/%70ublic/x.png", wantBody: handler.DefaultBodyLimit, wantWrite: handler.AssetWriteTimeout},
		{name: "delete", method: "DELETE", uri: "/api/v1/assets/tenant_abc/a.pdf", wantBody: handler.DefaultBodyLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var header fasthttp.RequestHeader
			header.SetMethod(tt.method)
			header.SetRequestURI(tt.uri)
			if tt.assertion != "" {
				header.Set(servicetoken.GatewayHeader, tt.assertion)
			}
			got := limits(&header)
			if got.MaxRequestBodySize != tt.wantBody || got.ReadTimeout != tt.wantRead || got.WriteTimeout != tt.wantWrite {
				t.Errorf("granted body %d, read %s, write %s; want %d, %s, %s",
					got.MaxRequestBodySize, got.ReadTimeout, got.WriteTimeout, tt.wantBody, tt.wantRead, tt.wantWrite)
			}
		})
	}
}

// A verifier that panics leaves the request with the default limit instead of ending the process.
func TestRequestLimits_PanicGivesTheDefault(t *testing.T) {
	t.Parallel()
	limits := handler.RequestLimits(4<<20, panickingVerifier{})
	var header fasthttp.RequestHeader
	header.SetMethod("POST")
	header.SetRequestURI("/api/v1/assets/upload")
	header.Set(servicetoken.GatewayHeader, "x")
	if got := limits(&header); got.MaxRequestBodySize != handler.DefaultBodyLimit {
		t.Errorf("granted %d, want the default", got.MaxRequestBodySize)
	}
}

type panickingVerifier struct{}

func (panickingVerifier) VerifyIdentity(string) (*servicetoken.Claims, error) { panic("boom") }
