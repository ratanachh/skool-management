package infrastructure

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"sort"

	"github.com/ratanachh/skool-management/internal/bootstrap/domain"
)

// Users returns what creates users in the project projectID, as the service account behind token.
func (z *ZitadelAdmin) Users(token string, projectID string) domain.UserEnsurer {
	return &zitadelUsers{admin: z, token: token, projectID: projectID}
}

// zitadelUsers ensures users in one project. Each part of a user (the login, its metadata, its
// role grant) is checked and put right on every call, so a call that failed part way through is
// completed by the next one and never creates the user twice.
type zitadelUsers struct {
	admin     *ZitadelAdmin
	token     string
	projectID string
}

// EnsureUser makes sure the user called username exists with the metadata JWTValidator reads
// (tenant_id, tenant_subdomain, role) and role as its only role on the project. A user who exists
// keeps their password, so changing it after signing in is not undone by the next run.
func (u *zitadelUsers) EnsureUser(ctx context.Context, username string, email string, firstName string, lastName string, password string, role string, attributes map[string]any) (string, error) {
	userID, err := u.findUser(ctx, username)
	if err != nil {
		return "", err
	}
	if userID == "" {
		if userID, err = u.createUser(ctx, username, email, firstName, lastName, password); err != nil {
			return "", err
		}
	}
	metadata := map[string]string{
		"tenant_id":        fmt.Sprintf("%v", attributes["tenant_id"]),
		"tenant_subdomain": fmt.Sprintf("%v", attributes["tenant_subdomain"]),
		"role":             role,
	}
	if err := u.setMetadata(ctx, userID, metadata); err != nil {
		return "", fmt.Errorf("failed to set metadata for zitadel user %s: %w", userID, err)
	}
	if err := u.ensureGrant(ctx, userID, role); err != nil {
		return "", fmt.Errorf("failed to grant role %s to zitadel user %s: %w", role, userID, err)
	}
	return userID, nil
}

// findUser returns the ID of the user called username, or "" when there is none. A failed search is
// an error: going on to create the user would only meet a conflict.
func (u *zitadelUsers) findUser(ctx context.Context, username string) (string, error) {
	body := map[string]any{
		"queries": []map[string]any{
			{"userNameQuery": map[string]any{"userName": username, "method": "TEXT_QUERY_METHOD_EQUALS"}},
		},
	}
	var result struct {
		Result []struct {
			UserID string `json:"userId"`
		} `json:"result"`
	}
	if _, err := u.admin.doJSON(ctx, http.MethodPost, "/v2/users", u.token, body, &result); err != nil {
		return "", fmt.Errorf("failed to search for zitadel user %s: %w", username, err)
	}
	if len(result.Result) == 0 {
		return "", nil
	}
	return result.Result[0].UserID, nil
}

// createUser creates the login. A conflict means an earlier attempt created it and its answer was
// lost, so the user is looked up again.
func (u *zitadelUsers) createUser(ctx context.Context, username string, email string, firstName string, lastName string, password string) (string, error) {
	body := map[string]any{
		"username": username,
		"profile":  map[string]any{"givenName": firstName, "familyName": lastName},
		"email":    map[string]any{"email": email, "isVerified": true},
		"password": map[string]any{"password": password, "changeRequired": false},
	}
	var result struct {
		UserID string `json:"userId"`
	}
	_, err := u.admin.doJSON(ctx, http.MethodPost, "/v2/users/human", u.token, body, &result)
	if err != nil && !isAlreadyExists(err) {
		return "", fmt.Errorf("failed to create zitadel user %s: %w", username, err)
	}
	if result.UserID != "" {
		return result.UserID, nil
	}
	return u.admin.foundAfterConflict(u.findUser(ctx, username))
}

// setMetadata sets the user's metadata entries; setting a value it already has changes nothing.
func (u *zitadelUsers) setMetadata(ctx context.Context, userID string, metadata map[string]string) error {
	keys := make([]string, 0, len(metadata))
	for k := range metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]map[string]string, 0, len(metadata))
	for _, k := range keys {
		entries = append(entries, map[string]string{"key": k, "value": base64.StdEncoding.EncodeToString([]byte(metadata[k]))})
	}
	path := fmt.Sprintf("/v2/users/%s/metadata", url.PathEscape(userID))
	_, err := u.admin.doJSON(ctx, http.MethodPost, path, u.token, map[string]any{"metadata": entries}, nil)
	return err
}

// ensureGrant makes roleKey the user's only role on the project: it creates the grant if there is
// none and replaces the roles of one that differs.
func (u *zitadelUsers) ensureGrant(ctx context.Context, userID string, roleKey string) error {
	var found struct {
		Result []struct {
			ID       string   `json:"id"`
			RoleKeys []string `json:"roleKeys"`
		} `json:"result"`
	}
	search := map[string]any{
		"queries": []map[string]any{
			{"userIdQuery": map[string]any{"userId": userID}},
			{"projectIdQuery": map[string]any{"projectId": u.projectID}},
		},
	}
	if _, err := u.admin.doJSON(ctx, http.MethodPost, "/management/v1/users/grants/_search", u.token, search, &found); err != nil {
		return fmt.Errorf("failed to search user grants: %w", err)
	}
	roleKeys := []string{roleKey}
	if len(found.Result) == 0 {
		path := fmt.Sprintf("/management/v1/users/%s/grants", url.PathEscape(userID))
		_, err := u.admin.doJSON(ctx, http.MethodPost, path, u.token, map[string]any{"projectId": u.projectID, "roleKeys": roleKeys}, nil)
		if isAlreadyExists(err) {
			// Made by an attempt whose answer was lost, with these roles, but not listed yet.
			return domain.Transient(errNotVisibleYet)
		}
		if err != nil {
			return fmt.Errorf("failed to create user grant: %w", err)
		}
		return nil
	}
	grant := found.Result[0]
	if len(grant.RoleKeys) == 1 && grant.RoleKeys[0] == roleKey {
		return nil
	}
	path := fmt.Sprintf("/management/v1/users/%s/grants/%s", url.PathEscape(userID), url.PathEscape(grant.ID))
	if _, err := u.admin.doJSON(ctx, http.MethodPut, path, u.token, map[string]any{"roleKeys": roleKeys}, nil); err != nil {
		return fmt.Errorf("failed to update user grant: %w", err)
	}
	return nil
}
