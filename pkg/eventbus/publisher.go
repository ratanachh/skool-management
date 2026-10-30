package eventbus

import (
	"context"
	"errors"
	"fmt"
)

// Publisher is the minimal interface pkg/outbox's Relay depends on, so tests and the relay
// itself can use a fake instead of a real broker.
type Publisher interface {
	Publish(ctx context.Context, evt Event) error
}

// Handler processes one delivered event. Returning nil acknowledges it. Returning an error
// redelivers it after a backoff (see RetryDelay), up to MaxDeliveries in all; wrap the error with
// Permanent when retrying can't help (e.g. a payload that doesn't decode), and the message is
// dropped at once instead.
type Handler func(ctx context.Context, evt Event) error

// ErrPermanent marks a handler failure that retrying won't fix. See Permanent.
var ErrPermanent = errors.New("permanent event handling failure")

// Permanent wraps err so the subscriber drops the message instead of redelivering it.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrPermanent, err)
}

// Subscriber attaches a durable JetStream consumer to a stream/subject filter.
type Subscriber interface {
	Subscribe(ctx context.Context, streamName string, subjectFilter string, durableName string, handler Handler) error
}
