package zitadel_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

// writeTestMachineKey writes a machine key file in the shape Zitadel's
// ZITADEL_FIRSTINSTANCE_MACHINEKEYPATH actually produces (see serviceaccount.go's
// machineKeyFile doc comment), backed by a freshly generated RSA key, and returns its path.
func writeTestMachineKey(t *testing.T) (path string, pub *rsa.PublicKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("failed to generate RSA key: %v", err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	body, _ := json.Marshal(map[string]string{
		"type":   "serviceaccount",
		"keyId":  "key-1",
		"key":    string(pemKey),
		"userId": "user-1",
	})
	path = filepath.Join(t.TempDir(), "machine-key.json")
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("failed to write test machine key: %v", err)
	}
	return path, &key.PublicKey
}

// Regression guard for the "invalid_grant: invalid assertion" bug found this session,
// immediately after fixing the "Instance not found" Host-header bug: once requests correctly
// reach the right instance via a Host-header override, Zitadel separately validates the JWT
// assertion's "aud" claim against its own registered domain — which is hostHeader, not baseURL,
// whenever a docker-network address and the registered ExternalDomain differ. Confirms the
// audience claim is corrected to scheme+hostHeader+baseURL's port, not left as the raw baseURL.
func TestServiceAccountTokenSource_AudienceUsesHostHeaderNotBaseURL(t *testing.T) {
	t.Parallel()

	keyPath, pub := writeTestMachineKey(t)

	var gotAudience, gotHost string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHost = r.Host
		_ = r.ParseForm()
		assertion := r.FormValue("assertion")
		claims := jwt.MapClaims{}
		_, err := jwt.ParseWithClaims(assertion, claims, func(t *jwt.Token) (any, error) {
			return pub, nil
		})
		if err != nil {
			t.Errorf("failed to parse/verify JWT assertion: %v", err)
		}
		if aud, ok := claims["aud"].([]any); ok && len(aud) > 0 {
			gotAudience, _ = aud[0].(string)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3600,"token_type":"Bearer"}`))
	}))
	defer server.Close()

	// server.URL is something like "http://127.0.0.1:54321" — stand-in for a docker-network
	// address like "http://zitadel-api:8080" that doesn't match the registered ExternalDomain.
	source := zitadel.NewServiceAccountTokenSource(server.URL, keyPath, "localhost")
	if _, err := source.Token(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if gotHost != "localhost" {
		t.Errorf("Host header = %q, want %q", gotHost, "localhost")
	}

	wantAudience := "http://localhost"
	if gotAudience != wantAudience {
		t.Errorf("aud claim = %q, want %q (should match scheme + hostHeader, not dial port)", gotAudience, wantAudience)
	}
}

func TestServiceAccountTokenSource_ResponseReadsAreBoundedAndChecked(t *testing.T) {
	t.Parallel()

	tokenJSON := `{"access_token":"tok","expires_in":3600}`
	tests := []struct {
		name    string
		srv     func(t *testing.T) *httptest.Server
		wantErr error  // nil: the call must succeed unless wantMsg is set
		wantMsg string // a part the error message must hold
	}{
		{name: "a normal body", srv: func(t *testing.T) *httptest.Server {
			return answeringServer(t, http.StatusOK, tokenJSON)
		}},
		{name: "a body over the limit", wantErr: zitadel.ErrResponseTooLarge, srv: func(t *testing.T) *httptest.Server {
			return answeringServer(t, http.StatusOK, padded(tokenJSON, zitadel.MaxTokenResponseBytes+1))
		}},
		{name: "a body cut mid-read", wantErr: io.ErrUnexpectedEOF, srv: func(t *testing.T) *httptest.Server {
			return shortBodyServer(t, http.StatusOK, tokenJSON)
		}},
		{name: "an error body cut mid-read", wantErr: io.ErrUnexpectedEOF, srv: func(t *testing.T) *httptest.Server {
			return shortBodyServer(t, http.StatusUnauthorized, `{"error":"invalid_client"}`)
		}},
		{name: "a long error body is truncated in the message", wantMsg: "…(truncated)", srv: func(t *testing.T) *httptest.Server {
			return answeringServer(t, http.StatusBadGateway, strings.Repeat("x", 64*zitadel.MaxErrorBodyBytes))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			keyPath, _ := writeTestMachineKey(t)
			token, err := zitadel.NewServiceAccountTokenSource(tt.srv(t).URL, keyPath, "").Token(context.Background())
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
			case tt.wantMsg != "":
				if err == nil || !strings.Contains(err.Error(), tt.wantMsg) || len(err.Error()) > zitadel.MaxErrorBodyBytes+512 {
					t.Fatalf("err = %.200v, want it cut near %d bytes and marked", err, zitadel.MaxErrorBodyBytes)
				}
			default:
				if err != nil || token != "tok" {
					t.Fatalf("got %q, %v; want tok", token, err)
				}
			}
		})
	}
}
