// Command bootstrap-service is a centralized one-shot setup tool, run once at stack startup
// (mirroring the existing minio-init-buckets one-shot container pattern), that provisions
// the pieces of a Skool cluster needed for local development and initial deployment:
//
//  1. Zitadel Identity Provider: Project + Application matching the "skool-backend" client,
//     IAM roles, service account IAM_LOGIN_CLIENT permissions, Login V2 baseUri, lockdown policies,
//     and demo user accounts seeded with tenant_id/tenant_subdomain metadata.
//  2. Multi-tenant School Database: Provisions initial demo school tenants (Greenwood, Oakridge)
//     into the PostgreSQL tenants table.
//  3. Platform Settings Database: Provisions initial platform settings (storage, SMTP, maintenance,
//     localization) into the PostgreSQL platform_settings table.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ratanachh/skool-management/cmd/bootstrap-service/platform"
	"github.com/ratanachh/skool-management/cmd/bootstrap-service/tenants"
	"github.com/ratanachh/skool-management/cmd/bootstrap-service/zitadel"
	platformDomain "github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/rbac"
	zitadelClient "github.com/ratanachh/skool-management/pkg/zitadel"
)

var hostHeaderOverride string

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	config.LoadDotEnv()

	baseURL := strings.TrimRight(mustEnv("ZITADEL_URL"), "/")
	machineKeyPath := config.ResolveExistingPath(mustEnv("ZITADEL_MACHINE_KEY_PATH"))
	outputPath := config.ResolveWritablePath(envOr("BOOTSTRAP_OUTPUT_PATH", envOr("ZITADEL_BOOTSTRAP_OUTPUT_PATH", "/shared/zitadel-bootstrap.env")))
	hostHeaderOverride = envOr("ZITADEL_HOST_HEADER", "")

	tokens := zitadelClient.NewServiceAccountTokenSource(baseURL, machineKeyPath, hostHeaderOverride)
	token, err := retryGetServiceUserToken(ctx, tokens)
	if err != nil {
		log.Fatalf("bootstrap-service: failed to authenticate service user: %v", err)
	}

	serviceUserID, err := zitadelClient.MachineKeyUserID(machineKeyPath)
	if err != nil {
		log.Fatalf("bootstrap-service: failed to read service account user id: %v", err)
	}
	if err := ensureLoginClientRole(ctx, baseURL, token, serviceUserID); err != nil {
		log.Fatalf("bootstrap-service: failed to grant IAM_LOGIN_CLIENT role: %v", err)
	}

	loginPATPath := config.ResolveWritablePath(envOr("ZITADEL_LOGIN_PAT_OUTPUT_PATH", "/shared/login-client.pat"))
	if err := ensureLoginClientPAT(ctx, baseURL, token, serviceUserID, loginPATPath); err != nil {
		log.Fatalf("bootstrap-service: failed to ensure login-client PAT: %v", err)
	}

	loginBaseURI := envOr("ZITADEL_LOGIN_BASE_URI", "http://localhost:5001/ui/v2/login")
	if err := ensureLoginV2Feature(ctx, baseURL, token, loginBaseURI); err != nil {
		log.Fatalf("bootstrap-service: failed to enable loginV2 feature: %v", err)
	}

	defaultRedirectURI := envOr("ZITADEL_DEFAULT_REDIRECT_URI", "http://localhost:8090/ui/console")
	if err := ensureLoginPolicyLockdown(ctx, baseURL, token, defaultRedirectURI); err != nil {
		log.Fatalf("bootstrap-service: failed to lock down the login policy: %v", err)
	}

	if smtpHost := os.Getenv("ZITADEL_SMTP_HOST"); smtpHost != "" {
		if err := ensureSMTPProvider(ctx, baseURL, token, smtpSettings{
			Host:          smtpHost,
			SenderAddress: envOr("ZITADEL_SMTP_SENDER_ADDRESS", "no-reply@skoolsaas.com"),
			SenderName:    envOr("ZITADEL_SMTP_SENDER_NAME", "Skool"),
			User:          os.Getenv("ZITADEL_SMTP_USER"),
			Password:      os.Getenv("ZITADEL_SMTP_PASSWORD"),
			TLS:           os.Getenv("ZITADEL_SMTP_TLS") == "true",
		}); err != nil {
			log.Fatalf("bootstrap-service: failed to configure SMTP provider: %v", err)
		}
	}

	if err := ensurePasswordChangeNotificationDisabled(ctx, baseURL, token); err != nil {
		log.Fatalf("bootstrap-service: failed to disable Zitadel's password-change email: %v", err)
	}

	projectID, err := ensureProject(ctx, baseURL, token, "skool-management")
	if err != nil {
		log.Fatalf("bootstrap-service: failed to ensure project: %v", err)
	}

	clientID, err := ensureApplication(ctx, baseURL, token, projectID, "skool-backend")
	if err != nil {
		log.Fatalf("bootstrap-service: failed to ensure application: %v", err)
	}

	// Put each user's role in their access token (the web client reads it from there).
	if err := ensureProjectRoleAssertion(ctx, baseURL, token, projectID); err != nil {
		log.Fatalf("bootstrap-service: %v", err)
	}
	if err := ensureAccessTokenRoleAssertion(ctx, baseURL, token, projectID, "skool-backend"); err != nil {
		log.Fatalf("bootstrap-service: %v", err)
	}

	for _, role := range rbac.Roles() {
		if err := ensureProjectRole(ctx, baseURL, token, projectID, string(role)); err != nil {
			log.Fatalf("bootstrap-service: failed to ensure role %s: %v", role, err)
		}
	}

	// The first super admin of a real deployment. A partial or failed setup stops here rather than
	// finishing with nobody able to sign in.
	admin, err := initialAdminFromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("bootstrap-service: %v", err)
	}
	if admin != nil {
		adminTokens := zitadelClient.NewServiceAccountTokenSource(baseURL, machineKeyPath, hostHeaderOverride)
		if err := ensureInitialAdmin(ctx, zitadelClient.NewClient(baseURL, "", projectID, "", "", adminTokens, hostHeaderOverride), *admin); err != nil {
			log.Fatalf("bootstrap-service: %v", err)
		}
		log.Printf("bootstrap-service: ensured initial admin %s", admin.Username)
	}

	// Demo schools and their users, whose passwords are public. Only ever with an explicit opt-in.
	demoData := demoDataEnabled(os.Getenv("SEED_DEMO_DATA"))
	if demoData && os.Getenv("APP_ENV") == "production" {
		log.Fatalf("bootstrap-service: refusing SEED_DEMO_DATA=true in production: the demo users' passwords are public")
	}
	if demoData {
		if err := ensureSeedUsers(ctx, baseURL, projectID, zitadelClient.NewServiceAccountTokenSource(baseURL, machineKeyPath, hostHeaderOverride)); err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure seed users: %v", err)
		}
		if err := ensureDemoSchoolData(ctx, envOr("ACADEMIC_DATABASE_URL", ""), envOr("MEMBER_DATABASE_URL", "")); err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure demo school data: %v", err)
		}
	} else {
		log.Printf("bootstrap-service: SEED_DEMO_DATA isn't true: not creating the demo schools and users")
	}

	// Database provisions (Tenants & Platform Settings)
	tenantDBURL := envOr("TENANT_DATABASE_URL", "")
	if tenantDBURL != "" {
		if demoData {
			if err := ensureSeedTenants(ctx, tenantDBURL); err != nil {
				log.Printf("bootstrap-service: warning: failed to ensure seed tenants: %v", err)
			}
		}
		if err := ensureSeedPlatformSettings(ctx, tenantDBURL); err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure platform settings: %v", err)
		}
	}

	output := map[string]string{
		"ZITADEL_CLIENT_ID":  clientID,
		"ZITADEL_PROJECT_ID": projectID,
	}
	if err := writeOutputEnvFile(outputPath, output); err != nil {
		log.Fatalf("bootstrap-service: failed to write output file: %v", err)
	}

	log.Printf("bootstrap-service: done. Wrote %s (client_id=%s, project_id=%s)", outputPath, clientID, projectID)
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("bootstrap-service: required env var %s is not set", key)
	}
	return v
}

func envOr(key string, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func retryGetServiceUserToken(ctx context.Context, tokens *zitadelClient.ServiceAccountTokenSource) (string, error) {
	const maxAttempts = 30
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		token, err := tokens.Token(ctx)
		if err == nil {
			return token, nil
		}
		lastErr = err
		log.Printf("bootstrap-service: service user auth attempt %d/%d failed, retrying: %v", attempt, maxAttempts, err)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return "", fmt.Errorf("gave up after %d attempts: %w", maxAttempts, lastErr)
}

func doJSON(ctx context.Context, method string, baseURL string, path string, token string, body any, out any) (int, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("failed to marshal request body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if hostHeaderOverride != "" {
		req.Host = hostHeaderOverride
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("failed to call zitadel %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("zitadel %s %s failed (status %d): %s", method, path, resp.StatusCode, string(respBytes))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return resp.StatusCode, fmt.Errorf("failed to decode response from %s %s: %w", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

func isAlreadyExists(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "409") || strings.Contains(strings.ToLower(err.Error()), "already exists"))
}

func ensureLoginClientRole(ctx context.Context, baseURL string, token string, userID string) error {
	_, err := doJSON(ctx, http.MethodPost, baseURL, "/admin/v1/members", token, map[string]any{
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
	_, err = doJSON(ctx, http.MethodPut, baseURL, path, token, map[string]any{
		"roles": []string{"IAM_OWNER", "IAM_LOGIN_CLIENT"},
	}, nil)
	return err
}

// ensureLoginClientPAT keeps a working PAT for the Login UI at outputPath. An existing file is
// reused only if Zitadel still accepts its token: after Zitadel's database is re-initialized the
// file survives on the host bind mount, but its token belongs to the old instance, and the Login
// UI would fail at startup with Errors.Token.Invalid.
func ensureLoginClientPAT(ctx context.Context, baseURL string, token string, userID string, outputPath string) error {
	if existing, err := os.ReadFile(outputPath); err == nil {
		valid, err := patIsValid(ctx, baseURL, strings.TrimSpace(string(existing)))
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
	if _, err := doJSON(ctx, http.MethodPost, baseURL, path, token, map[string]any{
		"expirationDate": "2099-01-01T00:00:00Z",
	}, &result); err != nil {
		return err
	}
	if result.Token == "" {
		return fmt.Errorf("zitadel returned an empty PAT")
	}
	if err := os.WriteFile(outputPath, []byte(result.Token), 0o600); err != nil {
		return fmt.Errorf("failed to write login-client PAT: %w", err)
	}
	return nil
}

// patIsValid reports whether Zitadel accepts pat. A 401 means it doesn't (revoked, expired, or
// issued by a previous instance); any other failure is returned as an error rather than guessed at.
func patIsValid(ctx context.Context, baseURL string, pat string) (bool, error) {
	if pat == "" {
		return false, nil
	}
	status, err := doJSON(ctx, http.MethodGet, baseURL, "/auth/v1/users/me", pat, nil, nil)
	if err == nil {
		return true, nil
	}
	if status == http.StatusUnauthorized {
		return false, nil
	}
	return false, err
}

func ensureLoginV2Feature(ctx context.Context, baseURL string, token string, baseURI string) error {
	_, err := doJSON(ctx, http.MethodPut, baseURL, "/v2/features/instance", token, map[string]any{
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

func ensureLoginPolicyLockdown(ctx context.Context, baseURL string, token string, defaultRedirectURI string) error {
	desired := map[string]any{
		"allowRegister":      false,
		"hidePasswordReset":  true,
		"defaultRedirectUri": defaultRedirectURI,
	}

	var current struct {
		Policy map[string]any `json:"policy"`
	}
	if _, err := doJSON(ctx, http.MethodGet, baseURL, "/admin/v1/policies/login", token, nil, &current); err != nil {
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

	if _, err := doJSON(ctx, http.MethodPut, baseURL, "/admin/v1/policies/login", token, update, nil); err != nil {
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

func ensurePasswordChangeNotificationDisabled(ctx context.Context, baseURL string, token string) error {
	var current struct {
		Policy struct {
			PasswordChange bool `json:"passwordChange"`
		} `json:"policy"`
	}
	if _, err := doJSON(ctx, http.MethodGet, baseURL, "/admin/v1/policies/notification", token, nil, &current); err != nil {
		return fmt.Errorf("failed to read notification policy: %w", err)
	}
	if !current.Policy.PasswordChange {
		return nil
	}
	if _, err := doJSON(ctx, http.MethodPut, baseURL, "/admin/v1/policies/notification", token, map[string]any{
		"passwordChange": false,
	}, nil); err != nil {
		return fmt.Errorf("failed to update notification policy: %w", err)
	}
	log.Printf("bootstrap-service: disabled Zitadel's password-change notification email")
	return nil
}

type smtpSettings struct {
	Host          string
	SenderAddress string
	SenderName    string
	User          string
	Password      string
	TLS           bool
}

func ensureSMTPProvider(ctx context.Context, baseURL string, token string, settings smtpSettings) error {
	var existing struct {
		Result []struct {
			ID            string `json:"id"`
			Host          string `json:"host"`
			SenderAddress string `json:"senderAddress"`
			State         string `json:"state"`
		} `json:"result"`
	}
	if _, err := doJSON(ctx, http.MethodPost, baseURL, "/admin/v1/smtp/_search", token, map[string]any{}, &existing); err != nil {
		return fmt.Errorf("failed to list SMTP providers: %w", err)
	}

	providerID := ""
	for _, provider := range existing.Result {
		if provider.Host == settings.Host && provider.SenderAddress == settings.SenderAddress {
			if provider.State == "SMTP_CONFIG_ACTIVE" {
				return nil
			}
			providerID = provider.ID
			break
		}
	}

	if providerID == "" {
		var created struct {
			ID string `json:"id"`
		}
		if _, err := doJSON(ctx, http.MethodPost, baseURL, "/admin/v1/smtp", token, map[string]any{
			"description":   "Skool " + settings.Host,
			"senderAddress": settings.SenderAddress,
			"senderName":    settings.SenderName,
			"host":          settings.Host,
			"user":          settings.User,
			"password":      settings.Password,
			"tls":           settings.TLS,
		}, &created); err != nil {
			return fmt.Errorf("failed to add SMTP provider: %w", err)
		}
		if created.ID == "" {
			return fmt.Errorf("zitadel returned no id for the new SMTP provider")
		}
		providerID = created.ID
	}

	path := fmt.Sprintf("/admin/v1/smtp/%s/_activate", url.PathEscape(providerID))
	if _, err := doJSON(ctx, http.MethodPost, baseURL, path, token, map[string]any{}, nil); err != nil {
		return fmt.Errorf("failed to activate SMTP provider %s: %w", providerID, err)
	}
	log.Printf("bootstrap-service: activated SMTP provider %s (%s)", providerID, settings.Host)
	return nil
}

// ensureSeedUsers creates the demo users and grants each its role on projectID.
func ensureSeedUsers(ctx context.Context, baseURL string, projectID string, tokens zitadelClient.TokenSource) error {
	var users []zitadel.SeedUserRecord
	if err := json.Unmarshal(zitadel.SeedUsersJSON, &users); err != nil {
		return fmt.Errorf("failed to decode embedded seed users JSON: %w", err)
	}

	client := zitadelClient.NewClient(baseURL, "", projectID, "", "", tokens, hostHeaderOverride)
	for _, u := range users {
		attrs := map[string]any{
			"tenant_id":        u.TenantID,
			"tenant_subdomain": u.Subdomain,
			"role":             u.Role,
		}
		if _, err := client.EnsureUser(ctx, u.Username, u.Email, u.FirstName, u.LastName, u.Password, u.Role, attrs); err != nil {
			log.Printf("bootstrap-service: warning: failed to ensure seed user %s: %v", u.Username, err)
			continue
		}
		log.Printf("bootstrap-service: ensured seed user %s", u.Username)
	}
	return nil
}

func findProjectByName(ctx context.Context, baseURL string, token string, name string) (string, error) {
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
	if _, err := doJSON(ctx, http.MethodPost, baseURL, "/management/v1/projects/_search", token, body, &result); err != nil {
		return "", err
	}
	if len(result.Result) == 0 {
		return "", nil
	}
	return result.Result[0].ID, nil
}

func ensureProject(ctx context.Context, baseURL string, token string, name string) (string, error) {
	if existingID, err := findProjectByName(ctx, baseURL, token, name); err == nil && existingID != "" {
		return existingID, nil
	}

	var result struct {
		ID string `json:"id"`
	}
	_, err := doJSON(ctx, http.MethodPost, baseURL, "/management/v1/projects", token, map[string]any{
		"name":                 name,
		"projectRoleAssertion": true,
	}, &result)
	if err != nil && !isAlreadyExists(err) {
		return "", err
	}
	if result.ID != "" {
		return result.ID, nil
	}
	return findProjectByName(ctx, baseURL, token, name)
}

func findApplicationByName(ctx context.Context, baseURL string, token string, projectID string, name string) (string, error) {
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
	if _, err := doJSON(ctx, http.MethodPost, baseURL, path, token, body, &result); err != nil {
		return "", err
	}
	for _, app := range result.Result {
		if app.OIDCConfig.ClientID != "" {
			return app.OIDCConfig.ClientID, nil
		}
	}
	return "", nil
}

func ensureApplication(ctx context.Context, baseURL string, token string, projectID string, name string) (clientID string, err error) {
	if existingClientID, err := findApplicationByName(ctx, baseURL, token, projectID, name); err == nil && existingClientID != "" {
		return existingClientID, nil
	}

	var result struct {
		ClientID string `json:"clientId"`
	}
	path := fmt.Sprintf("/management/v1/projects/%s/apps/oidc", url.PathEscape(projectID))
	_, err = doJSON(ctx, http.MethodPost, baseURL, path, token, map[string]any{
		"name":                     name,
		"redirectUris":             []string{envOr("ZITADEL_APP_REDIRECT_URI", "http://auth-service:8081/internal/zitadel/callback")},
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
	return findApplicationByName(ctx, baseURL, token, projectID, name)
}

// ensureProjectRoleAssertion makes Zitadel include the user's project roles in tokens issued for
// the project, so a token says which role (SCHOOL_ADMIN, TEACHER, ...) its user has.
func ensureProjectRoleAssertion(ctx context.Context, baseURL string, token string, projectID string) error {
	var current struct {
		Project map[string]any `json:"project"`
	}
	path := fmt.Sprintf("/management/v1/projects/%s", url.PathEscape(projectID))
	if _, err := doJSON(ctx, http.MethodGet, baseURL, path, token, nil, &current); err != nil {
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
	if _, err := doJSON(ctx, http.MethodPut, baseURL, path, token, update, nil); err != nil {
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

// ensureAccessTokenRoleAssertion makes the named app put the project roles into its access tokens.
func ensureAccessTokenRoleAssertion(ctx context.Context, baseURL string, token string, projectID string, name string) error {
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
	if _, err := doJSON(ctx, http.MethodPost, baseURL, searchPath, token, search, &found); err != nil {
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
	if _, err := doJSON(ctx, http.MethodPut, baseURL, path, token, update, nil); err != nil {
		return fmt.Errorf("failed to enable access token role assertion: %w", err)
	}
	return nil
}

func ensureProjectRole(ctx context.Context, baseURL string, token string, projectID string, roleKey string) error {
	path := fmt.Sprintf("/management/v1/projects/%s/roles", url.PathEscape(projectID))
	_, err := doJSON(ctx, http.MethodPost, baseURL, path, token, map[string]any{
		"roleKey":     roleKey,
		"displayName": roleKey,
		"group":       "skool-management",
	}, nil)
	if err != nil && !isAlreadyExists(err) {
		return err
	}
	return nil
}

func writeOutputEnvFile(path string, values map[string]string) error {
	var b strings.Builder
	b.WriteString("# Generated by cmd/bootstrap-service — read by auth-service/api-gateway at startup (Phase 3).\n")
	for k, v := range values {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(v)
		b.WriteString("\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

func ensureSeedTenants(ctx context.Context, dbURL string) error {
	var tenantRecords []tenants.SeedTenantRecord
	if err := json.Unmarshal(tenants.SeedTenantsJSON, &tenantRecords); err != nil {
		return fmt.Errorf("failed to decode embedded seed tenants JSON: %w", err)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("failed to connect to tenant database: %w", err)
	}
	defer pool.Close()

	var tableExists bool
	for range 15 {
		err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name = 'tenants')").Scan(&tableExists)
		if err == nil && tableExists {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if !tableExists {
		return fmt.Errorf("tenants table does not exist after waiting")
	}

	for _, t := range tenantRecords {
		var exists bool
		if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM tenants WHERE subdomain = $1)", t.Subdomain).Scan(&exists); err != nil {
			log.Printf("bootstrap-service: warning: failed to check tenant %s: %v", t.Subdomain, err)
			continue
		}
		if exists {
			log.Printf("bootstrap-service: tenant %s already exists, skipping", t.Subdomain)
			continue
		}

		brandingJSON, _ := json.Marshal(t.Branding)
		quotaJSON, _ := json.Marshal(t.Quota)
		if len(quotaJSON) == 0 {
			quotaJSON = []byte("{}")
		}
		if len(brandingJSON) == 0 {
			brandingJSON = []byte("{}")
		}
		trialEndsAt := time.Now().Add(30 * 24 * time.Hour)
		now := time.Now()

		query := `INSERT INTO tenants (
			id, name, subdomain, custom_domain, registration_no, email, phone, address,
			country, currency, timezone, status, plan_id, quota_json, branding_json,
			max_students, max_teachers, max_storage_mb, primary_color, secondary_color,
			logo_url, favicon_url, onboarding_step, trial_ends_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26)
		ON CONFLICT (subdomain) DO NOTHING`

		_, err := pool.Exec(ctx, query,
			t.ID, t.Name, t.Subdomain, t.CustomDomain, t.RegistrationNumber, t.Email, t.Phone, t.Address,
			"US", "USD", "UTC", t.Status, t.PlanID, quotaJSON, brandingJSON,
			1500, 100, 50000, t.Branding.PrimaryColor, t.Branding.AccentColor,
			t.Branding.LogoURL, "", t.OnboardingStep, trialEndsAt, now, now,
		)
		if err != nil {
			log.Printf("bootstrap-service: warning: failed to insert seed tenant %s: %v", t.Subdomain, err)
			continue
		}
		log.Printf("bootstrap-service: ensured seed tenant %s (%s)", t.Subdomain, t.Name)
	}

	return nil
}

func ensureSeedPlatformSettings(ctx context.Context, dbURL string) error {
	var settings platformDomain.PlatformSettings
	if err := json.Unmarshal(platform.DefaultSettingsJSON, &settings); err != nil {
		return fmt.Errorf("failed to decode platform settings JSON: %w", err)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("failed to connect to platform database: %w", err)
	}
	defer pool.Close()

	var tableExists bool
	for range 15 {
		err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_name = 'platform_settings')").Scan(&tableExists)
		if err == nil && tableExists {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if !tableExists {
		return fmt.Errorf("platform_settings table does not exist after waiting")
	}

	var exists bool
	if err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM platform_settings WHERE id = 'global_settings')").Scan(&exists); err != nil {
		return fmt.Errorf("failed to check platform settings: %w", err)
	}
	if exists {
		log.Printf("bootstrap-service: platform settings already exist, skipping")
		return nil
	}

	generalBytes, _ := json.Marshal(settings.General)
	securityBytes, _ := json.Marshal(settings.Security)
	storageBytes, _ := json.Marshal(settings.Storage)
	subBytes, _ := json.Marshal(settings.Subscription)
	flagsBytes, _ := json.Marshal(settings.FeatureFlags)
	smtpBytes, _ := json.Marshal(settings.SMTP)
	smsBytes, _ := json.Marshal(settings.SMS)
	locBytes, _ := json.Marshal(settings.Localization)
	maintBytes, _ := json.Marshal(settings.Maintenance)
	backupBytes, _ := json.Marshal(settings.BackupSchedule)

	query := `
		INSERT INTO platform_settings (
			id, general, security_policy, storage_config, subscription_defaults, feature_flags,
			smtp_config, sms_config, localization, maintenance, backup_schedule, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW())
		ON CONFLICT (id) DO NOTHING`

	_, err = pool.Exec(ctx, query,
		"global_settings",
		generalBytes, securityBytes, storageBytes, subBytes, flagsBytes,
		smtpBytes, smsBytes, locBytes, maintBytes, backupBytes,
	)
	if err != nil {
		return fmt.Errorf("failed to insert default platform settings: %w", err)
	}
	log.Printf("bootstrap-service: ensured default platform settings (global_settings)")
	return nil
}
