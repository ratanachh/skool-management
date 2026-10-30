package mailer_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/pkg/config"
	"github.com/ratanachh/skool-management/pkg/mailer"
)

// fakeSMTP is a minimal SMTP server that records one envelope and message per session.
type fakeSMTP struct {
	ln       net.Listener
	mu       sync.Mutex
	from     string
	rcpt     []string
	data     string
	rejectTo string // RCPT address to reject with 550
	stall    bool   // never send the greeting
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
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
	return s
}

func (s *fakeSMTP) cfg() config.SMTPConfig {
	host, port, _ := net.SplitHostPort(s.ln.Addr().String())
	p, _ := strconv.Atoi(port)
	return config.SMTPConfig{Host: host, Port: p, FromAddress: "no-reply@skoolsaas.com", FromName: "Skool"}
}

func (s *fakeSMTP) serve(conn net.Conn) {
	defer conn.Close()
	s.mu.Lock()
	stall, rejectTo := s.stall, s.rejectTo
	s.mu.Unlock()
	if stall {
		time.Sleep(2 * time.Second)
		return
	}
	r := bufio.NewReader(conn)
	reply := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
	reply("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimSpace(line)
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			reply("250 fake")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			s.mu.Lock()
			s.from = strings.Trim(cmd[len("MAIL FROM:"):], "<> ")
			s.mu.Unlock()
			reply("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			addr := strings.Trim(cmd[len("RCPT TO:"):], "<> ")
			if addr == rejectTo {
				reply("550 no such user")
				continue
			}
			s.mu.Lock()
			s.rcpt = append(s.rcpt, addr)
			s.mu.Unlock()
			reply("250 OK")
		case upper == "DATA":
			reply("354 go ahead")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(l)
			}
			s.mu.Lock()
			s.data = b.String()
			s.mu.Unlock()
			reply("250 queued")
		case upper == "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 OK")
		}
	}
}

func TestSendDeliversMultipartMessage(t *testing.T) {
	srv := startFakeSMTP(t)
	m := mailer.NewSMTPMailer(srv.cfg())

	err := m.Send(context.Background(), mailer.Message{
		To:       "mary.morgan@gmail.com",
		ToName:   "Mary Morgan",
		Subject:  "Your Skool password was changed ✓",
		TextBody: "Hello Mary,\nSign in: http://localhost:3001/login?login_hint=parent.mary&tenant=greenwood",
		HTMLBody: `<a href="http://localhost:3001/login?login_hint=parent.mary&amp;tenant=greenwood">Sign in</a>`,
	})
	if err != nil {
		t.Fatal(err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.from != "no-reply@skoolsaas.com" || len(srv.rcpt) != 1 || srv.rcpt[0] != "mary.morgan@gmail.com" {
		t.Fatalf("envelope from=%q rcpt=%v", srv.from, srv.rcpt)
	}

	msg, err := mail.ReadMessage(strings.NewReader(srv.data))
	if err != nil {
		t.Fatalf("message isn't valid RFC 5322: %v", err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != "Your Skool password was changed ✓" {
		t.Errorf("subject = %q (%v)", subject, err)
	}
	if to, _ := msg.Header.AddressList("To"); len(to) != 1 || to[0].Name != "Mary Morgan" {
		t.Errorf("To = %v", to)
	}
	if from, _ := msg.Header.AddressList("From"); len(from) != 1 || from[0].Name != "Skool" {
		t.Errorf("From = %v", from)
	}

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("content type = %q (%v)", mediaType, err)
	}
	parts := map[string]string{}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(quotedprintable.NewReader(part))
		ct, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		parts[ct] = string(body)
	}
	if !strings.Contains(parts["text/plain"], "login_hint=parent.mary&tenant=greenwood") {
		t.Errorf("text part = %q", parts["text/plain"])
	}
	if !strings.Contains(parts["text/html"], `href="http://localhost:3001/login?login_hint=parent.mary&amp;tenant=greenwood"`) {
		t.Errorf("html part = %q", parts["text/html"])
	}
}

func TestSendErrors(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(s *fakeSMTP)
		cfg     func(s *fakeSMTP) config.SMTPConfig
		msg     mailer.Message
		wantErr error
		timeout time.Duration
	}{
		{name: "disabled without host", cfg: func(*fakeSMTP) config.SMTPConfig { return config.SMTPConfig{} },
			msg: mailer.Message{To: "a@b.c", Subject: "x", TextBody: "x"}, wantErr: mailer.ErrDisabled},
		{name: "header injection in subject", msg: mailer.Message{To: "a@b.c", Subject: "hi\r\nBcc: evil@x.y", TextBody: "x"}},
		{name: "header injection in recipient name", msg: mailer.Message{To: "a@b.c", ToName: "Mary\nBcc: evil@x.y", Subject: "x", TextBody: "x"}},
		{name: "invalid recipient", msg: mailer.Message{To: "not-an-address", Subject: "x", TextBody: "x"}},
		{name: "recipient rejected", setup: func(s *fakeSMTP) { s.rejectTo = "gone@b.c" }, msg: mailer.Message{To: "gone@b.c", Subject: "x", TextBody: "x"}},
		{name: "server stalls past the context deadline", setup: func(s *fakeSMTP) { s.stall = true },
			msg: mailer.Message{To: "a@b.c", Subject: "x", TextBody: "x"}, timeout: 200 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startFakeSMTP(t)
			if tt.setup != nil {
				srv.mu.Lock()
				tt.setup(srv)
				srv.mu.Unlock()
			}
			cfg := srv.cfg()
			if tt.cfg != nil {
				cfg = tt.cfg(srv)
			}
			ctx := context.Background()
			if tt.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.timeout)
				defer cancel()
			}

			start := time.Now()
			err := mailer.NewSMTPMailer(cfg).Send(ctx, tt.msg)
			if err == nil {
				t.Fatal("expected an error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.timeout > 0 && time.Since(start) > time.Second {
				t.Errorf("Send ignored the context deadline (took %v)", time.Since(start))
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			if srv.data != "" {
				t.Errorf("a message was delivered despite the error")
			}
		})
	}
}
