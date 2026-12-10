package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/zitadel"
)

// SendFunc sends one request to Zitadel with token as its bearer token and returns the response's
// status and body. It returns an error only when no full response came back. NewHTTPSend is the
// one used outside tests.
type SendFunc func(ctx context.Context, method string, url string, token string, body []byte) (status int, respBody []byte, err error)

// sendTimeout bounds one Zitadel call, body included, so a stalled connection cannot hold the
// one-shot bootstrap until its overall deadline. Admin API calls answer in well under a second;
// 30s leaves room for a Zitadel that is still warming up. The caller's ctx still applies.
const sendTimeout = 30 * time.Second

// NewHTTPSend returns the SendFunc that calls Zitadel over HTTP with a JSON body and token as
// bearer token. A non-empty hostHeader replaces the request's Host, for a Zitadel reached by an
// address other than its external domain. Any status is returned with its body; an error means
// the call failed, the body could not be read, or a 2xx body was over zitadel.MaxAPIResponseBytes.
// A non-2xx body is cut to zitadel.MaxErrorBodyBytes, as it only feeds an error message.
func NewHTTPSend(hostHeader string) SendFunc {
	client := &http.Client{Timeout: sendTimeout}
	return func(ctx context.Context, method string, url string, token string, body []byte) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
		if err != nil {
			return 0, nil, fmt.Errorf("failed to build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if hostHeader != "" {
			req.Host = hostHeader
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, fmt.Errorf("failed to send request: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			// Only ever shown in the bootstrap's error message and log, cut to a bounded size.
			msg, err := zitadel.ReadErrorBody(resp.Body)
			if err != nil {
				return 0, nil, fmt.Errorf("failed to read %s %s error response (status %d): %w", method, url, resp.StatusCode, err)
			}
			return resp.StatusCode, []byte(msg), nil
		}
		respBody, err := zitadel.ReadResponseBody(resp.Body, zitadel.MaxAPIResponseBytes)
		if err != nil {
			return 0, nil, fmt.Errorf("failed to read %s %s response: %w", method, url, err)
		}
		return resp.StatusCode, respBody, nil
	}
}

// ZitadelAdmin sets up the Zitadel instance through its admin and management APIs.
type ZitadelAdmin struct {
	baseURL string
	send    SendFunc
}

// NewZitadelAdmin returns a ZitadelAdmin for the instance at baseURL.
func NewZitadelAdmin(baseURL string, send SendFunc) *ZitadelAdmin {
	return &ZitadelAdmin{baseURL: strings.TrimRight(baseURL, "/"), send: send}
}

func (z *ZitadelAdmin) doJSON(ctx context.Context, method string, path string, token string, body any, out any) (int, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal request body: %w", err)
	}
	status, respBytes, err := z.send(ctx, method, z.baseURL+path, token, payload)
	if err != nil {
		return 0, fmt.Errorf("failed to call zitadel %s %s: %w", method, path, err)
	}
	if status < 200 || status >= 300 {
		return status, fmt.Errorf("zitadel %s %s failed (status %d): %s", method, path, status, string(respBytes))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return status, fmt.Errorf("failed to decode response from %s %s: %w", method, path, err)
		}
	}
	return status, nil
}

func isAlreadyExists(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "409") || strings.Contains(strings.ToLower(err.Error()), "already exists"))
}

// EnsureLoginClientRole grants the service account IAM_LOGIN_CLIENT, which the Login UI needs.
func (z *ZitadelAdmin) EnsureLoginClientRole(ctx context.Context, token string, userID string) error {
	_, err := z.doJSON(ctx, http.MethodPost, "/admin/v1/members", token, map[string]any{
		"userId": userID,
		"roles":  []string{"IAM_LOGIN_CLIENT"},
	}, nil)
	if err == nil {
		return nil
	}
	if !isAlreadyExists(err) {
		return err
	}
	path := fmt.Sprintf("/admin/v1/members/%s", url.PathEscape(userID))
	_, err = z.doJSON(ctx, http.MethodPut, path, token, map[string]any{
		"roles": []string{"IAM_OWNER", "IAM_LOGIN_CLIENT"},
	}, nil)
	return err
}

// EnsureLoginClientPAT keeps a working PAT for the Login UI at outputPath. An existing file is
// reused only if Zitadel still accepts its token: after Zitadel's database is re-initialized the
// file survives on the host bind mount, but its token belongs to the old instance, and the Login
// UI would fail at startup with Errors.Token.Invalid.
func (z *ZitadelAdmin) EnsureLoginClientPAT(ctx context.Context, token string, userID string, outputPath string) error {
	if existing, err := os.ReadFile(outputPath); err == nil {
		valid, err := z.patIsValid(ctx, strings.TrimSpace(string(existing)))
		if err != nil {
			return fmt.Errorf("failed to verify existing login-client PAT: %w", err)
		}
		if valid {
			return nil
		}
		log.Printf("bootstrap-service: %s holds a PAT Zitadel no longer accepts; issuing a new one", outputPath)
	}

	var result struct {
		Token string `json:"token"`
	}
	path := fmt.Sprintf("/v2/users/%s/pats", url.PathEscape(userID))
	if _, err := z.doJSON(ctx, http.MethodPost, path, token, map[string]any{
		"expirationDate": "2099-01-01T00:00:00Z",
	}, &result); err != nil {
		return err
	}
	if result.Token == "" {
		return errors.New("zitadel returned an empty PAT")
	}
	if err := os.WriteFile(outputPath, []byte(result.Token), 0o600); err != nil {
		return fmt.Errorf("failed to write login-client PAT: %w", err)
	}
	return nil
}

// patIsValid reports whether Zitadel accepts pat. A 401 means it doesn't (revoked, expired, or
// issued by a previous instance); any other failure is returned as an error rather than guessed at.
func (z *ZitadelAdmin) patIsValid(ctx context.Context, pat string) (bool, error) {
	if pat == "" {
		return false, nil
	}
	status, err := z.doJSON(ctx, http.MethodGet, "/auth/v1/users/me", pat, nil, nil)
	if err == nil {
		return true, nil
	}
	if status == http.StatusUnauthorized {
		return false, nil
	}
	return false, err
}

// EnsureLoginV2Feature makes the instance use the Login UI at baseURI.
func (z *ZitadelAdmin) EnsureLoginV2Feature(ctx context.Context, token string, baseURI string) error {
	_, err := z.doJSON(ctx, http.MethodPut, "/v2/features/instance", token, map[string]any{
		"loginV2": map[string]any{
			"required": true,
			"baseUri":  baseURI,
		},
	}, nil)
	return err
}

var loginPolicyUpdateFields = []string{
	"allowUsernamePassword", "allowExternalIdp", "forceMfa", "forceMfaLocalOnly",
	"passwordlessType", "hidePasswordReset", "ignoreUnknownUsernames", "defaultRedirectUri",
	"passwordCheckLifetime", "externalLoginCheckLifetime", "mfaInitSkipLifetime",
	"secondFactorCheckLifetime", "multiFactorCheckLifetime", "allowDomainDiscovery",
	"disableLoginWithEmail", "disableLoginWithPhone",
}

// EnsureLoginPolicyLockdown turns self-registration off, hides password reset and sets the
// default redirect, keeping the rest of the instance's login policy.
func (z *ZitadelAdmin) EnsureLoginPolicyLockdown(ctx context.Context, token string, defaultRedirectURI string) error {
	desired := map[string]any{
		"allowRegister":      false,
		"hidePasswordReset":  true,
		"defaultRedirectUri": defaultRedirectURI,
	}

	var current struct {
		Policy map[string]any `json:"policy"`
	}
	if _, err := z.doJSON(ctx, http.MethodGet, "/admin/v1/policies/login", token, nil, &current); err != nil {
		return fmt.Errorf("failed to read login policy: %w", err)
	}

	changed := false
	for field, want := range desired {
		if !loginPolicyValueEquals(current.Policy[field], want) {
			changed = true
		}
	}
	if !changed {
		return nil
	}

	update := make(map[string]any, len(loginPolicyUpdateFields)+len(desired))
	for _, field := range loginPolicyUpdateFields {
		if value, ok := current.Policy[field]; ok {
			update[field] = value
		}
	}
	maps.Copy(update, desired)

	if _, err := z.doJSON(ctx, http.MethodPut, "/admin/v1/policies/login", token, update, nil); err != nil {
		return fmt.Errorf("failed to update login policy: %w", err)
	}
	log.Printf("bootstrap-service: updated instance login policy (self-registration off, password reset hidden, default redirect %s)", defaultRedirectURI)
	return nil
}

func loginPolicyValueEquals(got any, want any) bool {
	switch w := want.(type) {
	case bool:
		g, _ := got.(bool)
		return g == w
	case string:
		g, _ := got.(string)
		return g == w
	default:
		return got == want
	}
}

// EnsurePasswordChangeNotificationDisabled stops Zitadel's own password-change email.
func (z *ZitadelAdmin) EnsurePasswordChangeNotificationDisabled(ctx context.Context, token string) error {
	var current struct {
		Policy struct {
			PasswordChange bool `json:"passwordChange"`
		} `json:"policy"`
	}
	if _, err := z.doJSON(ctx, http.MethodGet, "/admin/v1/policies/notification", token, nil, &current); err != nil {
		return fmt.Errorf("failed to read notification policy: %w", err)
	}
	if !current.Policy.PasswordChange {
		return nil
	}
	if _, err := z.doJSON(ctx, http.MethodPut, "/admin/v1/policies/notification", token, map[string]any{
		"passwordChange": false,
	}, nil); err != nil {
		return fmt.Errorf("failed to update notification policy: %w", err)
	}
	log.Printf("bootstrap-service: disabled Zitadel's password-change notification email")
	return nil
}

func (z *ZitadelAdmin) findProjectByName(ctx context.Context, token string, name string) (string, error) {
	var result struct {
		Result []struct {
			ID string `json:"id"`
		} `json:"result"`
	}
	body := map[string]any{
		"queries": []map[string]any{
			{"nameQuery": map[string]any{"name": name, "method": "TEXT_QUERY_METHOD_EQUALS"}},
		},
	}
	if _, err := z.doJSON(ctx, http.MethodPost, "/management/v1/projects/_search", token, body, &result); err != nil {
		return "", err
	}
	if len(result.Result) == 0 {
		return "", nil
	}
	return result.Result[0].ID, nil
}

// EnsureProject returns the ID of the project called name, creating it if needed.
func (z *ZitadelAdmin) EnsureProject(ctx context.Context, token string, name string) (string, error) {
	if existingID, err := z.findProjectByName(ctx, token, name); err == nil && existingID != "" {
		return existingID, nil
	}

	var result struct {
		ID string `json:"id"`
	}
	_, err := z.doJSON(ctx, http.MethodPost, "/management/v1/projects", token, map[string]any{
		"name":                 name,
		"projectRoleAssertion": true,
	}, &result)
	if err != nil && !isAlreadyExists(err) {
		return "", err
	}
	if result.ID != "" {
		return result.ID, nil
	}
	return z.findProjectByName(ctx, token, name)
}

func (z *ZitadelAdmin) findApplicationByName(ctx context.Context, token string, projectID string, name string) (string, error) {
	var result struct {
		Result []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			OIDCConfig struct {
				ClientID string `json:"clientId"`
			} `json:"oidcConfig"`
		} `json:"result"`
	}
	path := fmt.Sprintf("/management/v1/projects/%s/apps/_search", url.PathEscape(projectID))
	body := map[string]any{
		"queries": []map[string]any{
			{"nameQuery": map[string]any{"name": name, "method": "TEXT_QUERY_METHOD_EQUALS"}},
		},
	}
	if _, err := z.doJSON(ctx, http.MethodPost, path, token, body, &result); err != nil {
		return "", err
	}
	for _, app := range result.Result {
		if app.OIDCConfig.ClientID != "" {
			return app.OIDCConfig.ClientID, nil
		}
	}
	return "", nil
}

// EnsureApplication returns the client ID of the OIDC app called name, creating it with
// redirectURI if needed.
func (z *ZitadelAdmin) EnsureApplication(ctx context.Context, token string, projectID string, name string, redirectURI string) (clientID string, err error) {
	if existingClientID, err := z.findApplicationByName(ctx, token, projectID, name); err == nil && existingClientID != "" {
		return existingClientID, nil
	}

	var result struct {
		ClientID string `json:"clientId"`
	}
	path := fmt.Sprintf("/management/v1/projects/%s/apps/oidc", url.PathEscape(projectID))
	_, err = z.doJSON(ctx, http.MethodPost, path, token, map[string]any{
		"name":                     name,
		"redirectUris":             []string{redirectURI},
		"responseTypes":            []string{"OIDC_RESPONSE_TYPE_CODE"},
		"grantTypes":               []string{"OIDC_GRANT_TYPE_AUTHORIZATION_CODE", "OIDC_GRANT_TYPE_REFRESH_TOKEN"},
		"appType":                  "OIDC_APP_TYPE_WEB",
		"authMethodType":           "OIDC_AUTH_METHOD_TYPE_NONE",
		"devMode":                  true,
		"accessTokenType":          "OIDC_TOKEN_TYPE_JWT",
		"accessTokenRoleAssertion": true,
	}, &result)
	if err != nil && !isAlreadyExists(err) {
		return "", err
	}
	if result.ClientID != "" {
		return result.ClientID, nil
	}
	return z.findApplicationByName(ctx, token, projectID, name)
}

// EnsureProjectRoleAssertion makes Zitadel include the user's project roles in tokens issued for
// the project, so a token says which role (SCHOOL_ADMIN, TEACHER, ...) its user has.
func (z *ZitadelAdmin) EnsureProjectRoleAssertion(ctx context.Context, token string, projectID string) error {
	var current struct {
		Project map[string]any `json:"project"`
	}
	path := fmt.Sprintf("/management/v1/projects/%s", url.PathEscape(projectID))
	if _, err := z.doJSON(ctx, http.MethodGet, path, token, nil, &current); err != nil {
		return fmt.Errorf("failed to read project: %w", err)
	}
	if asserted, _ := current.Project["projectRoleAssertion"].(bool); asserted {
		return nil
	}
	update := map[string]any{"projectRoleAssertion": true}
	for _, field := range []string{"name", "projectRoleCheck", "hasProjectCheck", "privateLabelingSetting"} {
		if value, ok := current.Project[field]; ok {
			update[field] = value
		}
	}
	if _, err := z.doJSON(ctx, http.MethodPut, path, token, update, nil); err != nil {
		return fmt.Errorf("failed to enable project role assertion: %w", err)
	}
	return nil
}

// appOIDCUpdateFields are the OIDC app settings Zitadel's UpdateOIDCAppConfig takes; the update
// replaces all of them, so the current values are carried over.
var appOIDCUpdateFields = []string{
	"redirectUris", "responseTypes", "grantTypes", "appType", "authMethodType",
	"postLogoutRedirectUris", "version", "devMode", "accessTokenType", "accessTokenRoleAssertion",
	"idTokenRoleAssertion", "idTokenUserinfoAssertion", "clockSkew", "additionalOrigins",
	"skipNativeAppSuccessPage", "backChannelLogoutUri", "loginVersion",
}

// EnsureAccessTokenRoleAssertion makes the named app put the project roles into its access tokens.
func (z *ZitadelAdmin) EnsureAccessTokenRoleAssertion(ctx context.Context, token string, projectID string, name string) error {
	var found struct {
		Result []struct {
			ID         string         `json:"id"`
			OIDCConfig map[string]any `json:"oidcConfig"`
		} `json:"result"`
	}
	searchPath := fmt.Sprintf("/management/v1/projects/%s/apps/_search", url.PathEscape(projectID))
	search := map[string]any{
		"queries": []map[string]any{
			{"nameQuery": map[string]any{"name": name, "method": "TEXT_QUERY_METHOD_EQUALS"}},
		},
	}
	if _, err := z.doJSON(ctx, http.MethodPost, searchPath, token, search, &found); err != nil {
		return fmt.Errorf("failed to find application %s: %w", name, err)
	}
	if len(found.Result) == 0 || found.Result[0].OIDCConfig == nil {
		return fmt.Errorf("application %s not found", name)
	}
	app := found.Result[0]
	if asserted, _ := app.OIDCConfig["accessTokenRoleAssertion"].(bool); asserted {
		return nil
	}
	update := map[string]any{}
	for _, field := range appOIDCUpdateFields {
		if value, ok := app.OIDCConfig[field]; ok {
			update[field] = value
		}
	}
	update["accessTokenRoleAssertion"] = true
	path := fmt.Sprintf("/management/v1/projects/%s/apps/%s/oidc_config", url.PathEscape(projectID), url.PathEscape(app.ID))
	if _, err := z.doJSON(ctx, http.MethodPut, path, token, update, nil); err != nil {
		return fmt.Errorf("failed to enable access token role assertion: %w", err)
	}
	return nil
}

// EnsureProjectRole creates the role roleKey on the project if it doesn't exist yet.
func (z *ZitadelAdmin) EnsureProjectRole(ctx context.Context, token string, projectID string, roleKey string) error {
	path := fmt.Sprintf("/management/v1/projects/%s/roles", url.PathEscape(projectID))
	_, err := z.doJSON(ctx, http.MethodPost, path, token, map[string]any{
		"roleKey":     roleKey,
		"displayName": roleKey,
		"group":       "skool-management",
	}, nil)
	if err != nil && !isAlreadyExists(err) {
		return err
	}
	return nil
}
