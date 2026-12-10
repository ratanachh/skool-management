package service

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"go.uber.org/zap"
)

// DefaultWebBaseURL is used when config leaves web.base_url empty.
const DefaultWebBaseURL = "http://localhost:3000"

// DefaultResetEmailCooldown is the minimum gap between two reset emails for the same account, so
// the public forgot-password endpoint can't be used to flood someone's inbox.
const DefaultResetEmailCooldown = time.Minute

type ForgotPasswordDTO struct {
	Email string `json:"email" example:"principal@greenwood.edu"`
}

type ResetPasswordDTO struct {
	UserID      string `json:"user_id" example:"395210759778336774"`
	Code        string `json:"code" example:"8K2QWE"`
	NewPassword string `json:"new_password" example:"N3w-Passw0rd!"`
}

type ChangePasswordDTO struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// resetThrottle remembers when each account last got a reset email. In-memory and per instance:
// good enough to stop inbox flooding; the gateway's per-IP rate limit covers request volume.
type resetThrottle struct {
	mu       sync.Mutex
	cooldown time.Duration
	lastSent map[string]time.Time
}

func newResetThrottle(cooldown time.Duration) *resetThrottle {
	return &resetThrottle{cooldown: cooldown, lastSent: make(map[string]time.Time)}
}

// allow reports whether key may receive another email now, recording the send if so.
func (t *resetThrottle) allow(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.lastSent[key]; ok && now.Sub(last) < t.cooldown {
		return false
	}
	if len(t.lastSent) > 10_000 {
		for k, sentAt := range t.lastSent {
			if now.Sub(sentAt) >= t.cooldown {
				delete(t.lastSent, k)
			}
		}
	}
	t.lastSent[key] = now
	return true
}

// RequestPasswordReset emails a reset link to the account with this email in the caller's school.
// It deliberately returns nil whether or not such an account exists (and even if sending fails),
// so the public endpoint can't be used to discover which emails have accounts. Failures are logged.
func (s *AuthService) RequestPasswordReset(ctx context.Context, tenantID string, subdomain string, email string, ipAddress string, userAgent string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return fmt.Errorf("%w: email is required", domain.ErrInvalidInput)
	}

	user, err := s.userRepo.FindByEmailInTenant(ctx, tenantID, subdomain, email)
	if err != nil {
		if !errors.Is(err, domain.ErrUserNotFound) {
			logger.Error("Password reset lookup failed", zap.String("tenant_id", tenantID), zap.Error(err))
		}
		return nil
	}
	if user.ExternalID == "" {
		logger.Warn("Password reset requested for user with no linked identity", zap.String("user_id", user.ID))
		return nil
	}
	if err := s.checkSchoolInService(ctx, user); err != nil {
		logger.Info("Password reset refused: the school is not in service", zap.String("user_id", user.ID), zap.Error(err))
		return nil
	}
	if !s.throttle.allow(user.ID, time.Now()) {
		logger.Info("Password reset email suppressed by cooldown", zap.String("user_id", user.ID))
		return nil
	}

	if err := s.sendResetLink(ctx, user); err != nil {
		logger.Error("Failed to send password reset email", zap.String("user_id", user.ID), zap.Error(err))
		return nil
	}

	s.recordAudit(ctx, user, user.ID, "PASSWORD_RESET_REQUESTED", ipAddress, userAgent, map[string]any{"initiated_by": "self"})
	return nil
}

// AdminRequestPasswordReset emails a reset link to targetUserID on an administrator's behalf.
// School admins may only act on users in their own school; a user in another school is reported as
// not found so its existence isn't revealed.
func (s *AuthService) AdminRequestPasswordReset(ctx context.Context, operatorUserID string, operatorTenantID string, operatorRole rbac.Role, targetUserID string, ipAddress string, userAgent string) error {
	user, err := s.userRepo.FindByID(ctx, targetUserID)
	if err != nil {
		return domain.ErrUserNotFound
	}
	if operatorRole != rbac.RoleSuperAdmin && user.TenantID != operatorTenantID {
		return domain.ErrUserNotFound
	}
	if user.ExternalID == "" {
		return fmt.Errorf("user %s is not linked to an identity provider account", user.ID)
	}

	if err := s.sendResetLink(ctx, user); err != nil {
		return fmt.Errorf("failed to send password reset email: %w", err)
	}

	s.recordAudit(ctx, user, operatorUserID, "PASSWORD_RESET_REQUESTED", ipAddress, userAgent, map[string]any{
		"initiated_by": "admin",
		"target_user":  user.ID,
	})
	return nil
}

// ResetPassword sets a new password using the code from a reset email, then clears any login
// lockout: proving control of the account's email is accepted as recovery.
func (s *AuthService) ResetPassword(ctx context.Context, tenantID string, subdomain string, dto ResetPasswordDTO, ipAddress string, userAgent string) error {
	dto.UserID = strings.TrimSpace(dto.UserID)
	dto.Code = strings.TrimSpace(dto.Code)
	if dto.UserID == "" || dto.Code == "" || dto.NewPassword == "" {
		return fmt.Errorf("%w: user_id, code and new_password are required", domain.ErrInvalidInput)
	}

	// user_id in the link is the IdP subject (Zitadel's {{.UserID}}).
	user, err := s.userRepo.FindByExternalID(ctx, dto.UserID)
	if err != nil {
		return domain.ErrInvalidResetCode
	}
	if !belongsToRequestTenant(user, tenantID, subdomain) {
		return domain.ErrInvalidResetCode
	}
	if err := s.checkSchoolInService(ctx, user); err != nil {
		return err
	}

	if err := s.checkPassword(ctx, user.TenantID, dto.NewPassword); err != nil {
		return err
	}

	if err := s.identityClient.SetPasswordWithCode(ctx, user.ExternalID, dto.Code, dto.NewPassword); err != nil {
		return mapPasswordError(err)
	}

	wasLocked := user.IsLocked
	user.IsLocked = false
	user.LockedUntil = nil
	user.FailedLoginAttempts = 0
	err = s.txs.RunInTx(ctx, func(ctx context.Context, txRepo domain.UserRepository, tx pgx.Tx) error {
		if err := txRepo.Update(ctx, user); err != nil {
			return fmt.Errorf("failed to clear lockout: %w", err)
		}
		return s.publishPasswordChanged(ctx, tx, user, domain.PasswordChangeMethodReset, wasLocked)
	})
	if err != nil {
		// The IdP password has already changed at this point; only the local unlock failed.
		logger.Error("Password was reset but the local account update failed", zap.String("user_id", user.ID), zap.Error(err))
		return fmt.Errorf("password was changed but the account could not be unlocked: %w", err)
	}

	s.recordAudit(ctx, user, user.ID, "PASSWORD_RESET_COMPLETED", ipAddress, userAgent, map[string]any{"unlocked": wasLocked})
	if wasLocked {
		s.recordAudit(ctx, user, user.ID, "USER_ACCOUNT_UNLOCKED", ipAddress, userAgent, map[string]any{"reason": "password_reset"})
	}
	return nil
}

// ChangePassword changes the signed-in user's password after verifying the current one.
func (s *AuthService) ChangePassword(ctx context.Context, userID string, dto ChangePasswordDTO, ipAddress string, userAgent string) error {
	if dto.CurrentPassword == "" || dto.NewPassword == "" {
		return fmt.Errorf("%w: current_password and new_password are required", domain.ErrInvalidInput)
	}
	user, err := s.GetUserProfile(ctx, userID)
	if err != nil {
		return domain.ErrUserNotFound
	}
	if user.ExternalID == "" {
		return fmt.Errorf("user %s is not linked to an identity provider account", user.ID)
	}

	if err := s.checkPassword(ctx, user.TenantID, dto.NewPassword); err != nil {
		return err
	}

	if err := s.identityClient.ChangePassword(ctx, user.ExternalID, dto.CurrentPassword, dto.NewPassword); err != nil {
		return mapPasswordError(err)
	}

	s.recordAudit(ctx, user, user.ID, "PASSWORD_CHANGED", ipAddress, userAgent, nil)
	// The password has already changed; a failed notification event must not report the change
	// itself as failed, so it is logged rather than returned.
	if err := s.txs.RunInTx(ctx, func(ctx context.Context, _ domain.UserRepository, tx pgx.Tx) error {
		return s.publishPasswordChanged(ctx, tx, user, domain.PasswordChangeMethodChange, false)
	}); err != nil {
		logger.Error("Failed to publish password-changed event", zap.String("user_id", user.ID), zap.Error(err))
	}
	return nil
}

// publishPasswordChanged appends EventUserPasswordChanged to the outbox within tx.
func (s *AuthService) publishPasswordChanged(ctx context.Context, tx pgx.Tx, user *domain.UserAccount, method string, unlocked bool) error {
	return s.publish(ctx, tx, domain.EventUserPasswordChanged, user.TenantID, domain.UserPasswordChangedPayload{
		UserID:    user.ID,
		TenantID:  user.TenantID,
		Subdomain: user.Subdomain,
		Username:  user.Username,
		Email:     user.Email,
		FullName:  user.FullName,
		Method:    method,
		Unlocked:  unlocked,
		LoginHint: s.issueLoginHint(user),
	})
}

func (s *AuthService) sendResetLink(ctx context.Context, user *domain.UserAccount) error {
	base := s.cfg.Web.BaseURL
	if base == "" {
		base = DefaultWebBaseURL
	}
	template, err := buildResetURLTemplate(strings.TrimRight(base, "/")+"/reset-password", user.Subdomain)
	if err != nil {
		return err
	}
	return s.identityClient.RequestPasswordReset(ctx, user.ExternalID, template)
}

// buildResetURLTemplate appends the school subdomain (so the web client renders that school's
// branding) and Zitadel's {{.UserID}}/{{.Code}} placeholders to base. The placeholders are added
// raw because URL-encoding would stop Zitadel from substituting them.
func buildResetURLTemplate(base string, subdomain string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid password reset URL %q", base)
	}
	query := u.Query()
	if subdomain != "" {
		query.Set("subdomain", subdomain)
	}
	u.RawQuery = query.Encode()
	separator := "&"
	if u.RawQuery == "" {
		separator = "?"
	}
	return u.String() + separator + "user_id={{.UserID}}&code={{.Code}}", nil
}

// belongsToRequestTenant checks the account belongs to the school the request came from (when the
// request carries one), so a reset link can't be redeemed through another school's site.
func belongsToRequestTenant(user *domain.UserAccount, tenantID string, subdomain string) bool {
	switch {
	case tenantID != "":
		return user.TenantID == tenantID
	case subdomain != "":
		return strings.EqualFold(user.Subdomain, subdomain)
	default:
		return true
	}
}

func mapPasswordError(err error) error {
	switch {
	case errors.Is(err, iamclaims.ErrInvalidVerificationCode):
		return domain.ErrInvalidResetCode
	case errors.Is(err, iamclaims.ErrPasswordPolicyViolation):
		return domain.ErrWeakPassword
	case errors.Is(err, iamclaims.ErrInvalidCurrentPassword):
		return domain.ErrInvalidPassword
	default:
		return fmt.Errorf("identity provider password update failed: %w", err)
	}
}

func (s *AuthService) recordAudit(ctx context.Context, user *domain.UserAccount, actorUserID string, action string, ipAddress string, userAgent string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	s.writeAudit(ctx, &domain.AuditLog{
		ID:        uuid.New().String(),
		TenantID:  user.TenantID,
		UserID:    actorUserID,
		Username:  user.Username,
		Action:    action,
		Resource:  "users/" + user.ID + "/password",
		IPAddress: ipAddress,
		UserAgent: userAgent,
		Details:   details,
		Timestamp: time.Now(),
	})
}

// writeAudit records an audit entry without failing the action it describes. A lost entry is still a
// gap in the security trail, so it's logged as an error rather than dropped silently.
func (s *AuthService) writeAudit(ctx context.Context, entry *domain.AuditLog) {
	if err := s.auditRepo.Record(ctx, entry); err != nil {
		logger.Error("Failed to record audit log",
			zap.String("action", entry.Action),
			zap.String("resource", entry.Resource),
			zap.Error(err),
		)
	}
}
