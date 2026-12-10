package zitadel

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// machineKeyFile mirrors the JSON shape Zitadel writes at ZITADEL_FIRSTINSTANCE_MACHINEKEYPATH
// (confirmed via official docs example: zitadel start-from-init with
// ZITADEL_FIRSTINSTANCE_ORG_MACHINE_MACHINEKEY_TYPE=1 writes this file; cmd/bootstrap-service
// reads the same file, created by the same ZITADEL_FIRSTINSTANCE_* bootstrap). Field names match
// Zitadel's standard service-account key export format used by its own SDKs/Terraform provider.
type machineKeyFile struct {
	Type   string `json:"type"`
	KeyID  string `json:"keyId"`
	Key    string `json:"key"` // PEM-encoded RSA private key
	UserID string `json:"userId"`
}

// ServiceAccountTokenSource mints and caches access tokens for pkg/zitadel.Client's admin-API
// calls (sessions, user provisioning) via the OAuth2 JWT-Bearer assertion grant (RFC 7523),
// re-signing a fresh assertion from the on-disk machine key whenever the cached token is close
// to expiring — Zitadel's access tokens are short-lived (~1h), so a long-running service like
// auth-service cannot use a single static token the way cmd/bootstrap-service's one-shot run
// could.
type ServiceAccountTokenSource struct {
	baseURL        string
	hostHeader     string
	machineKeyPath string
	httpClient     *http.Client

	mu          sync.Mutex
	cachedToken string
	expiresAt   time.Time
}

// NewServiceAccountTokenSource builds a token source for the machine key file written to
// machineKeyPath (see deployments/docker-compose.yml's zitadel-api service and
// cmd/bootstrap-service). hostHeader, if non-empty, overrides the HTTP Host header on the token
// request — see NewClient's doc comment and transport.go for why — and is also used to correct
// the JWT assertion's audience claim (see mint()'s doc comment: Zitadel validates that claim
// against its own registered identity, which is hostHeader, not baseURL, whenever the two
// differ).
func NewServiceAccountTokenSource(baseURL string, machineKeyPath string, hostHeader string) *ServiceAccountTokenSource {
	return &ServiceAccountTokenSource{
		baseURL:        strings.TrimRight(baseURL, "/"),
		hostHeader:     hostHeader,
		machineKeyPath: machineKeyPath,
		httpClient:     newHTTPClient(10*time.Second, hostHeader),
	}
}

// audience returns the value Zitadel expects in the JWT-bearer assertion's "aud" claim: its own
// registered domain, not whatever docker-network address baseURL actually dials. Verified against a live instance — once the Host-header-override fix (see transport.go) resolved the
// outer "Instance not found" error, minting still failed with "invalid_grant: invalid assertion"
// until the audience was corrected the same way. When hostHeader is unset, baseURL and the
// instance's registered domain are assumed to already match (e.g. a local, non-docker run
// hitting "http://localhost:8090" directly), so the claim is left as baseURL unchanged.
func (s *ServiceAccountTokenSource) audience() string {
	if s.hostHeader == "" {
		return s.baseURL
	}
	u, err := url.Parse(s.baseURL)
	if err != nil {
		return s.baseURL
	}
	u.Host = s.hostHeader
	return u.String()
}

// Token returns a currently-valid access token, minting a fresh one if the cached token is
// absent or within 60 seconds of expiring.
func (s *ServiceAccountTokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cachedToken != "" && time.Now().Before(s.expiresAt) {
		return s.cachedToken, nil
	}

	token, expiresIn, err := s.mint(ctx)
	if err != nil {
		return "", err
	}

	s.cachedToken = token
	s.expiresAt = time.Now().Add(time.Duration(expiresIn)*time.Second - 60*time.Second)
	return token, nil
}

func (s *ServiceAccountTokenSource) mint(ctx context.Context) (token string, expiresIn int64, err error) {
	raw, err := readMachineKeyFile(s.machineKeyPath)
	if err != nil {
		return "", 0, err
	}

	privKey, err := parseRSAPrivateKey(raw.Key)
	if err != nil {
		return "", 0, err
	}

	now := time.Now()
	claims := jwt.RegisteredClaims{
		Issuer:    raw.UserID,
		Subject:   raw.UserID,
		Audience:  jwt.ClaimStrings{s.audience()},
		ExpiresAt: jwt.NewNumericDate(now.Add(1 * time.Hour)),
		IssuedAt:  jwt.NewNumericDate(now),
	}
	jwtToken := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	jwtToken.Header["kid"] = raw.KeyID
	assertion, err := jwtToken.SignedString(privKey)
	if err != nil {
		return "", 0, fmt.Errorf("failed to sign JWT assertion: %w", err)
	}

	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", assertion)
	form.Set("scope", "openid urn:zitadel:iam:org:project:id:zitadel:aud")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/oauth/v2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("failed to call zitadel token endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, err := ReadErrorBody(resp.Body)
		if err != nil {
			return "", 0, fmt.Errorf("jwt-bearer token request failed (status %d): %w", resp.StatusCode, err)
		}
		return "", 0, fmt.Errorf("jwt-bearer token request failed (status %d): %s", resp.StatusCode, msg)
	}
	body, err := ReadResponseBody(resp.Body, MaxTokenResponseBytes)
	if err != nil {
		return "", 0, fmt.Errorf("failed to read jwt-bearer token response: %w", err)
	}

	var result struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", 0, fmt.Errorf("failed to decode token response: %w", err)
	}
	if result.ExpiresIn <= 0 {
		result.ExpiresIn = 3600 // Zitadel's documented default access token lifetime.
	}
	return result.AccessToken, result.ExpiresIn, nil
}

// MachineKeyUserID reads the machine key file's userId field — e.g. so cmd/bootstrap-service can
// grant the service account roles (like IAM_LOGIN_CLIENT) by its own user ID without duplicating
// the file-reading logic.
func MachineKeyUserID(path string) (string, error) {
	key, err := readMachineKeyFile(path)
	if err != nil {
		return "", err
	}
	return key.UserID, nil
}

func readMachineKeyFile(path string) (*machineKeyFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read machine key file %s: %w", path, err)
	}
	var key machineKeyFile
	if err := json.Unmarshal(raw, &key); err != nil {
		return nil, fmt.Errorf("failed to parse machine key file: %w", err)
	}
	return &key, nil
}

func parseRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("machine key file's \"key\" field is not valid PEM")
	}
	if privKey, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return privKey, nil
	}
	// Some exports use PKCS8 instead of PKCS1 — try that before giving up.
	pk8, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse RSA private key (tried PKCS1 and PKCS8): %w", err)
	}
	rsaKey, ok := pk8.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("machine key file's private key is not RSA")
	}
	return rsaKey, nil
}
