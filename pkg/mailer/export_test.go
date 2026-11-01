package mailer

import (
	"crypto/x509"
	"time"
)

// NewSMTPMailerTrusting lets tests use a fake server's own certificate.
func NewSMTPMailerTrusting(cfg Config, roots *x509.CertPool) *SMTPMailer {
	return &SMTPMailer{cfg: cfg, rootCAs: roots}
}

// SetClock lets tests move time past the settings cache.
func (d *Dynamic) SetClock(now func() time.Time) { d.now = now }
