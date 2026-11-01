package mailer_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ratanachh/skool-management/pkg/mailer"
	"github.com/ratanachh/skool-management/pkg/netguard"
)

func TestTenantDynamic_KeepsSchoolsApart(t *testing.T) {
	var mu sync.Mutex
	reads := map[string]int{}
	d := mailer.NewTenantDynamic(func(_ context.Context, tenantID string) (mailer.Config, error) {
		mu.Lock()
		defer mu.Unlock()
		reads[tenantID]++
		if tenantID == "broken" {
			return mailer.Config{}, errors.New("settings unavailable")
		}
		// The empty Config means sending is off, so a send reports ErrDisabled without a mail server.
		return mailer.Config{}, nil
	})
	ctx := context.Background()

	var wg sync.WaitGroup
	for range 10 {
		for _, tenantID := range []string{"a", "b"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := d.SendForTenant(ctx, tenantID, testMessage); !errors.Is(err, mailer.ErrDisabled) {
					t.Errorf("tenant %s: err = %v", tenantID, err)
				}
			}()
		}
	}
	wg.Wait()

	mu.Lock()
	if reads["a"] != 1 || reads["b"] != 1 {
		t.Errorf("reads = %v, want one per school, cached after that", reads)
	}
	mu.Unlock()

	err := d.SendForTenant(ctx, "broken", testMessage)
	if err == nil || errors.Is(err, mailer.ErrDisabled) {
		t.Errorf("a school whose settings can't be read: err = %v, want a retryable error", err)
	}
}

func TestTenantDynamic_SendsThroughTheSchoolsServer(t *testing.T) {
	schoolServer, globalServer := startFakeSMTP(t), startFakeSMTP(t)
	d := mailer.NewTenantDynamic(func(_ context.Context, tenantID string) (mailer.Config, error) {
		if tenantID == "school" {
			return schoolServer.cfg(), nil
		}
		return globalServer.cfg(), nil
	})
	ctx := context.Background()
	if err := d.SendForTenant(ctx, "school", mailer.Message{To: "school@x.io", Subject: "hi", TextBody: "hello"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SendForTenant(ctx, "other", mailer.Message{To: "other@x.io", Subject: "hi", TextBody: "hello"}); err != nil {
		t.Fatal(err)
	}

	received := func(s *fakeSMTP) string {
		s.mu.Lock()
		defer s.mu.Unlock()
		return strings.Join(s.rcpt, ",")
	}
	if got := received(schoolServer); !strings.Contains(got, "school@x.io") || strings.Contains(got, "other@x.io") {
		t.Errorf("school's server received %q", got)
	}
	if got := received(globalServer); !strings.Contains(got, "other@x.io") || strings.Contains(got, "school@x.io") {
		t.Errorf("global server received %q", got)
	}
}

func TestSMTPMailer_PublicNetworkOnlyRefusesAnInternalServer(t *testing.T) {
	server := startFakeSMTP(t)
	cfg := server.cfg()
	cfg.PublicNetworkOnly = true
	err := mailer.NewSMTPMailer(cfg).Send(context.Background(), testMessage)
	if !errors.Is(err, netguard.ErrBlockedAddress) {
		t.Fatalf("err = %v, want the connection refused", err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.rcpt) != 0 {
		t.Error("the message reached the internal server")
	}
}
