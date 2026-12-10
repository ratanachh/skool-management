package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

// auth-service's event for a change to a user's custom permissions, mirrored here rather than
// importing auth-service's domain.
const (
	eventUserPermissionsGranted = "auth.user.permissions_granted.v1"
	authEventsStream            = "AUTH_EVENTS"
	permissionsGrantedSubjects  = "skool.auth.user.permissions_granted.*"
)

// PermissionWatchRetry is how long the gateway waits before trying again to watch for permission
// changes when NATS or the stream isn't available yet.
const PermissionWatchRetry = 30 * time.Second

// PermissionCache drops cached user metadata. Satisfied by *zitadel.JWTValidator.
type PermissionCache interface {
	Forget(userID string)
	ForgetAll()
}

// EventWatcher hands every new event on a stream's subjects to a handler. Satisfied by
// *eventbus.NATSBus.
type EventWatcher interface {
	Watch(ctx context.Context, streamName string, subjectFilter string, handler func(ctx context.Context, evt eventbus.Event)) error
}

// ConnectWatcher opens a connection to watch events on, and returns the function that closes it.
type ConnectWatcher func() (EventWatcher, func(), error)

// PermissionChangeListener applies granted or revoked permissions at the gateway as soon as
// auth-service publishes the change, instead of after the metadata cache TTL. The TTL is still
// the backstop: while the listener isn't connected, a change takes up to that long.
type PermissionChangeListener struct {
	cache PermissionCache
	retry time.Duration
}

func NewPermissionChangeListener(cache PermissionCache) *PermissionChangeListener {
	return &PermissionChangeListener{cache: cache, retry: PermissionWatchRetry}
}

// UseRetryInterval changes how long Run waits between attempts to start watching.
func (l *PermissionChangeListener) UseRetryInterval(d time.Duration) {
	l.retry = d
}

// HandleEvent drops the cached metadata of the user whose permissions changed. An event that
// doesn't say who (published before it carried the Zitadel ID, or malformed) drops everyone's,
// which only costs a metadata read per active user.
func (l *PermissionChangeListener) HandleEvent(_ context.Context, evt eventbus.Event) {
	if evt.Type != eventUserPermissionsGranted {
		return
	}
	var p struct {
		ExternalID string `json:"external_id"`
	}
	if err := json.Unmarshal(evt.Payload, &p); err != nil || p.ExternalID == "" {
		logger.Warn("Permission change doesn't name the Zitadel user: dropping all cached permissions",
			zap.String("event_id", evt.ID), zap.Error(err))
		l.cache.ForgetAll()
		return
	}
	l.cache.Forget(p.ExternalID)
}

// Run watches for permission changes until ctx is cancelled. While connecting or starting the
// watch fails (NATS down, or auth-service hasn't created its stream yet) it retries every
// PermissionWatchRetry; once watching, the connection reconnects by itself.
func (l *PermissionChangeListener) Run(ctx context.Context, connect ConnectWatcher) {
	watchEvents(ctx, connect, authEventsStream, permissionsGrantedSubjects, l.HandleEvent, l.retry,
		"permission changes", "they apply when the metadata cache expires")
}

// watchEvents hands every new event on a stream's subjects to handle until ctx is cancelled. While
// connecting or starting the watch fails it retries every retry; once watching, the connection
// reconnects by itself. what names the events and fallback what happens meanwhile, for the logs.
func watchEvents(ctx context.Context, connect ConnectWatcher, stream string, subjects string, handle func(ctx context.Context, evt eventbus.Event), retry time.Duration, what string, fallback string) {
	for {
		watcher, closeWatcher, err := connect()
		if err == nil {
			err = watcher.Watch(ctx, stream, subjects, handle)
			if err == nil {
				logger.Info("Watching for " + what)
				<-ctx.Done()
				closeWatcher()
				return
			}
			closeWatcher()
		}
		logger.Warn("Can't watch for "+what+" yet: "+fallback,
			zap.Duration("retry_in", retry), zap.Error(err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}
