package eventbus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/ratanachh/skool-management/pkg/logger"
	"go.uber.org/zap"
)

var (
	_ Publisher  = (*NATSBus)(nil)
	_ Subscriber = (*NATSBus)(nil)
)

// NATSBus is a minimal NATS JetStream-backed Publisher and Subscriber.
type NATSBus struct {
	conn *nats.Conn
	js   jetstream.JetStream
}

// NewNATSBus connects to NATS (e.g. "nats://localhost:4222") and opens a JetStream context.
func NewNATSBus(url string) (*NATSBus, error) {
	conn, err := nats.Connect(url, nats.Timeout(5*time.Second), nats.MaxReconnects(-1))
	if err != nil {
		return nil, fmt.Errorf("failed to connect to NATS at %s: %w", url, err)
	}
	js, err := jetstream.New(conn)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to initialize JetStream context: %w", err)
	}
	return &NATSBus{conn: conn, js: js}, nil
}

// DuplicateWindow is how long JetStream remembers published message IDs (event IDs) to drop
// repeats. It covers the outbox relay re-sending a batch after a failed commit or a restart.
const DuplicateWindow = 10 * time.Minute

// Stream retention. Several streams have no consumer yet (their events are published for future
// readers), and JetStream keeps messages forever by default, so every stream is capped by age and
// size and drops its oldest messages first. A consumer that falls further behind than StreamMaxAge
// misses events, which is far beyond any outage the services are meant to ride out.
const (
	StreamMaxAge   = 30 * 24 * time.Hour
	StreamMaxBytes = 1 << 30 // 1 GiB
)

// EnsureStream idempotently creates or updates the named stream. Call once at service startup.
// Updating also applies the retention limits to streams created before they existed.
func (b *NATSBus) EnsureStream(ctx context.Context, name string, subjects []string) error {
	_, err := b.js.CreateOrUpdateStream(ctx, streamConfig(name, subjects))
	if err != nil {
		return fmt.Errorf("failed to ensure JetStream stream %s: %w", name, err)
	}
	return nil
}

// ErrStreamNotFound is returned by StreamCreated when the stream doesn't exist.
var ErrStreamNotFound = errors.New("eventbus: stream not found")

// StreamCreated returns when the named stream was created. A stream that is deleted and created
// again (a NATS server restarted without storage, then EnsureStream) gets a new time, which is how a
// watcher tells that its consumer's position no longer means anything.
func (b *NATSBus) StreamCreated(ctx context.Context, name string) (time.Time, error) {
	stream, err := b.js.Stream(ctx, name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return time.Time{}, fmt.Errorf("%w: %s", ErrStreamNotFound, name)
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to read JetStream stream %s: %w", name, err)
	}
	return stream.CachedInfo().Created, nil
}

// streamConfig is the configuration every service's streams share.
func streamConfig(name string, subjects []string) jetstream.StreamConfig {
	return jetstream.StreamConfig{
		Name:       name,
		Subjects:   subjects,
		Storage:    jetstream.FileStorage,
		Duplicates: DuplicateWindow,
		Retention:  jetstream.LimitsPolicy,
		Discard:    jetstream.DiscardOld,
		MaxAge:     StreamMaxAge,
		MaxBytes:   StreamMaxBytes,
	}
}

// Publish marshals evt and publishes it to its derived subject (see Event.Subject). The event ID
// is the JetStream message ID, so publishing the same event again within DuplicateWindow is
// acknowledged without storing (or delivering) a second copy.
func (b *NATSBus) Publish(ctx context.Context, evt Event) error {
	data, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("failed to marshal event %s (%s): %w", evt.ID, evt.Type, err)
	}
	if _, err := b.js.Publish(ctx, evt.Subject(), data, jetstream.WithMsgID(evt.ID)); err != nil {
		return fmt.Errorf("failed to publish event %s to subject %s: %w", evt.ID, evt.Subject(), err)
	}
	return nil
}

// Watch hands handler every message published to subjectFilter on streamName from now on, until
// ctx is cancelled. Unlike Subscribe it keeps no durable state: every running instance sees every
// message (a fan-out, not a work queue), nothing is acknowledged or redelivered, and messages
// published while the instance was down are never seen. Use it for notices each instance acts on
// locally, such as dropping a cache entry, where missing one only delays the change.
func (b *NATSBus) Watch(ctx context.Context, streamName string, subjectFilter string, handler func(ctx context.Context, evt Event)) error {
	cons, err := b.js.OrderedConsumer(ctx, streamName, jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{subjectFilter},
		DeliverPolicy:  jetstream.DeliverNewPolicy,
	})
	if err != nil {
		return fmt.Errorf("failed to watch %s on stream %s: %w", subjectFilter, streamName, err)
	}
	consumeCtx, err := cons.Consume(func(msg jetstream.Msg) {
		var evt Event
		if err := json.Unmarshal(msg.Data(), &evt); err != nil {
			logger.Error("eventbus: ignoring watched message that is not a valid event",
				zap.String("stream", streamName), zap.String("subject", msg.Subject()), zap.Error(err))
			return
		}
		handler(ctx, evt)
	})
	if err != nil {
		return fmt.Errorf("failed to start watching %s on stream %s: %w", subjectFilter, streamName, err)
	}
	go func() {
		<-ctx.Done()
		consumeCtx.Stop()
	}()
	return nil
}

// MaxDeliveries is how many times a message is delivered before the subscriber gives up on it.
const MaxDeliveries = 10

const (
	retryBaseDelay = time.Second
	retryMaxDelay  = time.Minute
)

// RetryDelay is how long a failed delivery waits before the next attempt: one second after the
// first failure, doubling each time, at most a minute. So a dependency outage (SMTP, the
// database) is retried over several minutes rather than in a hot loop.
func RetryDelay(failedDeliveries uint64) time.Duration {
	delay := retryBaseDelay
	for i := uint64(1); i < failedDeliveries && delay < retryMaxDelay; i++ {
		delay *= 2
	}
	return min(delay, retryMaxDelay)
}

// Subscribe creates (or reuses) a durable JetStream consumer on streamName filtered to
// subjectFilter, and consumes messages with handler until ctx is cancelled:
//   - success acknowledges the message;
//   - a message that isn't a valid Event, or a handler error wrapped with Permanent, is
//     terminated (dropped, never redelivered) and logged;
//   - any other handler error redelivers the message after RetryDelay, until its last allowed
//     delivery (MaxDeliveries) fails too, when it is terminated and logged as given up.
func (b *NATSBus) Subscribe(ctx context.Context, streamName string, subjectFilter string, durableName string, handler Handler) error {
	cons, err := b.js.CreateOrUpdateConsumer(ctx, streamName, jetstream.ConsumerConfig{
		Durable:       durableName,
		FilterSubject: subjectFilter,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       30 * time.Second,
		MaxDeliver:    MaxDeliveries,
	})
	if err != nil {
		return fmt.Errorf("failed to create durable consumer %s on stream %s: %w", durableName, streamName, err)
	}

	consumeCtx, err := cons.Consume(func(msg jetstream.Msg) {
		handleDelivery(ctx, durableName, msg, handler)
	})
	if err != nil {
		return fmt.Errorf("failed to start consuming on durable %s: %w", durableName, err)
	}

	go func() {
		<-ctx.Done()
		consumeCtx.Stop()
	}()
	return nil
}

func handleDelivery(ctx context.Context, consumer string, msg jetstream.Msg, handler Handler) {
	var evt Event
	if err := json.Unmarshal(msg.Data(), &evt); err != nil {
		logger.Error("eventbus: dropping message that is not a valid event",
			zap.String("consumer", consumer), zap.String("subject", msg.Subject()), zap.Error(err))
		_ = msg.Term()
		return
	}

	err := handler(ctx, evt)
	if err == nil {
		_ = msg.Ack()
		return
	}
	fields := []zap.Field{zap.String("consumer", consumer), zap.String("event_id", evt.ID), zap.String("event_type", evt.Type), zap.Error(err)}
	if errors.Is(err, ErrPermanent) {
		logger.Error("eventbus: dropping event after a permanent handler failure", fields...)
		_ = msg.Term()
		return
	}

	var delivered uint64 = 1
	if meta, merr := msg.Metadata(); merr == nil {
		delivered = meta.NumDelivered
	}
	if delivered >= MaxDeliveries {
		logger.Error("eventbus: giving up on event after its last allowed delivery failed",
			append(fields, zap.Uint64("deliveries", delivered))...)
		_ = msg.Term()
		return
	}
	logger.Warn("eventbus: event handling failed, will retry",
		append(fields, zap.Uint64("deliveries", delivered), zap.Duration("retry_in", RetryDelay(delivered)))...)
	_ = msg.NakWithDelay(RetryDelay(delivered))
}

// Close drains and closes the underlying NATS connection.
func (b *NATSBus) Close() {
	b.conn.Close()
}

// Ping verifies the NATS connection with a server round-trip (PING/PONG), bounded by ctx.
func (b *NATSBus) Ping(ctx context.Context) error {
	if !b.conn.IsConnected() {
		return fmt.Errorf("nats connection is %s", b.conn.Status())
	}
	if err := b.conn.FlushWithContext(ctx); err != nil {
		return fmt.Errorf("nats ping failed: %w", err)
	}
	return nil
}
