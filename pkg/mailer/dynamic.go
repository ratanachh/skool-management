package mailer

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// configTTL is how long a Dynamic mailer reuses settings, and so the longest a saved change takes to
// apply.
const configTTL = time.Minute

// ConfigSource fetches the current settings. A failure must be an error rather than an empty Config,
// which means sending is turned off.
type ConfigSource func(ctx context.Context) (Config, error)

// Dynamic sends through whatever settings source currently reports, so they can change without a
// restart. If source fails it keeps using the last settings it read, so a brief outage of the settings
// service doesn't stop mail. It is safe for concurrent use.
type Dynamic struct {
	source ConfigSource
	now    func() time.Time

	mu        sync.Mutex
	cfg       Config
	loaded    bool
	fetchedAt time.Time
}

// NewDynamic builds a Dynamic mailer reading its settings from source.
func NewDynamic(source ConfigSource) *Dynamic {
	return &Dynamic{source: source, now: time.Now}
}

// Send delivers msg with the current settings. It returns ErrDisabled when sending is turned off, and
// another error when settings have never been read, so the caller can retry.
func (d *Dynamic) Send(ctx context.Context, msg Message) error {
	cfg, err := d.current(ctx)
	if err != nil {
		return err
	}
	return NewSMTPMailer(cfg).Send(ctx, msg)
}

func (d *Dynamic) current(ctx context.Context) (Config, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.loaded && d.now().Sub(d.fetchedAt) < configTTL {
		return d.cfg, nil
	}
	cfg, err := d.source(ctx)
	if err != nil {
		if d.loaded {
			return d.cfg, nil
		}
		return Config{}, fmt.Errorf("failed to read email settings: %w", err)
	}
	d.cfg, d.loaded, d.fetchedAt = cfg, true, d.now()
	return cfg, nil
}
