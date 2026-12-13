// Package zitadel is a minimal client for the pieces of the Zitadel v2 API this codebase needs:
// authenticating a user by username/password from a backend (no browser redirect) and
// provisioning users with tenant metadata. It satisfies
// internal/auth/service.IdentityClient (see pkg/iamclaims for the shared, IdP-neutral
// claim/token-response types). The interface is provider-agnostic so a future provider swap stays
// a constructor-level change only.
//
// Zitadel has no OAuth2 Resource Owner Password Credentials (ROPC) grant — it is intentionally
// unsupported (verified against a live v4.19.4 instance: the token endpoint returns
// "unsupported_grant_type"/"password not supported"). The documented backend-driven equivalent
// is a five-step dance implemented by LoginDirectGrant below:
//  1. Mint a PKCE verifier/challenge and hit /oauth/v2/authorize to obtain a pending authRequestId
//     (the app must be configured with a custom Login UI base URI in Zitadel so this redirects
//     there instead of Zitadel's own login page — we never follow that redirect, just read the
//     authRequestId off it).
//  2. POST /v2/sessions with a loginName check.
//  3. PATCH /v2/sessions/{id} adding a password check.
//  4. POST /v2/oidc/auth_requests/{authRequestId} to finalize that pending request with the now
//     fully-checked session, which returns a callbackUrl containing a standard authorization code.
//  5. POST /oauth/v2/token with grant_type=authorization_code to exchange that code for tokens.
//
// This sequence is grounded in Zitadel's official docs (session-service-create-session,
// login-ui/username-password, login-ui/oidc-standard, openidoauth/endpoints) but has not been
// exercised end-to-end against a live instance with a real configured Application in this
// session — the exact behavior of step 1 (whether /oauth/v2/authorize is reachable
// unauthenticated, and the precise shape of the redirect it issues) should be verified against a
// real Zitadel instance with a configured Application before this is trusted in production.
package zitadel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

// TokenSource provides a bearer token for Zitadel admin-API calls (sessions, user
// provisioning), refreshing it as needed. Satisfied by *ServiceAccountTokenSource; an unexported
// interface boundary would offer no testability benefit over an exported one here, so this one
// matches the repo's convention of exporting single-method interfaces at a consumer boundary.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Client talks to a single Zitadel instance/organization/project on behalf of this backend.
type Client struct {
	baseURL          string
	orgID            string
	projectID        string
	clientID         string
	redirectURI      string
	tokens           TokenSource // mints & caches short-lived tokens for admin-API calls; see serviceaccount.go.
	httpClient       *http.Client
	noRedirectClient *http.Client // identical to httpClient but never follows redirects, so the /oauth/v2/authorize call's Location header can be read directly.
}

// NewClient builds a Zitadel client. baseURL is the address this client actually dials (e.g.
// "http://zitadel-api:8080" over a docker network), orgID/projectID identify the organization
// and project the skool-backend Application lives under, clientID/redirectURI are that
// Application's OIDC client_id and registered redirect URI, tokens mints the short-lived
// service-user tokens used for admin-API calls (sessions, user provisioning) — Zitadel access
// tokens last ~1h, so a long-running Client needs a token source, not a single static token like
// a PAT — and hostHeader, if non-empty, overrides the HTTP Host header on every request
// (baseURL still controls where the request is actually dialed). Needed whenever baseURL's own
// hostname doesn't match Zitadel's registered ExternalDomain — see transport.go's doc comment
// for why that's the normal case for any docker-network address, verified against a live instance. Pass "" to leave the Host header as Go's default (matching the request URL).
func NewClient(baseURL string, orgID string, projectID string, clientID string, redirectURI string, tokens TokenSource, hostHeader string) *Client {
	base := strings.TrimRight(baseURL, "/")
	httpClient := newHTTPClient(10*time.Second, hostHeader)
	noRedirect := newHTTPClient(10*time.Second, hostHeader)
	noRedirect.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		baseURL:          base,
		orgID:            orgID,
		projectID:        projectID,
		clientID:         clientID,
		redirectURI:      redirectURI,
		tokens:           tokens,
		httpClient:       httpClient,
		noRedirectClient: noRedirect,
	}
}

// pkce holds a generated PKCE verifier/challenge pair for a single login attempt.
type pkce struct {
	verifier  string
	challenge string
}

func newPKCE() (*pkce, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("failed to generate PKCE verifier: %w", err)
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return &pkce{verifier: verifier, challenge: challenge}, nil
}

// LoginDirectGrant authenticates a user by username/password, implementing the five-step
// session-based flow described in the package doc comment (Zitadel has no direct ROPC grant).
func (c *Client) LoginDirectGrant(ctx context.Context, username string, password string) (*iamclaims.TokenResponse, error) {
	p, err := newPKCE()
	if err != nil {
		return nil, err
	}

	authRequestID, err := c.beginAuthRequest(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("failed to begin Zitadel auth request: %w", err)
	}

	sessionID, sessionToken, err := c.createSession(ctx, username)
	if err != nil {
		return nil, fmt.Errorf("zitadel authentication failed: %w", classifyLoginError(err))
	}

	sessionToken, err = c.checkPassword(ctx, sessionID, sessionToken, password)
	if err != nil {
		return nil, fmt.Errorf("zitadel authentication failed: %w", classifyLoginError(err))
	}

	code, err := c.finalizeAuthRequest(ctx, authRequestID, sessionID, sessionToken)
	if err != nil {
		return nil, fmt.Errorf("failed to finalize Zitadel auth request: %w", err)
	}

	return c.exchangeCode(ctx, code, p.verifier)
}

// classifyLoginError marks the failures that mean the credentials themselves were rejected, by
// Zitadel's error IDs (confirmed against a live v4.19.4 instance). Anything else stays unmarked,
// so an outage or a misconfiguration is never mistaken for a wrong password.
func classifyLoginError(err error) error {
	var apiErr *APIError
	if errors.Is(err, ErrUserNotFoundByEmail) || (errors.As(err, &apiErr) && (apiErr.ID == "COMMAND-3M0fs" || apiErr.ID == "QUERY-Dfbg2")) {
		// COMMAND-3M0fs: wrong password; QUERY-Dfbg2: no user with this login name.
		return fmt.Errorf("%w: %w", iamclaims.ErrInvalidCredentials, err)
	}
	return err
}

// beginAuthRequest starts a standard OIDC authorization_code+PKCE request and returns the
// pending authRequestId Zitadel assigns it, read off the redirect to the configured custom Login
// UI (we deliberately never follow that redirect).
func (c *Client) beginAuthRequest(ctx context.Context, p *pkce) (string, error) {
	q := url.Values{}
	q.Set("client_id", c.clientID)
	q.Set("redirect_uri", c.redirectURI)
	q.Set("response_type", "code")
	// offline_access is required for Zitadel to issue a refresh token at all — verified against a live instance: without it, /oauth/v2/token returns refresh_token="" even though the Application's grantTypes already includes
	// OIDC_GRANT_TYPE_REFRESH_TOKEN (that flag alone only permits the grant, it doesn't request it).
	q.Set("scope", "openid profile email offline_access")
	q.Set("code_challenge", p.challenge)
	q.Set("code_challenge_method", "S256")

	authorizeURL := fmt.Sprintf("%s/oauth/v2/authorize?%s", c.baseURL, q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authorizeURL, nil)
	if err != nil {
		return "", err
	}

	resp, err := c.noRedirectClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to call zitadel authorize endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		body, err := ReadErrorBody(resp.Body)
		if err != nil {
			return "", fmt.Errorf("unexpected authorize response (status %d): %w", resp.StatusCode, err)
		}
		return "", fmt.Errorf("unexpected authorize response (status %d): %s", resp.StatusCode, body)
	}

	location := resp.Header.Get("Location")
	authRequestID := extractAuthRequestID(location)
	if authRequestID == "" {
		return "", fmt.Errorf("could not find authRequestId in redirect location %q", location)
	}
	return authRequestID, nil
}

// extractAuthRequestID pulls the auth request ID off the Login-UI redirect URL's query string.
//
// Verified against a live instance: the query parameter is named
// "authRequest", not "authRequestId", and its value carries a "V2_" prefix (e.g.
// "Location: /ui/v2/login/login?authRequest=V2_395160915525238791") which must be passed through
// unmodified — it's the literal ID the finalize call (POST /v2/oidc/auth_requests/{id}) expects,
// not a wrapper to strip.
func extractAuthRequestID(location string) string {
	u, err := url.Parse(location)
	if err != nil {
		return ""
	}
	return u.Query().Get("authRequest")
}

type sessionCheckResponse struct {
	SessionID    string `json:"sessionId"`
	SessionToken string `json:"sessionToken"`
}

// createSession starts a Zitadel Session for loginName (POST /v2/sessions). Zitadel resolves a
// loginName check against usernames only, so an email is not found there; like Zitadel's own
// Login UI, an email that misses is looked up and the session is started by user ID instead.
// The loginName is tried first so a username that itself contains "@" keeps working.
func (c *Client) createSession(ctx context.Context, loginName string) (sessionID, sessionToken string, err error) {
	sessionID, sessionToken, err = c.createSessionFor(ctx, map[string]any{"loginName": loginName})
	var apiErr *APIError
	if err == nil || !strings.Contains(loginName, "@") || !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
		return sessionID, sessionToken, err
	}
	userID, lookupErr := c.findUserIDByEmail(ctx, loginName)
	if lookupErr != nil {
		// Only the lookup's error: if it failed, the "not found" above proves nothing about the email.
		return "", "", fmt.Errorf("email lookup: %w", lookupErr)
	}
	return c.createSessionFor(ctx, map[string]any{"userId": userID})
}

// ErrUserNotFoundByEmail is returned when an email matches no user, or more than one (Zitadel
// doesn't require emails to be unique, and guessing between accounts would sign in the wrong one).
var ErrUserNotFoundByEmail = errors.New("no single zitadel user has this email")

// findUserIDByEmail returns the ID of the one user whose email matches, ignoring case.
func (c *Client) findUserIDByEmail(ctx context.Context, email string) (string, error) {
	body := map[string]any{
		"queries": []map[string]any{
			{"emailQuery": map[string]any{"emailAddress": email, "method": "TEXT_QUERY_METHOD_EQUALS_IGNORE_CASE"}},
		},
	}
	var result struct {
		Result []struct {
			UserID string `json:"userId"`
		} `json:"result"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v2/users", body, &result); err != nil {
		return "", fmt.Errorf("failed to search users by email: %w", err)
	}
	if len(result.Result) != 1 || result.Result[0].UserID == "" {
		return "", ErrUserNotFoundByEmail
	}
	return result.Result[0].UserID, nil
}

func (c *Client) createSessionFor(ctx context.Context, userCheck map[string]any) (sessionID, sessionToken string, err error) {
	body := map[string]any{
		"checks": map[string]any{
			"user": userCheck,
		},
	}
	var result sessionCheckResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v2/sessions", body, &result); err != nil {
		return "", "", err
	}
	return result.SessionID, result.SessionToken, nil
}

// checkPassword adds a password check to an existing session (PATCH /v2/sessions/{id}).
func (c *Client) checkPassword(ctx context.Context, sessionID string, sessionToken string, password string) (newSessionToken string, err error) {
	body := map[string]any{
		"checks": map[string]any{
			"password": map[string]any{"password": password},
		},
	}
	var result sessionCheckResponse
	path := fmt.Sprintf("/v2/sessions/%s", url.PathEscape(sessionID))
	if err := c.doJSON(ctx, http.MethodPatch, path, body, &result); err != nil {
		return "", fmt.Errorf("password check failed: %w", err)
	}
	_ = sessionToken // the latest token (from this response) always supersedes the one passed in.
	return result.SessionToken, nil
}

type finalizeAuthRequestResponse struct {
	CallbackURL string `json:"callbackUrl"`
}

// finalizeAuthRequest attaches an authenticated session to a pending auth request
// (POST /v2/oidc/auth_requests/{authRequestId}) and extracts the authorization code from the
// resulting callback URL.
func (c *Client) finalizeAuthRequest(ctx context.Context, authRequestID string, sessionID string, sessionToken string) (string, error) {
	body := map[string]any{
		"session": map[string]any{
			"sessionId":    sessionID,
			"sessionToken": sessionToken,
		},
	}
	var result finalizeAuthRequestResponse
	path := fmt.Sprintf("/v2/oidc/auth_requests/%s", url.PathEscape(authRequestID))
	if err := c.doJSON(ctx, http.MethodPost, path, body, &result); err != nil {
		return "", err
	}

	cbURL, err := url.Parse(result.CallbackURL)
	if err != nil {
		return "", fmt.Errorf("failed to parse callback URL %q: %w", result.CallbackURL, err)
	}
	code := cbURL.Query().Get("code")
	if code == "" {
		return "", fmt.Errorf("callback URL %q contained no authorization code", result.CallbackURL)
	}
	return code, nil
}

// exchangeCode exchanges a standard OAuth2 authorization code (with its matching PKCE verifier)
// for tokens via the ordinary /oauth/v2/token authorization_code grant.
func (c *Client) exchangeCode(ctx context.Context, code string, verifier string) (*iamclaims.TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.redirectURI)
	form.Set("client_id", c.clientID)
	form.Set("code_verifier", verifier)
	return c.doToken(ctx, form)
}

// RefreshToken exchanges a refresh token for a fresh access token via the standard OIDC
// refresh_token grant.
func (c *Client) RefreshToken(ctx context.Context, refreshToken string) (*iamclaims.TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", c.clientID)
	form.Set("refresh_token", refreshToken)
	tokens, err := c.doToken(ctx, form)
	if err != nil {
		return nil, classifyRefreshError(err)
	}
	return tokens, nil
}

// RevokeToken revokes an OAuth2 refresh token at Zitadel's /oauth/v2/revoke endpoint (RFC 7009).
// Per RFC 7009 §2.2, 200 OK (or 204 No Content) indicates either successful revocation or an
// already invalid/unknown token.
func (c *Client) RevokeToken(ctx context.Context, refreshToken string) error {
	form := url.Values{}
	form.Set("client_id", c.clientID)
	form.Set("token", refreshToken)
	form.Set("token_type_hint", "refresh_token")

	revokeURL := fmt.Sprintf("%s/oauth/v2/revoke", c.baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, revokeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to call zitadel revoke endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	body, err := ReadErrorBody(resp.Body)
	if err != nil {
		return fmt.Errorf("zitadel revoke request failed (status %d): %w", resp.StatusCode, err)
	}
	return fmt.Errorf("zitadel revoke request failed (status %d): %s", resp.StatusCode, body)
}

// IntrospectToken queries Zitadel's /oauth/v2/introspect endpoint (RFC 7662) to determine whether
// a refresh token is active and which subject (`sub`) owns it.
func (c *Client) IntrospectToken(ctx context.Context, refreshToken string) (string, bool, error) {
	form := url.Values{}
	form.Set("client_id", c.clientID)
	form.Set("token", refreshToken)
	form.Set("token_type_hint", "refresh_token")

	introspectURL := fmt.Sprintf("%s/oauth/v2/introspect", c.baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, introspectURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.tokens != nil {
		if bearer, err := c.tokens.Token(ctx); err == nil && bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("failed to call zitadel introspect endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, err := ReadErrorBody(resp.Body)
		if err != nil {
			return "", false, fmt.Errorf("zitadel introspect request failed (status %d): %w", resp.StatusCode, err)
		}
		return "", false, fmt.Errorf("zitadel introspect request failed (status %d): %s", resp.StatusCode, body)
	}

	bodyBytes, err := ReadResponseBody(resp.Body, MaxTokenResponseBytes)
	if err != nil {
		return "", false, fmt.Errorf("failed to read zitadel introspect response: %w", err)
	}
	var introspectResp struct {
		Active bool   `json:"active"`
		Sub    string `json:"sub"`
	}
	if err := json.Unmarshal(bodyBytes, &introspectResp); err != nil {
		return "", false, fmt.Errorf("failed to decode zitadel introspect response: %w", err)
	}
	return introspectResp.Sub, introspectResp.Active, nil
}

// tokenEndpointError is an error answer from the OAuth token endpoint.
type tokenEndpointError struct {
	statusCode  int
	code        string
	description string
}

func (e *tokenEndpointError) Error() string {
	return fmt.Sprintf("zitadel token request failed (status %d): %s: %s", e.statusCode, e.code, e.description)
}

// classifyRefreshError separates a rejected refresh token from everything else, such as Zitadel being
// down or this application being misconfigured (invalid_client), which isn't the user's doing.
//
// Zitadel v4.19.4 answers a bad token with 400 invalid_request and the description
// Errors.User.RefreshToken.Invalid, verified against a live instance, rather than the invalid_grant
// the OAuth spec names, so both are recognized.
func classifyRefreshError(err error) error {
	var tokenErr *tokenEndpointError
	if !errors.As(err, &tokenErr) {
		return err
	}
	if tokenErr.code == "invalid_grant" || strings.Contains(tokenErr.description, "RefreshToken") {
		return fmt.Errorf("%w: %w", iamclaims.ErrInvalidRefreshToken, err)
	}
	return err
}

func (c *Client) doToken(ctx context.Context, form url.Values) (*iamclaims.TokenResponse, error) {
	tokenURL := fmt.Sprintf("%s/oauth/v2/token", c.baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to call zitadel token endpoint: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, err := ReadErrorBody(resp.Body)
		if err != nil {
			return nil, fmt.Errorf("zitadel token request failed (status %d): %w", resp.StatusCode, err)
		}
		var errResp struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal([]byte(body), &errResp) // a cut body fails to parse and leaves errResp empty
		return nil, &tokenEndpointError{statusCode: resp.StatusCode, code: errResp.Error, description: errResp.Description}
	}
	bodyBytes, err := ReadResponseBody(resp.Body, MaxTokenResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to read zitadel token response: %w", err)
	}

	var tokenResp iamclaims.TokenResponse
	if err := json.Unmarshal(bodyBytes, &tokenResp); err != nil {
		return nil, fmt.Errorf("failed to decode token response: %w", err)
	}
	return &tokenResp, nil
}

// EnsureUser idempotently ensures a user exists in Zitadel with tenant_id/tenant_subdomain/role
// set as user metadata — read back by JWTValidator at token-validation time (see jwt.go's doc
// comment) to shape claims, without adopting Zitadel's Organization-per-tenant model.
//
// The role is also granted on the client's project (EnsureUserGrant), so it shows under the
// user's Authorizations in the Zitadel Console. Metadata stays the source the backend reads.
func (c *Client) EnsureUser(ctx context.Context, username string, email string, firstName string, lastName string, password string, role string, attributes map[string]any) (string, error) {
	if existing, err := c.GetUserByUsername(ctx, "", username); err == nil && existing != nil {
		if id, ok := existing["userId"].(string); ok && id != "" {
			if err := c.EnsureUserGrant(ctx, id, role); err != nil {
				return "", fmt.Errorf("failed to grant role %s to zitadel user %s: %w", role, id, err)
			}
			return id, nil
		}
	}

	userID, err := c.createUser(ctx, username, email, firstName, lastName, password)
	if err != nil {
		return "", fmt.Errorf("failed to create user in zitadel: %w", err)
	}

	metadata := map[string]string{
		"tenant_id":        fmt.Sprintf("%v", attributes["tenant_id"]),
		"tenant_subdomain": fmt.Sprintf("%v", attributes["tenant_subdomain"]),
		"role":             role,
	}
	if err := c.setUserMetadata(ctx, userID, metadata); err != nil {
		return "", fmt.Errorf("failed to set metadata for zitadel user %s: %w", userID, err)
	}
	if err := c.EnsureUserGrant(ctx, userID, role); err != nil {
		return "", fmt.Errorf("failed to grant role %s to zitadel user %s: %w", role, userID, err)
	}

	return userID, nil
}

// EnsureUserGrant makes roleKey the user's only role on the client's project: it creates the
// grant if there is none and replaces the roles of an existing one that differs. A client
// without a project ID, or an empty roleKey, does nothing.
func (c *Client) EnsureUserGrant(ctx context.Context, userID string, roleKey string) error {
	if c.projectID == "" || roleKey == "" {
		return nil
	}

	var found struct {
		Result []struct {
			ID       string   `json:"id"`
			RoleKeys []string `json:"roleKeys"`
		} `json:"result"`
	}
	search := map[string]any{
		"queries": []map[string]any{
			{"userIdQuery": map[string]any{"userId": userID}},
			{"projectIdQuery": map[string]any{"projectId": c.projectID}},
		},
	}
	if err := c.doJSON(ctx, http.MethodPost, "/management/v1/users/grants/_search", search, &found); err != nil {
		return fmt.Errorf("failed to search user grants: %w", err)
	}

	roleKeys := []string{roleKey}
	if len(found.Result) == 0 {
		path := fmt.Sprintf("/management/v1/users/%s/grants", url.PathEscape(userID))
		if err := c.doJSON(ctx, http.MethodPost, path, map[string]any{"projectId": c.projectID, "roleKeys": roleKeys}, nil); err != nil {
			return fmt.Errorf("failed to create user grant: %w", err)
		}
		return nil
	}

	grant := found.Result[0]
	if len(grant.RoleKeys) == 1 && grant.RoleKeys[0] == roleKey {
		return nil
	}
	path := fmt.Sprintf("/management/v1/users/%s/grants/%s", url.PathEscape(userID), url.PathEscape(grant.ID))
	if err := c.doJSON(ctx, http.MethodPut, path, map[string]any{"roleKeys": roleKeys}, nil); err != nil {
		return fmt.Errorf("failed to update user grant: %w", err)
	}
	return nil
}

// createUser calls the Users v2 human-user creation endpoint.
//
// NOTE: field names below for "profile" (givenName/familyName) and the plain-password object
// shape are a best-effort reconstruction from Zitadel's documented AddHumanUser schema (the
// non-deprecated CreateUser endpoint's exact schema page was not fully available during
// research) — verify these two sub-shapes against a live instance before relying on this in
// production; everything else (endpoint path, username/email/metadata top-level fields) is
// confirmed from official docs.
func (c *Client) createUser(ctx context.Context, username string, email string, firstName string, lastName string, password string) (string, error) {
	body := map[string]any{
		"username": username,
		"profile": map[string]any{
			"givenName":  firstName,
			"familyName": lastName,
		},
		"email": map[string]any{
			"email":      email,
			"isVerified": true,
		},
		"password": map[string]any{
			"password":       password,
			"changeRequired": false,
		},
	}
	var result struct {
		UserID string `json:"userId"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v2/users/human", body, &result); err != nil {
		return "", classifyCreateUserError(err)
	}
	return result.UserID, nil
}

// classifyCreateUserError separates what's wrong with a new user's details, which the caller can fix,
// from a failure of Zitadel itself. Verified against a live v4.19.4 instance: a weak password is a 400
// with the ID COMMA-HuJf6, and a malformed email or a missing name is a 400 with no ID.
func classifyCreateUserError(err error) error {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch {
	case isPasswordPolicyErrorID(apiErr.ID):
		return fmt.Errorf("%w: %w", iamclaims.ErrPasswordPolicyViolation, err)
	case apiErr.StatusCode == http.StatusConflict:
		return fmt.Errorf("%w: %w", iamclaims.ErrUserAlreadyExists, err)
	case apiErr.StatusCode == http.StatusBadRequest:
		return fmt.Errorf("%w: %w", iamclaims.ErrInvalidUserDetails, err)
	default:
		return err
	}
}

// isPasswordPolicyErrorID recognizes complexity-rule failures, which Zitadel reports with a DOMAIN-
// prefix when changing a password and COMMA-HuJf6 when creating a user.
func isPasswordPolicyErrorID(id string) bool {
	return strings.HasPrefix(id, "DOMAIN-") || id == "COMMA-HuJf6"
}

// setUserMetadata calls the Users v2 SetUserMetadata endpoint. Values must be base64-encoded.
//
// Body shape verified against a live instance: {"metadata":
// [{"key":..., "value": <base64>}, ...]} — a flat array of entries, NOT the
// {"metadata": {<key>: <base64 value>, ...}} map shape research initially suggested (that shape
// 400s with "proto: syntax error ... unexpected token {"). Verified via a direct create-set-
// search round trip: the set call returned {"setDate": "..."} and the immediately following
// search call returned the entry back correctly (see GetUserMetadata's doc comment for the
// matching response-shape fix).
func (c *Client) setUserMetadata(ctx context.Context, userID string, metadata map[string]string) error {
	entries := make([]map[string]string, 0, len(metadata))
	for k, v := range metadata {
		entries = append(entries, map[string]string{
			"key":   k,
			"value": base64.StdEncoding.EncodeToString([]byte(v)),
		})
	}
	body := map[string]any{"metadata": entries}
	path := fmt.Sprintf("/v2/users/%s/metadata", url.PathEscape(userID))
	var result map[string]any
	return c.doJSON(ctx, http.MethodPost, path, body, &result)
}

// SetCustomPermissions replaces the custom permissions JWTValidator reads for userID.
func (c *Client) SetCustomPermissions(ctx context.Context, userID string, permissions []string) error {
	encoded, err := iamclaims.EncodeCustomPermissions(permissions)
	if err != nil {
		return err
	}
	if err := c.setUserMetadata(ctx, userID, map[string]string{iamclaims.MetadataKeyCustomPermissions: encoded}); err != nil {
		return fmt.Errorf("failed to set custom permissions for zitadel user %s: %w", userID, err)
	}
	return nil
}

// GetUserMetadata fetches a user's metadata (tenant_id/tenant_subdomain/role, set once at
// provisioning time by EnsureUser) by user ID, decoding the base64-encoded values. Used by
// JWTValidator to enrich token claims at validation time — see jwt.go's doc comment for why:
// Zitadel's Actions V2 claims-shaping webhook (the originally planned mechanism) cannot be used,
// since Zitadel refuses to call any Action Target on a private IP range (verified
// against a live instance — every docker-network/VPC-internal address is private), so the claim
// shaping that was meant to happen at token-issuance time now happens here instead, at
// validation time.
//
// Endpoint and response shape verified against a live instance:
// POST /v2/users/{user_id}/metadata/search returns
// {"pagination": {...}, "metadata": [{"key":..., "value": <base64>, "creationDate":...,
// "changeDate":...}, ...]} — the entries live under the top-level field "metadata", NOT
// "result" (an earlier version of this code assumed "result" from a misreading of a different
// list-endpoint convention elsewhere in this package, and silently returned an empty map for
// every call as a result — caught only by a direct set-then-search round trip against a real
// instance, not by unit tests against a hand-written fake server).
func (c *Client) GetUserMetadata(ctx context.Context, userID string) (map[string]string, error) {
	path := fmt.Sprintf("/v2/users/%s/metadata/search", url.PathEscape(userID))
	var result struct {
		Metadata []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"metadata"`
	}
	if err := c.doJSON(ctx, http.MethodPost, path, map[string]any{}, &result); err != nil {
		return nil, err
	}

	metadata := make(map[string]string, len(result.Metadata))
	for _, entry := range result.Metadata {
		if decoded, err := base64.StdEncoding.DecodeString(entry.Value); err == nil {
			metadata[entry.Key] = string(decoded)
		} else {
			metadata[entry.Key] = entry.Value
		}
	}
	return metadata, nil
}

// ListUsers returns every user Zitadel knows about for this instance — both human and machine,
// and including Zitadel's own built-in accounts (e.g. the console admin auto-created by
// start-from-init) alongside whatever this application has provisioned. Callers that only want
// application users should filter on a "human" field being present and/or on application-set
// metadata (e.g. tenant_id) being non-empty — see internal/auth/service.SyncInitialUsers for the
// concrete filter this codebase uses. No pagination: fine at this project's current user-count
// scale (dev/demo data), but a production-scale caller would need to page via the query's
// offset/limit, not implemented here.
func (c *Client) ListUsers(ctx context.Context) ([]map[string]any, error) {
	var result struct {
		Result []map[string]any `json:"result"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v2/users", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return result.Result, nil
}

// GetUser returns one user by Zitadel user ID (GET /v2/users/{id}), in the same shape as a
// ListUsers entry: {"userId":..., "username":..., "human":{"profile":{...}, "email":{...}}}.
// An unknown ID is a 404 *APIError.
func (c *Client) GetUser(ctx context.Context, userID string) (map[string]any, error) {
	if userID == "" {
		return nil, fmt.Errorf("zitadel user id is required")
	}
	var result struct {
		User map[string]any `json:"user"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/v2/users/"+url.PathEscape(userID), nil, &result); err != nil {
		return nil, fmt.Errorf("failed to get zitadel user %s: %w", userID, err)
	}
	if result.User == nil {
		return nil, fmt.Errorf("zitadel returned no user for id %s", userID)
	}
	return result.User, nil
}

// GetUserByUsername looks up a user by username/loginName.
//
// Endpoint path verified against a live instance: the correct Users v2
// search call is POST /v2/users (ListUsers) — NOT "/v2/users/_search" or "/v2/users/search", both
// of which the server rejects outright with 405 Method Not Allowed ("/_search" mirrors the
// deprecated v1 management endpoint's path, which does not carry over to v2). This had been a
// silent bug: EnsureUser's pre-create existence check always failed (object never found, due to
// the 405), so every already-provisioned user hit a 409 on create instead of being found and
// skipped — swallowed as a harmless-looking warning rather than a hard failure, so it went
// unnoticed until it showed up repeatedly in auth-service's startup logs. The adminToken
// parameter is accepted for IdentityClient interface parity but is ignored here — this Client
// manages its own service-user token internally.
func (c *Client) GetUserByUsername(ctx context.Context, adminToken string, username string) (map[string]any, error) {
	_ = adminToken
	body := map[string]any{
		"queries": []map[string]any{
			{"userNameQuery": map[string]any{"userName": username, "method": "TEXT_QUERY_METHOD_EQUALS"}},
		},
	}
	var result struct {
		Result []map[string]any `json:"result"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v2/users", body, &result); err != nil {
		return nil, err
	}
	if len(result.Result) == 0 {
		return nil, fmt.Errorf("user %q not found in zitadel", username)
	}
	return result.Result[0], nil
}

// doJSON POSTs/PATCHes a JSON body to the Zitadel API with the service-user bearer token and
// decodes the JSON response, wrapping errors with %w for traceability.
func (c *Client) doJSON(ctx context.Context, method string, path string, body any, out any) error {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("failed to obtain service account token: %w", err)
	}

	// A nil body sends no body at all (GET requests), rather than the JSON literal "null".
	var reqBody io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("failed to marshal request body: %w", err)
		}
		reqBody = bytes.NewReader(payload)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return fmt.Errorf("failed to build zitadel request %s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to call zitadel %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, err := ReadErrorBody(resp.Body)
		if err != nil {
			return fmt.Errorf("zitadel %s %s failed (status %d): %w", method, path, resp.StatusCode, err)
		}
		return newAPIError(method, path, resp.StatusCode, body)
	}
	respBytes, err := ReadResponseBody(resp.Body, MaxAPIResponseBytes)
	if err != nil {
		return fmt.Errorf("failed to read response from zitadel %s %s: %w", method, path, err)
	}
	if out == nil || len(respBytes) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBytes, out); err != nil {
		return fmt.Errorf("failed to decode response from %s %s: %w", method, path, err)
	}
	return nil
}

// Limits on how much of a Zitadel response is read. A misbehaving or hostile endpoint must not
// make a service read without end, and a body cut short must never be parsed as if it were whole.
const (
	// MaxTokenResponseBytes bounds token-endpoint and JWKS responses. A token response holds three
	// JWTs of a few KiB each and a JWKS a handful of RSA keys of under 1 KiB each, so 1 MiB is
	// hundreds of times what a real answer needs.
	MaxTokenResponseBytes = 1 << 20
	// MaxAPIResponseBytes bounds Zitadel API JSON responses. Most are a single object of a few
	// KiB, but ListUsers is unpaged and Zitadel answers up to its maximum query limit of 1000
	// users of 1-3 KiB each, so 4 MiB leaves room for that without allowing an unbounded read.
	MaxAPIResponseBytes = 4 << 20
	// MaxErrorBodyBytes bounds the part of a non-2xx body kept for an error message or log.
	// Zitadel's own error bodies are a few hundred bytes. Such messages are for logs only: they
	// never go to a client (response.FromError hides anything not made with pkg/apperr).
	MaxErrorBodyBytes = 4 << 10
)

// ErrResponseTooLarge means a response body was larger than the limit it was read with.
var ErrResponseTooLarge = errors.New("response body is larger than the limit")

// truncatedMark ends an error body that was cut at MaxErrorBodyBytes.
const truncatedMark = "…(truncated)"

// ReadResponseBody reads all of r, at most limit bytes. It fails when the read fails or the body
// is larger than limit, so a body it returns is always whole.
func ReadResponseBody(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w of %d bytes", ErrResponseTooLarge, limit)
	}
	return data, nil
}

// ReadErrorBody reads at most MaxErrorBodyBytes of a non-2xx response body, for an error message.
// A longer body is cut and ends with a mark that is not JSON, so parsing a cut body always fails
// instead of yielding a partial value. It fails when the read fails.
func ReadErrorBody(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxErrorBodyBytes+1))
	if err != nil {
		return "", fmt.Errorf("failed to read error response body: %w", err)
	}
	if len(data) > MaxErrorBodyBytes {
		return string(data[:MaxErrorBodyBytes]) + truncatedMark, nil
	}
	return string(data), nil
}

// APIError is a non-2xx Zitadel API response. Zitadel's error body is
// {"code": <gRPC code>, "message": "...", "details": [{"id": "COMMAND-2M9fs", ...}]}; ID is the
// first detail's id, a stable machine-readable error identifier.
type APIError struct {
	Method     string
	Path       string
	StatusCode int
	Code       int
	ID         string
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("zitadel %s %s failed (status %d): %s", e.Method, e.Path, e.StatusCode, e.Body)
}

// newAPIError makes an APIError of a non-2xx response. A body cut by ReadErrorBody does not parse,
// so its code and ID stay empty and it is kept for the message alone.
func newAPIError(method string, path string, statusCode int, body string) *APIError {
	apiErr := &APIError{Method: method, Path: path, StatusCode: statusCode, Body: body}
	var parsed struct {
		Code    int `json:"code"`
		Details []struct {
			ID string `json:"id"`
		} `json:"details"`
	}
	if json.Unmarshal([]byte(body), &parsed) == nil {
		apiErr.Code = parsed.Code
		if len(parsed.Details) > 0 {
			apiErr.ID = parsed.Details[0].ID
		}
	}
	return apiErr
}

// RequestPasswordReset asks Zitadel to generate a password-reset code for userID and email the
// user a link built from urlTemplate. The template may use Zitadel's {{.UserID}}, {{.Code}} and
// {{.OrgID}} placeholders. The code itself never leaves Zitadel except inside that email, so it is
// never stored in this codebase's databases, logs, or event bus. Requires an active SMTP provider
// on the instance (auth-service syncs it from platform settings).
func (c *Client) RequestPasswordReset(ctx context.Context, userID string, urlTemplate string) error {
	path := fmt.Sprintf("/v2/users/%s/password_reset", url.PathEscape(userID))
	body := map[string]any{
		"sendLink": map[string]any{
			"notificationType": "NOTIFICATION_TYPE_Email",
			"urlTemplate":      urlTemplate,
		},
	}
	if err := c.doJSON(ctx, http.MethodPost, path, body, nil); err != nil {
		return fmt.Errorf("failed to request password reset for zitadel user %s: %w", userID, err)
	}
	return nil
}

// SetPasswordWithCode sets a new password using a code from RequestPasswordReset. Codes are single
// use: Zitadel deletes the code on success.
func (c *Client) SetPasswordWithCode(ctx context.Context, userID string, code string, newPassword string) error {
	return c.setPassword(ctx, userID, newPassword, map[string]any{"verificationCode": code})
}

// ChangePassword sets a new password after verifying the user's current one.
func (c *Client) ChangePassword(ctx context.Context, userID string, currentPassword string, newPassword string) error {
	return c.setPassword(ctx, userID, newPassword, map[string]any{"currentPassword": currentPassword})
}

func (c *Client) setPassword(ctx context.Context, userID string, newPassword string, proof map[string]any) error {
	path := fmt.Sprintf("/v2/users/%s/password", url.PathEscape(userID))
	body := map[string]any{
		"newPassword": map[string]any{"password": newPassword, "changeRequired": false},
	}
	for k, v := range proof {
		body[k] = v
	}
	if err := c.doJSON(ctx, http.MethodPost, path, body, nil); err != nil {
		return fmt.Errorf("failed to set password for zitadel user %s: %w", userID, classifyPasswordError(err))
	}
	return nil
}

// classifyPasswordError maps Zitadel's password-endpoint error IDs (confirmed against a live
// v4.19.4 instance) onto iamclaims' provider-neutral errors, keeping the original error wrapped.
func classifyPasswordError(err error) error {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	switch {
	case strings.HasPrefix(apiErr.ID, "CODE-"), apiErr.ID == "COMMAND-2M9fs":
		// CODE-woT0xc: wrong code; COMMAND-2M9fs: no pending code (already used or expired).
		return fmt.Errorf("%w: %w", iamclaims.ErrInvalidVerificationCode, err)
	case apiErr.ID == "COMMAND-3M0fs":
		return fmt.Errorf("%w: %w", iamclaims.ErrInvalidCurrentPassword, err)
	case isPasswordPolicyErrorID(apiErr.ID):
		return fmt.Errorf("%w: %w", iamclaims.ErrPasswordPolicyViolation, err)
	default:
		return err
	}
}
