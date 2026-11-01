// Package platforminfo keeps the platform's public settings at hand for pages to show. Pages render far
// more often than these change, and a sign-in page must still work when they can't be read, so they are
// refreshed in the background and read without waiting.
package platforminfo

import (
	"context"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
)

const (
	refreshInterval = 15 * time.Second
	readTimeout     = 5 * time.Second

	defaultPlatformName = "Skool Cloud"
	defaultDateLayout   = "2006-01-02"
)

// Source reads the settings. Satisfied by *client.GatewayClient.
type Source interface {
	GetPlatformInfo(ctx context.Context) (*domain.PlatformInfo, error)
	GetMaintenanceStatus(ctx context.Context) (*domain.MaintenanceStatus, error)
}

var (
	currentInfo        atomic.Pointer[domain.PlatformInfo]
	currentMaintenance atomic.Pointer[domain.MaintenanceStatus]
)

// Refresh reads the settings now. A failed read keeps what is already known.
func Refresh(ctx context.Context, source Source) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	if info, err := source.GetPlatformInfo(ctx); err != nil {
		log.Printf("[platform] could not read platform information: %v", err)
	} else {
		currentInfo.Store(info)
	}
	if status, err := source.GetMaintenanceStatus(ctx); err != nil {
		log.Printf("[platform] could not read maintenance status: %v", err)
	} else {
		currentMaintenance.Store(status)
	}
}

// Keep refreshes the settings until ctx ends.
func Keep(ctx context.Context, source Source) {
	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()
	for {
		Refresh(ctx, source)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Current returns the known settings, empty until they are first read.
func Current() domain.PlatformInfo {
	if info := currentInfo.Load(); info != nil {
		return *info
	}
	return domain.PlatformInfo{}
}

// Maintenance returns the known maintenance state.
func Maintenance() domain.MaintenanceStatus {
	if status := currentMaintenance.Load(); status != nil {
		return *status
	}
	return domain.MaintenanceStatus{}
}

// Name returns the platform's name.
func Name() string {
	if name := strings.TrimSpace(Current().PlatformName); name != "" {
		return name
	}
	return defaultPlatformName
}

// LanguageOffered reports whether a language is offered. With no list known, every language is.
func LanguageOffered(lang string) bool {
	supported := Current().SupportedLanguages
	return len(supported) == 0 || slices.Contains(supported, lang)
}

// DefaultLanguage returns the language for someone who hasn't chosen one.
func DefaultLanguage() string {
	if lang := Current().DefaultLanguage; lang != "" {
		return lang
	}
	return "en"
}

// dateLayout turns a format such as DD/MM/YYYY into Go's layout.
func dateLayout(format string) string {
	if strings.TrimSpace(format) == "" {
		return defaultDateLayout
	}
	return strings.NewReplacer("YYYY", "2006", "MM", "01", "DD", "02").Replace(format)
}

// FormatDate shows a date the way the platform is set to.
func FormatDate(value time.Time) string {
	return value.Format(dateLayout(Current().DateFormat))
}

// FormatDateTime shows a date and time the way the platform is set to.
func FormatDateTime(value time.Time) string {
	return value.Format(dateLayout(Current().DateFormat) + " 15:04:05")
}
