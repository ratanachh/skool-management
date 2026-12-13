package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// PermissionWatchRetry is the longest the gateway waits before trying again to watch for events
// when NATS or the stream isn't available yet. The first retry comes after watchRetryFirst and each
// failed one doubles the wait, up to this.
const PermissionWatchRetry = 30 * time.Second

// watchRetryFirst is the first wait before watching again.
const watchRetryFirst = time.Second

// StreamCheckInterval is how often a running watch checks that its stream is still the one it
// started on. A NATS server restarted without storage loses its streams; when a service creates the
// stream again, the old consumer's position points past the new stream's messages and it would
// stay silent, so the watch is started again on the new stream.
const StreamCheckInterval = 15 * time.Second

// PermissionCache drops cached user metadata. Satisfied by *zitadel.JWTValidator.
type PermissionCache interface {
	Forget(userID string)
	ForgetAll()
}

// EventWatcher hands every new event on a stream's subjects to a handler, until ctx is cancelled,
// and tells when a stream was created. Satisfied by *eventbus.NATSBus.
type EventWatcher interface {
	Watch(ctx context.Context, streamName string, subjectFilter string, handler func(ctx context.Context, evt eventbus.Event)) error
	// StreamCreated answers an error wrapping eventbus.ErrStreamNotFound when the stream is gone.
	StreamCreated(ctx context.Context, streamName string) (time.Time, error)
}

// ConnectWatcher opens a connection to watch events on, and returns the function that closes it.
type ConnectWatcher func() (EventWatcher, func(), error)

// PermissionChangeListener applies granted or revoked permissions at the gateway as soon as
// auth-service publishes the change, instead of after the metadata cache TTL. The TTL is still
// the backstop: while the listener isn't connected, a change takes up to that long.
type PermissionChangeListener struct {
	cache  PermissionCache
	timing watchTiming
}

func NewPermissionChangeListener(cache PermissionCache) *PermissionChangeListener {
	return &PermissionChangeListener{cache: cache, timing: defaultWatchTiming()}
}

// UseRetryInterval changes the longest Run waits between attempts to start watching.
func (l *PermissionChangeListener) UseRetryInterval(d time.Duration) {
	l.timing.retry = d
}

// UseStreamCheckInterval changes how often a running watch checks its stream.
func (l *PermissionChangeListener) UseStreamCheckInterval(d time.Duration) {
	l.timing.check = d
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
	watchEvents(ctx, connect, authEventsStream, permissionsGrantedSubjects, l.HandleEvent, l.timing,
		"permission changes", "they apply when the metadata cache expires")
}

// watchTiming is how long watchEvents waits: retry is the longest wait before trying again, check
// how often a running watch checks its stream.
type watchTiming struct {
	retry time.Duration
	check time.Duration
}

func defaultWatchTiming() watchTiming {
	return watchTiming{retry: PermissionWatchRetry, check: StreamCheckInterval}
}

// watchEvents hands every new event on a stream's subjects to handle until ctx is cancelled. While
// connecting or starting the watch fails it retries, waiting watchRetryFirst and doubling the wait
// each time up to timing.retry. Once watching, the connection reconnects by itself; when the stream
// is deleted or replaced by a new one, the watch is dropped and started again the same way. what
// names the events and fallback what happens meanwhile, for the logs.
func watchEvents(ctx context.Context, connect ConnectWatcher, stream string, subjects string, handle func(ctx context.Context, evt eventbus.Event), timing watchTiming, what string, fallback string) {
	wait := min(watchRetryFirst, timing.retry)
	for {
		err := watchOnce(ctx, connect, stream, subjects, handle, timing.check, what)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errStreamReplaced) {
			// It was watching until now: start again quickly.
			wait = min(watchRetryFirst, timing.retry)
		}
		logger.Warn("Can't watch for "+what+" yet: "+fallback,
			zap.Duration("retry_in", wait), zap.Error(err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, timing.retry)
	}
}

// errStreamReplaced reports that a running watch stopped because its stream was deleted or created
// again.
var errStreamReplaced = errors.New("the stream was deleted or created again")

// watchOnce connects, starts watching and keeps watching until ctx is cancelled (nil) or the stream
// is gone or replaced (errStreamReplaced). Any other answer is why the watch couldn't start.
func watchOnce(ctx context.Context, connect ConnectWatcher, stream string, subjects string, handle func(ctx context.Context, evt eventbus.Event), check time.Duration, what string) error {
	watcher, closeWatcher, err := connect()
	if err != nil {
		return err
	}
	defer closeWatcher()
	watchCtx, stopWatching := context.WithCancel(ctx)
	defer stopWatching()

	created, err := watcher.StreamCreated(watchCtx, stream)
	if err != nil {
		return err
	}
	if err := watcher.Watch(watchCtx, stream, subjects, handle); err != nil {
		return err
	}
	logger.Info("Watching for "+what, zap.String("stream", stream), zap.Time("stream_created", created))

	ticker := time.NewTicker(check)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		now, err := watcher.StreamCreated(watchCtx, stream)
		switch {
		case errors.Is(err, eventbus.ErrStreamNotFound):
			return fmt.Errorf("%w: %w", errStreamReplaced, err)
		case err != nil:
			// NATS unreachable for now: the connection reconnects by itself and the consumer resumes.
			logger.Debug("Can't check the stream for "+what, zap.String("stream", stream), zap.Error(err))
		case !now.Equal(created):
			return fmt.Errorf("%w: %s was created again at %s", errStreamReplaced, stream, now.Format(time.RFC3339Nano))
		}
	}
}
