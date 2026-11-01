package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"go.uber.org/zap"
)

// EventAuthPasswordChanged is auth-service's auth.user.password_changed.v1 event. Its payload
// shape is mirrored locally (passwordChangedPayload) rather than importing auth-service's domain.
const EventAuthPasswordChanged = "auth.user.password_changed.v1"

type passwordChangedPayload struct {
	UserID    string `json:"user_id"`
	TenantID  string `json:"tenant_id"`
	Subdomain string `json:"subdomain"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	FullName  string `json:"full_name"`
	Method    string `json:"method"`
	Unlocked  bool   `json:"unlocked"`
	LoginHint string `json:"login_hint"`
}

// Mailer sends with the mail settings of the given school. Satisfied by *mailer.TenantDynamic.
type Mailer interface {
	SendForTenant(ctx context.Context, tenantID string, msg mailer.Message) error
}

// AccountNotifier emails users about security-relevant changes to their own account. It replaces
// Zitadel's built-in "password changed" email, whose sign-in button is hard-coded to the Zitadel
// Console and can't carry the user's school.
type AccountNotifier struct {
	mailer     Mailer
	webBaseURL string
	now        func() time.Time
	info       PlatformInfoSource
}

// defaultPlatformName is used until a platform name can be read.
const defaultPlatformName = "Skool"

// PlatformInfoSource reads the platform's public identity. Satisfied by *platformclient.Client.
type PlatformInfoSource interface {
	GetPublicInfo(ctx context.Context) (*platformclient.PublicInfo, error)
}

// UsePlatformName has emails use the platform's configured name.
func (n *AccountNotifier) UsePlatformName(source PlatformInfoSource) {
	n.info = source
}

// platformName returns the configured name. A security email is never held back for want of it.
func (n *AccountNotifier) platformName(ctx context.Context) string {
	if n.info == nil {
		return defaultPlatformName
	}
	info, err := n.info.GetPublicInfo(ctx)
	if err != nil {
		logger.Warn("Could not read the platform name for an email", zap.Error(err))
		return defaultPlatformName
	}
	if name := strings.TrimSpace(info.PlatformName); name != "" {
		return name
	}
	return defaultPlatformName
}

func NewAccountNotifier(m Mailer, webBaseURL string) *AccountNotifier {
	return &AccountNotifier{mailer: m, webBaseURL: strings.TrimRight(webBaseURL, "/"), now: time.Now}
}

// HandleAuthEvent reacts to auth-service events. An event that can't be turned into an email
// (malformed payload, template error) is dropped as a permanent failure. A failed send is
// returned as an error so the bus retries it with backoff (see eventbus.RetryDelay), riding out
// a short SMTP outage; the inbox keeps a retried event from being emailed twice.
func (n *AccountNotifier) HandleAuthEvent(ctx context.Context, evt eventbus.Event) error {
	if evt.Type != EventAuthPasswordChanged {
		return nil
	}
	var p passwordChangedPayload
	if err := json.Unmarshal(evt.Payload, &p); err != nil {
		return eventbus.Permanent(fmt.Errorf("malformed password-changed event %s: %w", evt.ID, err))
	}
	if p.Email == "" {
		logger.Warn("Password-changed event has no email address", zap.String("user_id", p.UserID))
		return nil
	}

	msg, err := n.passwordChangedMessage(p, n.platformName(ctx))
	if err != nil {
		return eventbus.Permanent(fmt.Errorf("failed to render password-changed email for user %s: %w", p.UserID, err))
	}
	if err := n.mailer.SendForTenant(ctx, p.TenantID, msg); err != nil {
		// Retrying can't help until someone turns email on, and this event shouldn't wait for that.
		if errors.Is(err, mailer.ErrDisabled) {
			logger.Warn("Email is turned off in platform settings: password-changed email not sent", zap.String("user_id", p.UserID))
			return nil
		}
		return fmt.Errorf("failed to send password-changed email to user %s: %w", p.UserID, err)
	}
	logger.Info("Sent password-changed email", zap.String("user_id", p.UserID), zap.String("method", p.Method))
	return nil
}

// LoginURL is the web client's sign-in page for the user's school. hint is auth-service's signed
// login-hint token: the page resolves it to the account's current email and pre-fills the form, so
// no username or email appears in the link itself.
func (n *AccountNotifier) LoginURL(hint string, subdomain string) string {
	query := url.Values{}
	if subdomain != "" {
		query.Set("tenant", subdomain)
	}
	if hint != "" {
		query.Set("hint", hint)
	}
	loginURL := n.webBaseURL + "/login"
	if encoded := query.Encode(); encoded != "" {
		loginURL += "?" + encoded
	}
	return loginURL
}

type passwordChangedView struct {
	Platform  string
	Name      string
	Username  string
	ChangedAt string
	Reset     bool
	Unlocked  bool
	LoginURL  string
}

func (n *AccountNotifier) passwordChangedMessage(p passwordChangedPayload, platformName string) (mailer.Message, error) {
	name := strings.TrimSpace(p.FullName)
	if name == "" {
		name = p.Username
	}
	view := passwordChangedView{
		Platform:  platformName,
		Name:      name,
		Username:  p.Username,
		ChangedAt: n.now().UTC().Format("2 Jan 2006, 15:04 UTC"),
		Reset:     p.Method == "reset",
		Unlocked:  p.Unlocked,
		LoginURL:  n.LoginURL(p.LoginHint, p.Subdomain),
	}

	var text, html bytes.Buffer
	if err := passwordChangedText.Execute(&text, view); err != nil {
		return mailer.Message{}, fmt.Errorf("failed to render text body: %w", err)
	}
	if err := passwordChangedHTML.Execute(&html, view); err != nil {
		return mailer.Message{}, fmt.Errorf("failed to render HTML body: %w", err)
	}
	return mailer.Message{
		To:     p.Email,
		ToName: strings.NewReplacer("\r", " ", "\n", " ").Replace(name),
		// A name with a line break would otherwise be able to add mail headers.
		Subject:  "Your " + strings.NewReplacer("\r", " ", "\n", " ").Replace(platformName) + " password was changed",
		TextBody: text.String(),
		HTMLBody: html.String(),
	}, nil
}

// The text template goes through html/template too (harmless for plain text: it only escapes
// HTML-special characters in the user's name, which a mail client shows verbatim anyway).
var passwordChangedText = template.Must(template.New("text").Parse(`Hello {{.Name}},

The password for your {{.Platform}} account ({{.Username}}) was {{if .Reset}}reset{{else}}changed{{end}} on {{.ChangedAt}}.{{if .Unlocked}} Your account, which was locked after too many failed sign-in attempts, has been unlocked.{{end}}

Sign in with your new password:
{{.LoginURL}}

If you didn't make this change, reset your password right away and contact your school administrator.
`))

var passwordChangedHTML = template.Must(template.New("html").Parse(`<!doctype html>
<html><body style="margin:0;padding:24px;background:#f4f4f5;font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;color:#18181b">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center">
<table role="presentation" width="100%" style="max-width:480px;background:#ffffff;border-radius:12px;padding:32px" cellpadding="0" cellspacing="0">
<tr><td>
<h1 style="font-size:20px;margin:0 0 16px">Your password was {{if .Reset}}reset{{else}}changed{{end}}</h1>
<p style="font-size:15px;line-height:1.5;margin:0 0 12px">Hello {{.Name}},</p>
<p style="font-size:15px;line-height:1.5;margin:0 0 12px">The password for your {{.Platform}} account (<strong>{{.Username}}</strong>) was {{if .Reset}}reset{{else}}changed{{end}} on {{.ChangedAt}}.</p>
{{if .Unlocked}}<p style="font-size:15px;line-height:1.5;margin:0 0 12px">Your account, which was locked after too many failed sign-in attempts, has been unlocked.</p>{{end}}
<p style="margin:24px 0"><a href="{{.LoginURL}}" style="display:inline-block;background:#16c589;color:#ffffff;text-decoration:none;font-weight:600;padding:12px 24px;border-radius:999px">Sign in</a></p>
<p style="font-size:13px;line-height:1.5;color:#71717a;margin:0">If you didn't make this change, reset your password right away and contact your school administrator.</p>
</td></tr></table>
</td></tr></table>
</body></html>
`))
