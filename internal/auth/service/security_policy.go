package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/apperr"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"go.uber.org/zap"
)

// SecurityPolicySource reads the security policy in effect for a school, or the global one for an empty
// tenantID. Satisfied by *platformclient.Client.
type SecurityPolicySource interface {
	GetSecurityPolicy(ctx context.Context, tenantID string) (*platformclient.SecurityPolicy, error)
}

// FeatureFlagSource reads the feature flags in effect for a school. Satisfied by *platformclient.Client.
type FeatureFlagSource interface {
	GetFeatureFlags(ctx context.Context, tenantID string) (map[string]bool, error)
}

// UseFeatureFlags has the service honor the platform's feature flags.
func (s *AuthService) UseFeatureFlags(source FeatureFlagSource) {
	s.features = source
}

// fallbackSecurityPolicy applies when the policy can't be read, and matches the seeded defaults.
var fallbackSecurityPolicy = platformclient.SecurityPolicy{
	MinPasswordLength:   8,
	RequireUppercase:    true,
	RequireNumbers:      true,
	RequireSpecialChars: true,
	MaxLoginAttempts:    defaultMaxLoginAttempts,
	LockoutDurationMins: 15,
}

// UseSecurityPolicy has the service enforce the platform's security policy. Without it, only the default
// login attempt limit applies.
func (s *AuthService) UseSecurityPolicy(source SecurityPolicySource) {
	s.security = source
}

// securityPolicy returns the policy to enforce for a password or a lockout. These must keep working when
// tenant-service is down, so a failed read uses the fallback rather than failing or dropping the rules.
func (s *AuthService) securityPolicy(ctx context.Context, tenantID string) platformclient.SecurityPolicy {
	if s.security == nil {
		return platformclient.SecurityPolicy{MaxLoginAttempts: defaultMaxLoginAttempts}
	}
	policy, err := s.security.GetSecurityPolicy(ctx, tenantID)
	if err != nil {
		logger.Warn("Could not read security policy: using the built-in one", zap.String("tenant_id", tenantID), zap.Error(err))
		return fallbackSecurityPolicy
	}
	return *policy
}

// checkPassword applies the school's password rules. The identity provider's own policy still applies
// afterwards, so a school can only be stricter than it.
func (s *AuthService) checkPassword(ctx context.Context, tenantID string, password string) error {
	return passwordViolation(s.securityPolicy(ctx, tenantID), password)
}

func passwordViolation(policy platformclient.SecurityPolicy, password string) error {
	var missing []string
	if policy.MinPasswordLength > 0 && utf8.RuneCountInString(password) < policy.MinPasswordLength {
		missing = append(missing, "at least "+strconv.Itoa(policy.MinPasswordLength)+" characters")
	}
	if policy.RequireUppercase && !strings.ContainsFunc(password, unicode.IsUpper) {
		missing = append(missing, "an uppercase letter")
	}
	if policy.RequireNumbers && !strings.ContainsFunc(password, unicode.IsDigit) {
		missing = append(missing, "a number")
	}
	if policy.RequireSpecialChars && !strings.ContainsFunc(password, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) }) {
		missing = append(missing, "a special character")
	}
	if len(missing) == 0 {
		return nil
	}
	return apperr.WithDetail(domain.ErrWeakPassword, "it needs "+strings.Join(missing, ", "))
}

// clearExpiredLock ends a lock whose time is up, and reports whether the account is still locked.
func (s *AuthService) clearExpiredLock(ctx context.Context, user *domain.UserAccount) bool {
	if !user.IsLocked {
		return false
	}
	if user.LockedUntil == nil || time.Now().Before(*user.LockedUntil) {
		return true
	}
	user.IsLocked = false
	user.LockedUntil = nil
	user.FailedLoginAttempts = 0
	if err := s.userRepo.Update(ctx, user); err != nil {
		logger.Error("Could not clear an expired account lock", zap.String("user_id", user.ID), zap.Error(err))
	}
	return false
}

// platformMFARequired applies the platform's 2FA enforcement to a user. If it can't be read the user
// can't sign in: an unreachable tenant-service must not switch off a 2FA requirement.
func (s *AuthService) platformMFARequired(ctx context.Context, user *domain.UserAccount) (bool, error) {
	if s.security == nil {
		return false, nil
	}
	policy, err := s.security.GetSecurityPolicy(ctx, user.TenantID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", domain.ErrPolicyUnavailable, err)
	}
	switch policy.MFAEnforcement {
	case platformclient.MFARequiredForAll:
		return true, nil
	case platformclient.MFARequiredForAdmins:
		return user.Role == rbac.RoleSchoolAdmin || user.Role == rbac.RoleSuperAdmin, nil
	}
	return false, nil
}

const (
	parentStudentIdleLifetime     = 30 * 24 * time.Hour
	parentStudentAbsoluteLifetime = 90 * 24 * time.Hour
	staffIdleLifetime             = 7 * 24 * time.Hour
	teacherAbsoluteLifetime       = 30 * 24 * time.Hour
)

// SessionWindow returns the rolling idle window and the absolute cap from sign-in for role,
// tightened by tenantTimeoutMins when positive. Zero absolute means no role-level cap.
func SessionWindow(role rbac.Role, tenantTimeoutMins int) (idle time.Duration, absolute time.Duration) {
	switch role {
	case rbac.RoleParent, rbac.RoleStudent:
		idle, absolute = parentStudentIdleLifetime, parentStudentAbsoluteLifetime
	case rbac.RoleTeacher:
		idle, absolute = staffIdleLifetime, teacherAbsoluteLifetime
	default:
		// SCHOOL_ADMIN, SUPER_ADMIN, and any unrecognized role keep the 7-day idle window with no
		// extra role-level absolute cap (tenant SessionTimeoutMins still applies below).
		idle, absolute = staffIdleLifetime, 0
	}

	if tenantTimeoutMins > 0 {
		tenantCap := time.Duration(tenantTimeoutMins) * time.Minute
		idle = min(idle, tenantCap)
		if absolute == 0 || tenantCap < absolute {
			absolute = tenantCap
		}
	}
	return idle, absolute
}

// sessionSecondsLeft returns how long a user's session may last from now, counted from authTime
// (falling back to user.LastLoginAt when authTime is zero). Zero means no limit is known, and a
// session past its limit gives a negative number. An unreadable tenant policy still enforces the
// role's own absolute cap, while never inventing a stricter tenant timeout during an outage.
func (s *AuthService) sessionSecondsLeft(ctx context.Context, user *domain.UserAccount, authTime time.Time) int64 {
	if authTime.IsZero() {
		authTime = user.LastLoginAt
	}
	if authTime.IsZero() {
		return 0
	}

	tenantTimeoutMins := 0
	if s.security != nil {
		policy, err := s.security.GetSecurityPolicy(ctx, user.TenantID)
		if err != nil {
			logger.Warn("Could not read session limit", zap.String("tenant_id", user.TenantID), zap.Error(err))
		} else {
			tenantTimeoutMins = policy.SessionTimeoutMins
		}
	}

	_, absolute := SessionWindow(user.Role, tenantTimeoutMins)
	if absolute <= 0 {
		return 0
	}
	left := int64(time.Until(authTime.Add(absolute)).Seconds())
	if left == 0 {
		return -1
	}
	return left
}
