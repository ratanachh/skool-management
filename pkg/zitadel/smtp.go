package zitadel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

const (
	emailProviderActive = "EMAIL_PROVIDER_ACTIVE"
	// alreadyDeactivatedID is what Zitadel answers when deactivating an inactive provider.
	alreadyDeactivatedID = "COMMAND-km8g3"
	// fingerprintPrefix starts the description of a provider this code created.
	fingerprintPrefix = "Skool platform settings "
)

// SMTPProvider is the mail server Zitadel uses for the mail it sends itself, such as password resets.
type SMTPProvider struct {
	// Host is host:port.
	Host          string
	SenderAddress string
	SenderName    string
	User          string
	Password      string
	TLS           bool
}

// fingerprint identifies these exact settings without revealing them: it's keyed, so someone who can
// read Zitadel's provider list can't use it to test password guesses.
func (p SMTPProvider) fingerprint(key string) string {
	mac := hmac.New(sha256.New, []byte(key))
	for _, field := range []string{p.Host, p.SenderAddress, p.SenderName, p.User, p.Password, strconv.FormatBool(p.TLS)} {
		mac.Write([]byte(strconv.Itoa(len(field)) + ":" + field))
	}
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

type emailProviderRecord struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	Description string `json:"description"`
}

func (c *Client) listEmailProviders(ctx context.Context) ([]emailProviderRecord, error) {
	var found struct {
		Result []emailProviderRecord `json:"result"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/admin/v1/email/_search", map[string]any{}, &found); err != nil {
		return nil, fmt.Errorf("failed to list email providers: %w", err)
	}
	return found.Result, nil
}

// SyncSMTPProvider makes provider the one Zitadel sends with. fingerprintKey is a secret used to tell
// whether settings changed. Safe to repeat: matching settings change nothing.
//
// It replaces a changed provider rather than updating it. On Zitadel v4.19.4, updating a provider's
// password returns 200 but leaves its readable state, which sending relies on, stuck on the old values,
// and blocks that provider's later changes too; the dedicated password route answers 404. Verified
// against a live instance, on both /admin/v1/smtp and /admin/v1/email. Creating one with a password
// works, so nothing here ever updates one.
func (c *Client) SyncSMTPProvider(ctx context.Context, provider SMTPProvider, fingerprintKey string) error {
	existing, err := c.listEmailProviders(ctx)
	if err != nil {
		return err
	}
	description := fingerprintPrefix + provider.fingerprint(fingerprintKey)

	var targetID string
	active := false
	for _, record := range existing {
		if record.Description == description {
			targetID, active = record.ID, record.State == emailProviderActive
			break
		}
	}
	if targetID == "" {
		var created struct {
			ID string `json:"id"`
		}
		body := map[string]any{
			"description":   description,
			"senderAddress": provider.SenderAddress,
			"senderName":    provider.SenderName,
			"host":          provider.Host,
			"user":          provider.User,
			"password":      provider.Password,
			"tls":           provider.TLS,
		}
		if err := c.doJSON(ctx, http.MethodPost, "/admin/v1/email/smtp", body, &created); err != nil {
			return fmt.Errorf("failed to add email provider: %w", err)
		}
		if created.ID == "" {
			return errors.New("zitadel returned no id for the new email provider")
		}
		targetID = created.ID
	}
	if !active {
		if err := c.doJSON(ctx, http.MethodPost, "/admin/v1/email/"+url.PathEscape(targetID)+"/_activate", map[string]any{}, nil); err != nil {
			return fmt.Errorf("failed to activate email provider %s: %w", targetID, err)
		}
	}

	// Only now that the new one is live, so a failure along the way can't leave Zitadel with none.
	for _, record := range existing {
		if record.ID == targetID {
			continue
		}
		if err := c.doJSON(ctx, http.MethodDelete, "/admin/v1/email/"+url.PathEscape(record.ID), nil, nil); err != nil {
			return fmt.Errorf("failed to remove old email provider %s: %w", record.ID, err)
		}
	}
	return nil
}

// DisableSMTP deactivates Zitadel's active provider, for when email is turned off.
func (c *Client) DisableSMTP(ctx context.Context) error {
	existing, err := c.listEmailProviders(ctx)
	if err != nil {
		return err
	}
	for _, record := range existing {
		if record.State != emailProviderActive {
			continue
		}
		err := c.doJSON(ctx, http.MethodPost, "/admin/v1/email/"+url.PathEscape(record.ID)+"/_deactivate", map[string]any{}, nil)
		var apiErr *APIError
		if err != nil && !(errors.As(err, &apiErr) && apiErr.ID == alreadyDeactivatedID) {
			return fmt.Errorf("failed to deactivate email provider %s: %w", record.ID, err)
		}
	}
	return nil
}
