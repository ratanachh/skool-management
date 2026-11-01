package mailer_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/mailer"
)

var testMessage = mailer.Message{To: "a@b.c", Subject: "hi", TextBody: "hello"}

func TestDynamic_ReadsSettingsAtSendTime(t *testing.T) {
	first, second := startFakeSMTP(t), startFakeSMTP(t)
	current := first.cfg()
	var reads atomic.Int32
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	d := mailer.NewDynamic(func(context.Context) (mailer.Config, error) {
		reads.Add(1)
		return current, nil
	})
	d.SetClock(func() time.Time { return now })
	ctx := context.Background()

	if err := d.Send(ctx, testMessage); err != nil {
		t.Fatal(err)
	}
	if err := d.Send(ctx, testMessage); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 1 {
		t.Errorf("reads = %d, want settings cached between sends", reads.Load())
	}

	current = second.cfg()
	now = now.Add(2 * time.Minute)
	if err := d.Send(ctx, testMessage); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 2 {
		t.Errorf("reads = %d, want a new read after the cache expires", reads.Load())
	}
	second.mu.Lock()
	defer second.mu.Unlock()
	if len(second.rcpt) != 1 {
		t.Errorf("the new server got %d messages, want 1: a saved change must apply without a restart", len(second.rcpt))
	}
}

func TestDynamic_DisabledSettings(t *testing.T) {
	d := mailer.NewDynamic(func(context.Context) (mailer.Config, error) { return mailer.Config{}, nil })
	if err := d.Send(context.Background(), testMessage); !errors.Is(err, mailer.ErrDisabled) {
		t.Errorf("err = %v, want ErrDisabled", err)
	}
}

func TestDynamic_SettingsServiceDown(t *testing.T) {
	down := errors.New("tenant-service unreachable")

	t.Run("nothing read yet is an error to retry, not disabled mail", func(t *testing.T) {
		d := mailer.NewDynamic(func(context.Context) (mailer.Config, error) { return mailer.Config{}, down })
		err := d.Send(context.Background(), testMessage)
		if !errors.Is(err, down) || errors.Is(err, mailer.ErrDisabled) {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("keeps sending with the last settings it read", func(t *testing.T) {
		srv := startFakeSMTP(t)
		now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		var failing atomic.Bool
		d := mailer.NewDynamic(func(context.Context) (mailer.Config, error) {
			if failing.Load() {
				return mailer.Config{}, down
			}
			return srv.cfg(), nil
		})
		d.SetClock(func() time.Time { return now })
		if err := d.Send(context.Background(), testMessage); err != nil {
			t.Fatal(err)
		}
		failing.Store(true)
		now = now.Add(time.Hour)
		if err := d.Send(context.Background(), testMessage); err != nil {
			t.Errorf("err = %v, want the last settings used during an outage", err)
		}
	})
}

// startFakeTLSSMTP serves SMTP over TLS from the first byte, as servers on port 465 do.
func startFakeTLSSMTP(t *testing.T) (*fakeSMTP, *x509.CertPool) {
	t.Helper()
	certServer := httptest.NewUnstartedServer(nil)
	certServer.StartTLS()
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeSMTP{ln: ln}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn)
		}
	}()
	return s, roots
}

func tlsConfig(t *testing.T, s *fakeSMTP) mailer.Config {
	t.Helper()
	host, port, err := net.SplitHostPort(s.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return mailer.Config{Host: host, Port: p, FromAddress: "no-reply@skoolsaas.com", ImplicitTLS: true}
}

func TestImplicitTLS(t *testing.T) {
	t.Run("delivers over TLS", func(t *testing.T) {
		srv, roots := startFakeTLSSMTP(t)
		if err := mailer.NewSMTPMailerTrusting(tlsConfig(t, srv), roots).Send(context.Background(), testMessage); err != nil {
			t.Fatal(err)
		}
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(srv.rcpt) != 1 {
			t.Errorf("recipients = %v", srv.rcpt)
		}
	})
	t.Run("refuses a certificate it doesn't trust", func(t *testing.T) {
		srv, _ := startFakeTLSSMTP(t)
		err := mailer.NewSMTPMailer(tlsConfig(t, srv)).Send(context.Background(), testMessage)
		if err == nil || !strings.Contains(err.Error(), "TLS handshake") {
			t.Errorf("err = %v, want a failed handshake", err)
		}
	})
	t.Run("won't send in the clear to a plain server", func(t *testing.T) {
		srv := startFakeSMTP(t)
		cfg := srv.cfg()
		cfg.ImplicitTLS = true
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := mailer.NewSMTPMailer(cfg).Send(ctx, testMessage); err == nil {
			t.Error("expected an error")
		}
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(srv.rcpt) != 0 {
			t.Errorf("message reached a server without TLS: %v", srv.rcpt)
		}
	})
}
