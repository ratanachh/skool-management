package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/iamclaims"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"github.com/ratanachh/skool-management/pkg/tenantclient"
	"go.uber.org/zap"
)

const (
	mfaChallengePurpose = "mfa-challenge"
	// MFAChallengeTTL is how long a user has to enter their code after their password.
	MFAChallengeTTL = 5 * time.Minute
	// defaultMaxLoginAttempts locks an account when the security policy sets no limit, counting wrong
	// passwords and wrong 2FA codes alike.
	defaultMaxLoginAttempts = 5
)

// TenantPolicySource reads a school's access policies. Satisfied by *tenantclient.Client.
type TenantPolicySource interface {
	GetPolicies(ctx context.Context, tenantID string) (*tenantclient.Policies, error)
}

// mfaChallenge is sealed into the token a user holds between their password and their code. The
// IdP's tokens stay inside it, and out of the client's hands, until the code is verified.
type mfaChallenge struct {
	UserID       string `json:"user_id"`
	ExternalID   string `json:"external_id"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

// MFAEnrollment is what a user needs to add the school's sign-in to their authenticator app.
type MFAEnrollment struct {
	URI    string `json:"uri"`
	Secret string `json:"secret"`
}

// MFALoginDTO finishes a sign-in with a code from the user's authenticator app.
type MFALoginDTO struct {
	Challenge string `json:"challenge"`
	Code      string `json:"code"`
}

// MFAEnrollDTO starts adding an authenticator app during sign-in.
type MFAEnrollDTO struct {
	Challenge string `json:"challenge"`
}

// isStaffRole reports whether a school's "require 2FA for staff" policy covers the role.
func isStaffRole(role rbac.Role) bool {
	return role == rbac.RoleTeacher || role == rbac.RoleSchoolAdmin
}

// requiresMFA decides whether a user must pass 2FA. If the policy can't be read, staff can't sign in:
// an unreachable tenant-service must not switch off a school's 2FA requirement.
func (s *AuthService) requiresMFA(ctx context.Context, user *domain.UserAccount) (bool, error) {
	required, err := s.platformMFARequired(ctx, user)
	if required || err != nil {
		return required, err
	}
	if s.policies == nil || user.TenantID == "" || !isStaffRole(user.Role) {
		return false, nil
	}
	policies, err := s.policies.GetPolicies(ctx, user.TenantID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", domain.ErrPolicyUnavailable, err)
	}
	return policies.RequireStaff2FA, nil
}

// beginMFAChallenge seals the issued tokens and tells the client which step comes next.
func (s *AuthService) beginMFAChallenge(ctx context.Context, user *domain.UserAccount, tokens *iamclaims.TokenResponse) (*AuthResponseDTO, error) {
	enrolled, err := s.identityClient.HasTOTP(ctx, user.ExternalID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
	}
	challenge, err := s.sealer.seal(mfaChallengePurpose, mfaChallenge{
		UserID: user.ID, ExternalID: user.ExternalID, AccessToken: tokens.AccessToken,
		RefreshToken: tokens.RefreshToken, ExpiresIn: tokens.ExpiresIn, TokenType: tokens.TokenType,
	}, MFAChallengeTTL)
	if err != nil {
		return nil, err
	}
	return &AuthResponseDTO{MFARequired: true, EnrollmentRequired: !enrolled, MFAChallenge: challenge}, nil
}

func (s *AuthService) openMFAChallenge(token string) (*mfaChallenge, error) {
	var challenge mfaChallenge
	if err := s.sealer.open(mfaChallengePurpose, strings.TrimSpace(token), &challenge); err != nil {
		return nil, domain.ErrMFAChallengeInvalid
	}
	return &challenge, nil
}

// StartMFAEnrollment registers a new authenticator app for a user who passed their password but has
// none yet. It refuses when one exists, so a stolen password can't replace a user's authenticator,
// and when the user's school was suspended since the password step.
func (s *AuthService) StartMFAEnrollment(ctx context.Context, dto MFAEnrollDTO) (*MFAEnrollment, error) {
	challenge, err := s.openMFAChallenge(dto.Challenge)
	if err != nil {
		return nil, err
	}
	user, err := s.userRepo.FindByID(ctx, challenge.UserID)
	if err != nil {
		return nil, domain.ErrMFAChallengeInvalid
	}
	if err := s.checkSchoolInService(ctx, user); err != nil {
		return nil, err
	}
	enrolled, err := s.identityClient.HasTOTP(ctx, challenge.ExternalID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
	}
	if enrolled {
		return nil, domain.ErrMFAAlreadyEnrolled
	}
	uri, secret, err := s.identityClient.RegisterTOTP(ctx, challenge.ExternalID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
	}
	return &MFAEnrollment{URI: uri, Secret: secret}, nil
}

// CompleteMFALogin verifies the user's code and only then releases their tokens. A user still
// enrolling activates their authenticator with the same code. The school is checked again after the
// code, as sign-in checks it after the password: it may have been suspended during the challenge.
func (s *AuthService) CompleteMFALogin(ctx context.Context, dto MFALoginDTO, ipAddress string, userAgent string) (*AuthResponseDTO, error) {
	challenge, err := s.openMFAChallenge(dto.Challenge)
	if err != nil {
		return nil, err
	}
	code := strings.TrimSpace(dto.Code)
	if code == "" {
		return nil, domain.ErrInvalidMFACode
	}

	user, err := s.userRepo.FindByID(ctx, challenge.UserID)
	if err != nil {
		return nil, domain.ErrMFAChallengeInvalid
	}
	if s.clearExpiredLock(ctx, user) {
		return nil, domain.ErrAccountLocked
	}

	enrolled, err := s.identityClient.HasTOTP(ctx, challenge.ExternalID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
	}
	if enrolled {
		err = s.identityClient.CheckTOTP(ctx, challenge.ExternalID, code)
	} else {
		err = s.identityClient.VerifyTOTPRegistration(ctx, challenge.ExternalID, code)
	}
	if err != nil {
		if errors.Is(err, iamclaims.ErrInvalidOTP) {
			s.recordFailedLogin(ctx, user, ipAddress, userAgent)
			return nil, domain.ErrInvalidMFACode
		}
		return nil, fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
	}
	if err := s.checkSchoolInService(ctx, user); err != nil {
		return nil, err
	}

	return s.finishLogin(ctx, user, &iamclaims.TokenResponse{
		AccessToken: challenge.AccessToken, RefreshToken: challenge.RefreshToken,
		ExpiresIn: challenge.ExpiresIn, TokenType: challenge.TokenType,
	}, ipAddress, userAgent), nil
}

// ResetUserMFA removes a staff member's authenticator so they can enroll a new one, for someone who
// lost theirs. A school admin can only do this for users of their own school.
func (s *AuthService) ResetUserMFA(ctx context.Context, operatorUserID string, operatorTenantID string, operatorRole rbac.Role, targetUserID string, ipAddress string, userAgent string) error {
	user, err := s.userRepo.FindByID(ctx, targetUserID)
	if err != nil {
		return domain.ErrUserNotFound
	}
	if operatorRole != rbac.RoleSuperAdmin && (operatorTenantID == "" || user.TenantID != operatorTenantID) {
		return domain.ErrUserNotFound
	}
	if user.ExternalID == "" {
		return fmt.Errorf("user %s is not linked to an identity provider account", user.ID)
	}
	if err := s.identityClient.RemoveTOTP(ctx, user.ExternalID); err != nil {
		return fmt.Errorf("%w: %w", domain.ErrIdentityProvider, err)
	}
	s.recordAudit(ctx, user, operatorUserID, "USER_MFA_RESET", ipAddress, userAgent, map[string]any{"target_user": user.ID})
	return nil
}

// recordFailedLogin counts a rejected password or 2FA code and locks the account at the limit.
func (s *AuthService) recordFailedLogin(ctx context.Context, user *domain.UserAccount, ipAddress string, userAgent string) {
	policy := s.securityPolicy(ctx, user.TenantID)
	maxAttempts := policy.MaxLoginAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxLoginAttempts
	}
	user.FailedLoginAttempts++
	if user.FailedLoginAttempts >= maxAttempts {
		user.IsLocked = true
		user.LockedUntil = nil
		if policy.LockoutDurationMins > 0 {
			until := time.Now().Add(time.Duration(policy.LockoutDurationMins) * time.Minute)
			user.LockedUntil = &until
		}
		s.writeAudit(ctx, &domain.AuditLog{
			ID:        uuid.New().String(),
			TenantID:  user.TenantID,
			UserID:    user.ID,
			Username:  user.Username,
			Action:    "USER_ACCOUNT_LOCKED",
			Resource:  "auth/login",
			IPAddress: ipAddress,
			UserAgent: userAgent,
			Details: map[string]any{
				"failed_attempts": user.FailedLoginAttempts,
				"reason":          "exceeded_consecutive_failed_logins",
			},
			Timestamp: time.Now(),
		})
		logger.Warn("User account locked due to consecutive failed attempts",
			zap.String("username", user.Username),
			zap.Int("failed_attempts", user.FailedLoginAttempts),
		)
	}
	_ = s.userRepo.Update(ctx, user)
}
