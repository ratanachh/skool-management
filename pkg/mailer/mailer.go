// Package mailer sends email over SMTP with net/smtp, and honours context
// deadlines, which net/smtp's own SendMail does not.
package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/ratanachh/skool-management/pkg/netguard"
)

// ErrDisabled is returned by Send when no SMTP host is configured.
var ErrDisabled = errors.New("email sending is disabled: no SMTP host configured")

// Message is one email with a plain-text and an HTML alternative.
type Message struct {
	To       string
	ToName   string
	Subject  string
	TextBody string
	HTMLBody string
}

// Config locates one SMTP server and the sender identity. An empty Host disables sending.
type Config struct {
	Host        string
	Port        int
	Username    string
	Password    string
	FromAddress string
	FromName    string
	// StartTLS requires upgrading the connection with STARTTLS before authenticating.
	StartTLS bool
	// ImplicitTLS connects over TLS from the start, as servers on port 465 expect.
	ImplicitTLS bool
	// PublicNetworkOnly refuses to connect anywhere but the public internet, for a server chosen by
	// someone who shouldn't be able to reach the platform's own network.
	PublicNetworkOnly bool
}

// SMTPMailer sends Messages through one SMTP server.
type SMTPMailer struct {
	cfg     Config
	rootCAs *x509.CertPool
}

func NewSMTPMailer(cfg Config) *SMTPMailer {
	return &SMTPMailer{cfg: cfg}
}

// Enabled reports whether an SMTP host is configured.
func (m *SMTPMailer) Enabled() bool {
	return m.cfg.Host != ""
}

// Send delivers msg, bounded by ctx (default 15s if ctx has no deadline).
func (m *SMTPMailer) Send(ctx context.Context, msg Message) error {
	if !m.Enabled() {
		return ErrDisabled
	}
	from, err := mail.ParseAddress(m.cfg.FromAddress)
	if err != nil {
		return fmt.Errorf("invalid sender address %q: %w", m.cfg.FromAddress, err)
	}
	from.Name = m.cfg.FromName
	to, err := mail.ParseAddress(msg.To)
	if err != nil {
		return fmt.Errorf("invalid recipient address %q: %w", msg.To, err)
	}
	to.Name = msg.ToName

	body, err := buildMIME(from, to, msg)
	if err != nil {
		return err
	}

	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	addr := net.JoinHostPort(m.cfg.Host, strconv.Itoa(m.port()))
	dialer := &net.Dialer{}
	if m.cfg.PublicNetworkOnly {
		dialer.Control = netguard.PublicOnlyControl
	}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("failed to connect to SMTP server %s: %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			_ = conn.Close()
			return fmt.Errorf("failed to set SMTP deadline: %w", err)
		}
	}

	if m.cfg.ImplicitTLS {
		tlsConn := tls.Client(conn, m.tlsConfig())
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return fmt.Errorf("SMTP TLS handshake with %s failed: %w", addr, err)
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, m.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("SMTP handshake with %s failed: %w", addr, err)
	}
	defer client.Close()

	if m.cfg.StartTLS {
		if err := client.StartTLS(m.tlsConfig()); err != nil {
			return fmt.Errorf("SMTP STARTTLS failed: %w", err)
		}
	}
	if m.cfg.Username != "" {
		if err := client.Auth(smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.Host)); err != nil {
			return fmt.Errorf("SMTP authentication failed: %w", err)
		}
	}
	if err := client.Mail(from.Address); err != nil {
		return fmt.Errorf("SMTP MAIL FROM rejected: %w", err)
	}
	if err := client.Rcpt(to.Address); err != nil {
		return fmt.Errorf("SMTP RCPT TO rejected: %w", err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA rejected: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		_ = w.Close()
		return fmt.Errorf("failed to write SMTP message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP server rejected the message: %w", err)
	}
	return client.Quit()
}

func (m *SMTPMailer) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: m.cfg.Host, MinVersion: tls.VersionTLS12, RootCAs: m.rootCAs}
}

func (m *SMTPMailer) port() int {
	if m.cfg.Port > 0 {
		return m.cfg.Port
	}
	return 25
}

// buildMIME renders a multipart/alternative message. Header values are validated against CR/LF so
// user-controlled names or subjects can't inject extra headers.
func buildMIME(from *mail.Address, to *mail.Address, msg Message) ([]byte, error) {
	for _, v := range []string{msg.Subject, from.Name, to.Name} {
		if strings.ContainsAny(v, "\r\n") {
			return nil, fmt.Errorf("email header value contains a line break")
		}
	}

	boundaryBytes := make([]byte, 12)
	if _, err := rand.Read(boundaryBytes); err != nil {
		return nil, fmt.Errorf("failed to generate MIME boundary: %w", err)
	}
	boundary := "skool-" + hex.EncodeToString(boundaryBytes)

	var buf bytes.Buffer
	writeHeader := func(name string, value string) {
		buf.WriteString(name + ": " + value + "\r\n")
	}
	writeHeader("From", from.String())
	writeHeader("To", to.String())
	writeHeader("Subject", mime.QEncoding.Encode("utf-8", msg.Subject))
	writeHeader("Date", time.Now().UTC().Format(time.RFC1123Z))
	writeHeader("MIME-Version", "1.0")
	writeHeader("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
	buf.WriteString("\r\n")

	for _, part := range []struct {
		contentType string
		body        string
	}{
		{"text/plain; charset=utf-8", msg.TextBody},
		{"text/html; charset=utf-8", msg.HTMLBody},
	} {
		if part.body == "" {
			continue
		}
		buf.WriteString("--" + boundary + "\r\n")
		writeHeader("Content-Type", part.contentType)
		writeHeader("Content-Transfer-Encoding", "quoted-printable")
		buf.WriteString("\r\n")
		qp := quotedprintable.NewWriter(&buf)
		if _, err := qp.Write([]byte(part.body)); err != nil {
			return nil, fmt.Errorf("failed to encode email body: %w", err)
		}
		if err := qp.Close(); err != nil {
			return nil, fmt.Errorf("failed to encode email body: %w", err)
		}
		buf.WriteString("\r\n")
	}
	buf.WriteString("--" + boundary + "--\r\n")
	return buf.Bytes(), nil
}
