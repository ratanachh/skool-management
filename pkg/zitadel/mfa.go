package zitadel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	"github.com/ratanachh/skool-management/pkg/iamclaims"
)

// zitadelInvalidOTPErrorID is Zitadel's error for a wrong one-time code, on both the session check
// and registration verification (confirmed against a live v4 instance).
const zitadelInvalidOTPErrorID = "EVENT-8isk2"

func classifyOTPError(err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.ID == zitadelInvalidOTPErrorID {
		return fmt.Errorf("%w: %w", iamclaims.ErrInvalidOTP, err)
	}
	return err
}

// HasTOTP reports whether the user has a verified authenticator app.
func (c *Client) HasTOTP(ctx context.Context, userID string) (bool, error) {
	var result struct {
		AuthMethodTypes []string `json:"authMethodTypes"`
	}
	path := "/v2/users/" + url.PathEscape(userID) + "/authentication_methods"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &result); err != nil {
		return false, fmt.Errorf("failed to read authentication methods of user %s: %w", userID, err)
	}
	return slices.Contains(result.AuthMethodTypes, "AUTHENTICATION_METHOD_TYPE_TOTP"), nil
}

// RegisterTOTP starts adding an authenticator app and returns its otpauth URI and secret. The app
// isn't active until VerifyTOTPRegistration succeeds.
func (c *Client) RegisterTOTP(ctx context.Context, userID string) (uri string, secret string, err error) {
	var result struct {
		URI    string `json:"uri"`
		Secret string `json:"secret"`
	}
	path := "/v2/users/" + url.PathEscape(userID) + "/totp"
	if err := c.doJSON(ctx, http.MethodPost, path, map[string]any{}, &result); err != nil {
		return "", "", fmt.Errorf("failed to register authenticator for user %s: %w", userID, err)
	}
	return result.URI, result.Secret, nil
}

// VerifyTOTPRegistration activates a registered authenticator app with a code from it.
func (c *Client) VerifyTOTPRegistration(ctx context.Context, userID string, code string) error {
	path := "/v2/users/" + url.PathEscape(userID) + "/totp/verify"
	if err := c.doJSON(ctx, http.MethodPost, path, map[string]any{"code": code}, nil); err != nil {
		return fmt.Errorf("failed to verify authenticator for user %s: %w", userID, classifyOTPError(err))
	}
	return nil
}

// CheckTOTP verifies a code from the user's authenticator app, through a session that exists only
// for this check and is deleted straight after.
func (c *Client) CheckTOTP(ctx context.Context, userID string, code string) error {
	body := map[string]any{
		"checks": map[string]any{
			"user": map[string]any{"userId": userID},
			"totp": map[string]any{"code": code},
		},
	}
	var result sessionCheckResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v2/sessions", body, &result); err != nil {
		return fmt.Errorf("failed to check authenticator code for user %s: %w", userID, classifyOTPError(err))
	}
	// The check already passed, and a leftover session grants nothing: it was never finalized.
	_ = c.doJSON(ctx, http.MethodDelete, "/v2/sessions/"+url.PathEscape(result.SessionID), map[string]any{"sessionToken": result.SessionToken}, nil)
	return nil
}

// RemoveTOTP removes the user's authenticator app, so they enroll a new one at next sign-in.
func (c *Client) RemoveTOTP(ctx context.Context, userID string) error {
	path := "/v2/users/" + url.PathEscape(userID) + "/totp"
	if err := c.doJSON(ctx, http.MethodDelete, path, nil, nil); err != nil {
		return fmt.Errorf("failed to remove authenticator of user %s: %w", userID, err)
	}
	return nil
}
