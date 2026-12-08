package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/auth/service"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/platformclient"
	"github.com/ratanachh/skool-management/pkg/zitadel"
)

type fakeSMTPSource struct {
	settings platformclient.SMTPSettings
	err      error
	reads    int
}

func (f *fakeSMTPSource) GetSMTP(context.Context) (*platformclient.SMTPSettings, error) {
	f.reads++
	if f.err != nil {
		return nil, f.err
	}
	return &f.settings, nil
}

type fakeSMTPProvider struct {
	synced   []zitadel.SMTPProvider
	disabled int
	err      error
}

func (f *fakeSMTPProvider) SyncSMTPProvider(_ context.Context, provider zitadel.SMTPProvider, _ string) error {
	f.synced = append(f.synced, provider)
	return f.err
}

func (f *fakeSMTPProvider) DisableSMTP(context.Context) error {
	f.disabled++
	return f.err
}

func enabledSMTP(encryption string) platformclient.SMTPSettings {
	return platformclient.SMTPSettings{Host: "smtp.x.io", Port: 587, Username: "u", Password: "p", FromEmail: "a@x.io", FromName: "X", Encryption: encryption, IsEnabled: true}
}

func TestSMTPSync(t *testing.T) {
	tests := []struct {
		name     string
		settings platformclient.SMTPSettings
		override string
		wantHost string
		wantTLS  bool
		disabled bool
	}{
		{name: "STARTTLS", settings: enabledSMTP("TLS"), wantHost: "smtp.x.io:587", wantTLS: true},
		{name: "implicit TLS", settings: enabledSMTP("SSL"), wantHost: "smtp.x.io:587", wantTLS: true},
		{name: "no encryption", settings: enabledSMTP("NONE"), wantHost: "smtp.x.io:587"},
		{name: "the local override reaches Zitadel", settings: enabledSMTP("NONE"), override: "mailpit:1025", wantHost: "mailpit:1025"},
		{name: "turning email off turns off Zitadel's too", settings: platformclient.SMTPSettings{Host: "smtp.x.io", Port: 587}, disabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := &fakeSMTPSource{settings: tt.settings}
			provider := &fakeSMTPProvider{}
			if err := service.NewSMTPSync(source, provider, tt.override, "fp-key").Sync(context.Background()); err != nil {
				t.Fatal(err)
			}
			if tt.disabled {
				if provider.disabled != 1 || len(provider.synced) != 0 {
					t.Errorf("provider = %+v", provider)
				}
				return
			}
			if len(provider.synced) != 1 {
				t.Fatalf("synced = %+v", provider.synced)
			}
			got := provider.synced[0]
			if got.Host != tt.wantHost || got.TLS != tt.wantTLS || got.SenderAddress != "a@x.io" || got.SenderName != "X" || got.User != "u" || got.Password != "p" {
				t.Errorf("provider = %+v", got)
			}
		})
	}
}

// A failed read must never look like email being off, or an outage would turn off password resets.
func TestSMTPSync_ReadFailureChangesNothing(t *testing.T) {
	provider := &fakeSMTPProvider{}
	err := service.NewSMTPSync(&fakeSMTPSource{err: errors.New("down")}, provider, "", "fp-key").Sync(context.Background())
	if err == nil || provider.disabled != 0 || len(provider.synced) != 0 {
		t.Errorf("err = %v, provider = %+v", err, provider)
	}
}

func TestSMTPSync_HandlePlatformEvent(t *testing.T) {
	event := func(t *testing.T, eventType string) eventbus.Event {
		t.Helper()
		evt, err := eventbus.NewEvent(eventType, "", "platform-service", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		return evt
	}
	t.Run("a settings change syncs", func(t *testing.T) {
		provider := &fakeSMTPProvider{}
		sync := service.NewSMTPSync(&fakeSMTPSource{settings: enabledSMTP("TLS")}, provider, "", "fp-key")
		if err := sync.HandlePlatformEvent(context.Background(), event(t, "platform.settings.updated.v1")); err != nil {
			t.Fatal(err)
		}
		if len(provider.synced) != 1 {
			t.Errorf("synced = %+v", provider.synced)
		}
	})
	t.Run("a school's override doesn't touch Zitadel's mail server", func(t *testing.T) {
		source := &fakeSMTPSource{settings: enabledSMTP("TLS")}
		evt, err := eventbus.NewEvent("platform.settings.updated.v1", "tenant-a", "platform-service", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := service.NewSMTPSync(source, &fakeSMTPProvider{}, "", "fp-key").HandlePlatformEvent(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
		if source.reads != 0 {
			t.Errorf("reads = %d", source.reads)
		}
	})
	t.Run("other events are ignored", func(t *testing.T) {
		source := &fakeSMTPSource{settings: enabledSMTP("TLS")}
		sync := service.NewSMTPSync(source, &fakeSMTPProvider{}, "", "fp-key")
		if err := sync.HandlePlatformEvent(context.Background(), event(t, "platform.maintenance_mode.toggled.v1")); err != nil {
			t.Fatal(err)
		}
		if source.reads != 0 {
			t.Errorf("reads = %d", source.reads)
		}
	})
	t.Run("a failure is returned so the event is redelivered", func(t *testing.T) {
		provider := &fakeSMTPProvider{err: errors.New("zitadel down")}
		sync := service.NewSMTPSync(&fakeSMTPSource{settings: enabledSMTP("TLS")}, provider, "", "fp-key")
		if err := sync.HandlePlatformEvent(context.Background(), event(t, "platform.settings.updated.v1")); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestSMTPSync_ReconcileStopsWithTheService(t *testing.T) {
	source := &fakeSMTPSource{err: errors.New("still starting")}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.NewSMTPSync(source, &fakeSMTPProvider{}, "", "fp-key").ReconcileUntilDone(ctx)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reconcile kept waiting after the service was told to stop")
	}
}
