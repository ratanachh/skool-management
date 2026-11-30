package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/auth/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
	"go.uber.org/zap"
)

const (
	parentRegistrationPurpose = "parent-registration"
	// ParentRegistrationTTL is how long the emailed registration link works.
	ParentRegistrationTTL    = 24 * time.Hour
	registrationEmailTimeout = 15 * time.Second
)

// GuardianDirectory checks and records who a child's guardians are. Satisfied by *memberclient.Client.
type GuardianDirectory interface {
	VerifyGuardianClaim(ctx context.Context, schoolID string, admissionNumber string, dateOfBirth string, email string) (studentID string, matched bool, err error)
	LinkGuardianUser(ctx context.Context, schoolID string, studentID string, email string, userID string, firstName string, lastName string) error
}

// RegistrationMailer sends the registration link with the school's mail settings. Satisfied by
// *mailer.TenantDynamic.
type RegistrationMailer interface {
	SendForTenant(ctx context.Context, tenantID string, msg mailer.Message) error
}

// RequestParentRegistrationDTO is what a parent knows that proves the link to their child. A student
// ID alone isn't enough: the email must already be on file as the child's guardian.
type RequestParentRegistrationDTO struct {
	AdmissionNumber string `json:"admission_number"`
	DateOfBirth     string `json:"date_of_birth"` // YYYY-MM-DD
	Email           string `json:"email"`
}

// ConfirmParentRegistrationDTO creates the account from an emailed registration link.
type ConfirmParentRegistrationDTO struct {
	Token     string `json:"token"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Password  string `json:"password"`
}

// parentRegistration is sealed into the emailed link.
type parentRegistration struct {
	TenantID  string `json:"tenant_id"`
	Subdomain string `json:"subdomain"`
	StudentID string `json:"student_id"`
	Email     string `json:"email"`
}

// parentRegistrationEnabled reads the school's policy. A school that hasn't turned it on, or whose
// policy can't be read, has no self-registration.
func (s *AuthService) parentRegistrationEnabled(ctx context.Context, tenantID string) error {
	if s.policies == nil || s.guardians == nil || tenantID == "" {
		return domain.ErrRegistrationDisabled
	}
	policies, err := s.policies.GetPolicies(ctx, tenantID)
	if err != nil {
		logger.Warn("Could not read tenant policies for parent registration", zap.String("tenant_id", tenantID), zap.Error(err))
		return domain.ErrRegistrationDisabled
	}
	if !policies.ParentSelfRegistration {
		return domain.ErrRegistrationDisabled
	}
	return s.parentPortalEnabled(ctx, tenantID)
}

// parentPortalEnabled refuses registration when the school has the parent portal off. As everywhere for
// flags, a flag that's unset or can't be read counts as on.
func (s *AuthService) parentPortalEnabled(ctx context.Context, tenantID string) error {
	if s.features == nil {
		return nil
	}
	flags, err := s.features.GetFeatureFlags(ctx, tenantID)
	if err != nil {
		logger.Warn("Could not read feature flags for parent registration", zap.String("tenant_id", tenantID), zap.Error(err))
		return nil
	}
	if enabled, set := flags[platformclient.FeatureParentPortal]; set && !enabled {
		return domain.ErrRegistrationDisabled
	}
	return nil
}

// RequestParentRegistration emails a registration link if the details match a child's record and the
// email has no account. The caller's answer is the same either way, and the email goes out in the
// background so response time doesn't reveal it, because anyone can call this.
func (s *AuthService) RequestParentRegistration(ctx context.Context, tenantID string, subdomain string, dto RequestParentRegistrationDTO) error {
	if err := s.parentRegistrationEnabled(ctx, tenantID); err != nil {
		return err
	}
	email := strings.ToLower(strings.TrimSpace(dto.Email))
	admission := strings.TrimSpace(dto.AdmissionNumber)
	if email == "" || admission == "" || strings.TrimSpace(dto.DateOfBirth) == "" {
		return fmt.Errorf("%w: admission number, date of birth and email are required", domain.ErrInvalidInput)
	}

	studentID, matched, err := s.guardians.VerifyGuardianClaim(ctx, tenantID, admission, strings.TrimSpace(dto.DateOfBirth), email)
	if err != nil {
		logger.Warn("Could not verify a parent registration request", zap.String("tenant_id", tenantID), zap.Error(err))
		return nil
	}
	if !matched {
		return nil
	}
	if existing, err := s.userRepo.FindByEmail(ctx, email); err == nil && existing != nil {
		return nil
	}

	token, err := s.sealer.seal(parentRegistrationPurpose, parentRegistration{TenantID: tenantID, Subdomain: subdomain, StudentID: studentID, Email: email}, ParentRegistrationTTL)
	if err != nil {
		logger.Error("Could not create a parent registration link", zap.Error(err))
		return nil
	}
	// The email goes out after the request has ended, and what was read from the request may share its
	// memory, so the goroutine gets its own copies.
	go s.sendParentRegistrationEmail(strings.Clone(tenantID), strings.Clone(email), strings.Clone(subdomain), token)
	return nil
}

func (s *AuthService) sendParentRegistrationEmail(tenantID string, email string, subdomain string, token string) {
	ctx, cancel := context.WithTimeout(context.Background(), registrationEmailTimeout)
	defer cancel()

	base := s.cfg.Web.BaseURL
	if base == "" {
		base = DefaultWebBaseURL
	}
	query := url.Values{"token": {token}}
	if subdomain != "" {
		query.Set("subdomain", subdomain)
	}
	link := strings.TrimRight(base, "/") + "/register/parent/confirm?" + query.Encode()

	err := s.registrationMail.SendForTenant(ctx, tenantID, mailer.Message{
		To:       email,
		Subject:  "Create your parent account",
		TextBody: "Use this link within 24 hours to create your parent account:\n\n" + link + "\n\nIf you didn't ask for this, you can ignore this email.",
		HTMLBody: `<p>Use this link within 24 hours to create your parent account:</p><p><a href="` + html.EscapeString(link) + `">Create your account</a></p><p>If you didn't ask for this, you can ignore this email.</p>`,
	})
	if err != nil {
		logger.Error("Could not send a parent registration email", zap.Error(err))
	}
}

// ConfirmParentRegistration creates the parent's account from their emailed link and links it to
// their child. The link can't be reused: the second attempt finds the email already has an account.
func (s *AuthService) ConfirmParentRegistration(ctx context.Context, tenantID string, dto ConfirmParentRegistrationDTO) error {
	var registration parentRegistration
	if err := s.sealer.open(parentRegistrationPurpose, strings.TrimSpace(dto.Token), &registration); err != nil {
		return domain.ErrInvalidRegistrationLink
	}
	// The link only works at the school it was issued for.
	if registration.TenantID != tenantID {
		return domain.ErrInvalidRegistrationLink
	}
	if err := s.parentRegistrationEnabled(ctx, tenantID); err != nil {
		return err
	}
	firstName, lastName := strings.TrimSpace(dto.FirstName), strings.TrimSpace(dto.LastName)
	if firstName == "" || lastName == "" || dto.Password == "" {
		return fmt.Errorf("%w: first name, last name and password are required", domain.ErrInvalidInput)
	}

	user, err := s.ProvisionUser(ctx, CreateUserDTO{
		TenantID: registration.TenantID, Subdomain: registration.Subdomain, Username: registration.Email, Email: registration.Email,
		FirstName: firstName, LastName: lastName, Password: dto.Password, Role: rbac.RoleParent,
	}, "parent-self-registration")
	if err != nil {
		if errors.Is(err, domain.ErrUserAlreadyExists) || errors.Is(err, domain.ErrEmailAlreadyExists) {
			return domain.ErrInvalidRegistrationLink
		}
		return err
	}

	if err := s.guardians.LinkGuardianUser(ctx, registration.TenantID, registration.StudentID, registration.Email, user.ExternalID, firstName, lastName); err != nil {
		// The account exists, so asking the parent to retry can't help: the school has to link it.
		logger.Error("Parent account created but not linked to the child",
			zap.String("user_id", user.ID), zap.String("student_id", registration.StudentID), zap.Error(err))
		return domain.ErrGuardianLinkFailed
	}
	return nil
}
