package platforminfo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/client/web/internal/domain"
	"github.com/ratanachh/skool-management/client/web/internal/platforminfo"
)

type source struct {
	info   *domain.PlatformInfo
	status *domain.MaintenanceStatus
	err    error
}

func (s source) GetPlatformInfo(context.Context) (*domain.PlatformInfo, error) { return s.info, s.err }

func (s source) GetMaintenanceStatus(context.Context) (*domain.MaintenanceStatus, error) {
	return s.status, s.err
}

func TestPlatformInfo(t *testing.T) {
	ctx := context.Background()
	date := time.Date(2030, 3, 9, 14, 5, 6, 0, time.UTC)
	set := func(t *testing.T, info domain.PlatformInfo) {
		t.Helper()
		platforminfo.Refresh(ctx, source{info: &info, status: &domain.MaintenanceStatus{IsActive: true, NoticeMessage: "Back soon"}})
	}

	t.Run("nothing set falls back", func(t *testing.T) {
		set(t, domain.PlatformInfo{})
		if platforminfo.Name() != "Skool Cloud" || platforminfo.DefaultLanguage() != "en" {
			t.Errorf("name = %q, language = %q", platforminfo.Name(), platforminfo.DefaultLanguage())
		}
		if !platforminfo.LanguageOffered("km") {
			t.Error("with no list, every language is offered")
		}
		if got := platforminfo.FormatDate(date); got != "2030-03-09" {
			t.Errorf("date = %q", got)
		}
	})
	t.Run("saved values apply", func(t *testing.T) {
		set(t, domain.PlatformInfo{PlatformName: "Acme", DateFormat: "DD/MM/YYYY", DefaultLanguage: "km", SupportedLanguages: []string{"km"}})
		if platforminfo.Name() != "Acme" || platforminfo.DefaultLanguage() != "km" {
			t.Errorf("name = %q, language = %q", platforminfo.Name(), platforminfo.DefaultLanguage())
		}
		if platforminfo.LanguageOffered("en") || !platforminfo.LanguageOffered("km") {
			t.Error("only km should be offered")
		}
		if got := platforminfo.FormatDate(date); got != "09/03/2030" {
			t.Errorf("date = %q", got)
		}
		if got := platforminfo.FormatDateTime(date); got != "09/03/2030 14:05:06" {
			t.Errorf("date and time = %q", got)
		}
		if status := platforminfo.Maintenance(); !status.IsActive || status.NoticeMessage != "Back soon" {
			t.Errorf("maintenance = %+v", status)
		}
	})
	t.Run("a failed read keeps what is known", func(t *testing.T) {
		set(t, domain.PlatformInfo{PlatformName: "Known"})
		platforminfo.Refresh(ctx, source{err: errors.New("gateway is down")})
		if platforminfo.Name() != "Known" || !platforminfo.Maintenance().IsActive {
			t.Errorf("name = %q, maintenance = %+v", platforminfo.Name(), platforminfo.Maintenance())
		}
	})
}
