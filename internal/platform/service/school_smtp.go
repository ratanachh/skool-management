package service

import (
	"context"
	"fmt"
	"net/mail"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/internal/platform/domain"
	"github.com/ratanachh/skool-management/pkg/netguard"
)

// Where a school's outgoing mail settings come from.
const (
	SMTPSourceGlobal   = "global"
	SMTPSourcePlatform = "platform"
	SMTPSourceSchool   = "school"
)

const schoolSMTPLookupTimeout = 3 * time.Second

var (
	schoolSMTPPorts = []int{25, 465, 587, 2525}
	smtpHostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

// HostResolver finds a host name's addresses. Satisfied by *net.Resolver.
type HostResolver interface {
	LookupNetIP(ctx context.Context, network string, host string) ([]netip.Addr, error)
}

// SMTPDeliveryDTO is what a sending service gets from the internal route.
type SMTPDeliveryDTO struct {
	domain.SMTPConfig
	// PublicNetworkOnly tells the sender to refuse any address that isn't public when it connects. The
	// check made on saving isn't enough, because what a host name points at can change afterwards.
	PublicNetworkOnly bool `json:"public_network_only,omitempty"`
}

// SchoolSMTPDTO is what a school admin sees of their outgoing mail settings. SMTP is only present for
// settings the school itself saved: the platform's own, or those a super admin set for the school, can
// include a shared server's details that aren't the school's to see.
type SchoolSMTPDTO struct {
	Source string             `json:"source"`
	SMTP   *domain.SMTPConfig `json:"smtp,omitempty"`
}

// UseHostResolver replaces the DNS resolver used to check mail servers.
func (s *PlatformService) UseHostResolver(resolver HostResolver) {
	s.resolver = resolver
}

// GetSchoolSMTP returns a school's outgoing mail settings as its admin may see them.
func (s *PlatformService) GetSchoolSMTP(ctx context.Context, tenantID string) (*SchoolSMTPDTO, error) {
	if err := s.requireTenant(ctx, tenantID); err != nil {
		return nil, err
	}
	overrides, err := s.repo.GetTenantOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	switch {
	case overrides.SMTP == nil:
		return &SchoolSMTPDTO{Source: SMTPSourceGlobal}, nil
	case !overrides.SMTP.ManagedBySchool:
		return &SchoolSMTPDTO{Source: SMTPSourcePlatform}, nil
	}
	return &SchoolSMTPDTO{Source: SMTPSourceSchool, SMTP: maskedOverrides(overrides).SMTP}, nil
}

// UpdateSchoolSMTP saves the mail server a school admin chose for their own school, replacing any
// override a super admin set. A blank or masked password keeps the saved one only while the server and
// username are the same, so taking over an admin account can't redirect a saved password to another
// server, and a credential a super admin set is never reused.
func (s *PlatformService) UpdateSchoolSMTP(ctx context.Context, tenantID string, smtp domain.SMTPConfig, operatorID string, operatorName string) (*SchoolSMTPDTO, error) {
	if err := s.requireTenant(ctx, tenantID); err != nil {
		return nil, err
	}
	smtp.Host = strings.TrimSpace(smtp.Host)
	smtp.FromEmail = strings.TrimSpace(smtp.FromEmail)
	smtp.ManagedBySchool = true
	if err := s.validateSchoolSMTP(ctx, smtp); err != nil {
		return nil, err
	}

	current, err := s.repo.GetTenantOverrides(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	stored := ""
	if saved := current.SMTP; saved != nil && saved.ManagedBySchool && saved.Host == smtp.Host && saved.Port == smtp.Port && saved.Username == smtp.Username {
		stored = saved.Password
	}
	if smtp.Password == domain.SecretMask || smtp.Password == "" {
		if stored == "" && smtp.Username != "" {
			return nil, domain.ErrSMTPPasswordRequired
		}
		smtp.Password = stored
	}
	if smtp.Password, err = s.sealIfNeeded(smtp.Password, stored); err != nil {
		return nil, fmt.Errorf("failed to encrypt SMTP password: %w", err)
	}

	next := *current
	next.SMTP = &smtp
	if err := s.saveTenantOverrides(ctx, tenantID, &next, "updated", operatorID, operatorName); err != nil {
		return nil, err
	}
	return s.GetSchoolSMTP(ctx, tenantID)
}

// ResetSchoolSMTP removes a school's mail server, so its mail uses the global settings again.
func (s *PlatformService) ResetSchoolSMTP(ctx context.Context, tenantID string, operatorID string, operatorName string) (*SchoolSMTPDTO, error) {
	if _, err := s.ResetTenantOverrideSection(ctx, tenantID, domain.SectionSMTP, operatorID, operatorName); err != nil {
		return nil, err
	}
	return s.GetSchoolSMTP(ctx, tenantID)
}

// validateSchoolSMTP applies the rules for a server chosen by a school admin. Whether a host is blocked
// or just doesn't exist gets the same answer, so this can't be used to discover internal names.
func (s *PlatformService) validateSchoolSMTP(ctx context.Context, smtp domain.SMTPConfig) error {
	if err := smtp.Validate(); err != nil {
		return err
	}
	if strings.ContainsAny(smtp.FromName, "\r\n") {
		return domain.ErrInvalidSMTPSender
	}
	if smtp.FromEmail != "" {
		if parsed, err := mail.ParseAddress(smtp.FromEmail); err != nil || parsed.Address != smtp.FromEmail {
			return domain.ErrInvalidSMTPSender
		}
	}
	if smtp.Host == "" {
		return nil
	}
	if !smtpHostPattern.MatchString(smtp.Host) && !isIPAddress(smtp.Host) {
		return domain.ErrSMTPHostNotAllowed
	}
	if !slices.Contains(schoolSMTPPorts, smtp.Port) {
		return domain.ErrSMTPPortNotAllowed
	}
	if smtp.Encryption == domain.SMTPEncryptionNone {
		return domain.ErrSMTPEncryptionRequired
	}
	return s.requirePublicHost(ctx, smtp.Host)
}

func isIPAddress(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}

// requirePublicHost refuses a host unless every address it has is public.
func (s *PlatformService) requirePublicHost(ctx context.Context, host string) error {
	if addr, err := netip.ParseAddr(host); err == nil {
		if !netguard.IsPublic(addr) {
			return domain.ErrSMTPHostNotAllowed
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, schoolSMTPLookupTimeout)
	defer cancel()
	addrs, err := s.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return domain.ErrSMTPHostNotAllowed
	}
	for _, addr := range addrs {
		if !netguard.IsPublic(addr) {
			return domain.ErrSMTPHostNotAllowed
		}
	}
	return nil
}
