package eventbus_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/ratanachh/skool-management/pkg/eventbus"
	"github.com/ratanachh/skool-management/pkg/testutil"
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	"github.com/testcontainers/testcontainers-go/wait"
)

// startNATS runs a JetStream-enabled NATS container and returns a bus connected to it plus its URL.
func startNATS(t *testing.T) (*eventbus.NATSBus, string) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping testcontainers integration test in -short mode")
	}
	ctx := context.Background()
	// A -race run of the whole repository starts containers from many packages at once, so a busy
	// Docker can take longer than the module's default minute to publish the client port.
	container, err := tcnats.Run(ctx, "nats:2.10-alpine", testcontainers.WithWaitStrategy(
		wait.ForListeningPort("4222/tcp").WithStartupTimeout(3*time.Minute)))
	if err != nil {
		testutil.DockerUnavailable(t, err)
	}
	t.Cleanup(func() { _ = container.Terminate(ctx) })
	url, err := container.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bus, err := eventbus.NewNATSBus(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	if err := bus.EnsureStream(ctx, "MEMBER_EVENTS", []string{"skool.member.>"}); err != nil {
		t.Fatal(err)
	}
	return bus, url
}

func TestNATSBus_EnsureStreamCapsRetention(t *testing.T) {
	bus, url := startNATS(t)
	ctx := context.Background()

	conn, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	// A stream made before retention limits existed keeps everything forever.
	if _, err := js.CreateStream(ctx, jetstream.StreamConfig{Name: "OLD_EVENTS", Subjects: []string{"skool.old.>"}, Storage: jetstream.FileStorage}); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"MEMBER_EVENTS", "OLD_EVENTS"} {
		subjects := map[string][]string{"MEMBER_EVENTS": {"skool.member.>"}, "OLD_EVENTS": {"skool.old.>"}}[name]
		if err := bus.EnsureStream(ctx, name, subjects); err != nil {
			t.Fatalf("EnsureStream(%s): %v", name, err)
		}
		stream, err := js.Stream(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		cfg := stream.CachedInfo().Config
		if cfg.MaxAge != eventbus.StreamMaxAge || cfg.MaxBytes != eventbus.StreamMaxBytes ||
			cfg.Discard != jetstream.DiscardOld || cfg.Retention != jetstream.LimitsPolicy {
			t.Errorf("%s: max age %v, max bytes %d, discard %v, retention %v; want %v, %d, old, limits",
				name, cfg.MaxAge, cfg.MaxBytes, cfg.Discard, cfg.Retention, eventbus.StreamMaxAge, int64(eventbus.StreamMaxBytes))
		}
		if cfg.Duplicates != eventbus.DuplicateWindow {
			t.Errorf("%s: duplicate window %v, want %v", name, cfg.Duplicates, eventbus.DuplicateWindow)
		}
	}
}

// A watcher tells a stream wiped and created again (NATS restarted without storage) by its creation
// time; a missing stream is ErrStreamNotFound.
func TestNATSBus_StreamCreated(t *testing.T) {
	bus, url := startNATS(t)
	ctx := context.Background()
	conn, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}

	first, err := bus.StreamCreated(ctx, "MEMBER_EVENTS")
	if err != nil || first.IsZero() {
		t.Fatalf("StreamCreated = %v, %v; want the creation time", first, err)
	}
	if err := js.DeleteStream(ctx, "MEMBER_EVENTS"); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.StreamCreated(ctx, "MEMBER_EVENTS"); !errors.Is(err, eventbus.ErrStreamNotFound) {
		t.Fatalf("deleted stream: err = %v, want ErrStreamNotFound", err)
	}
	if err := bus.EnsureStream(ctx, "MEMBER_EVENTS", []string{"skool.member.>"}); err != nil {
		t.Fatal(err)
	}
	second, err := bus.StreamCreated(ctx, "MEMBER_EVENTS")
	if err != nil {
		t.Fatal(err)
	}
	if !second.After(first) {
		t.Errorf("recreated stream: created %s, want after %s", second, first)
	}
}

func TestNATSBus_WatchFansOutNewEvents(t *testing.T) {
	bus, url := startNATS(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	before, _ := eventbus.NewEvent("member.student.enrolled.v1", "school-1", "member-service", map[string]string{"n": "before"})
	if err := bus.Publish(ctx, before); err != nil {
		t.Fatal(err)
	}

	// Two instances watching, as two gateway replicas would.
	second, err := eventbus.NewNATSBus(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	var mu sync.Mutex
	seen := map[string][]string{}
	for name, b := range map[string]*eventbus.NATSBus{"a": bus, "b": second} {
		if err := b.Watch(ctx, "MEMBER_EVENTS", "skool.member.student.>", func(_ context.Context, evt eventbus.Event) {
			mu.Lock()
			seen[name] = append(seen[name], evt.ID)
			mu.Unlock()
		}); err != nil {
			t.Fatalf("watch %s: %v", name, err)
		}
	}

	after, _ := eventbus.NewEvent("member.student.enrolled.v1", "school-1", "member-service", map[string]string{"n": "after"})
	other, _ := eventbus.NewEvent("member.staff.leave.approved.v1", "school-1", "member-service", map[string]string{})
	for _, evt := range []eventbus.Event{other, after} {
		if err := bus.Publish(ctx, evt); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		done := len(seen["a"]) >= 1 && len(seen["b"]) >= 1
		mu.Unlock()
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // let anything unexpected arrive

	mu.Lock()
	defer mu.Unlock()
	for _, name := range []string{"a", "b"} {
		if len(seen[name]) != 1 || seen[name][0] != after.ID {
			t.Errorf("watcher %s saw %v, want only the event published after it started (%s)", name, seen[name], after.ID)
		}
	}
}

func TestNATSBus_DropsRepublishedEvents(t *testing.T) {
	bus, _ := startNATS(t)
	ctx := context.Background()

	var mu sync.Mutex
	received := map[string]int{}
	subCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	if err := bus.Subscribe(subCtx, "MEMBER_EVENTS", "skool.member.>", "test-consumer", func(_ context.Context, evt eventbus.Event) error {
		mu.Lock()
		received[evt.ID]++
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	first, _ := eventbus.NewEvent("member.student.enrolled.v1", "school-1", "member-service", map[string]string{"student_id": "s1"})
	second, _ := eventbus.NewEvent("member.student.enrolled.v1", "school-1", "member-service", map[string]string{"student_id": "s2"})
	// The relay re-sending the same outbox row (e.g. after a failed commit) publishes it again.
	for i := range 3 {
		if err := bus.Publish(ctx, first); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}
	if err := bus.Publish(ctx, second); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		got := received[first.ID] + received[second.ID]
		mu.Unlock()
		if got >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // let any duplicate arrive

	mu.Lock()
	defer mu.Unlock()
	if received[first.ID] != 1 {
		t.Errorf("republished event delivered %d times, want 1", received[first.ID])
	}
	if received[second.ID] != 1 {
		t.Errorf("distinct event delivered %d times, want 1", received[second.ID])
	}
}

func TestNATSBus_FailureHandling(t *testing.T) {
	bus, url := startNATS(t)
	ctx := context.Background()

	var mu sync.Mutex
	calls := map[string]int{}
	subCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	if err := bus.Subscribe(subCtx, "MEMBER_EVENTS", "skool.member.>", "failure-test", func(_ context.Context, evt eventbus.Event) error {
		mu.Lock()
		calls[evt.Type]++
		n := calls[evt.Type]
		mu.Unlock()
		switch evt.Type {
		case "member.test.permanent.v1":
			return eventbus.Permanent(errors.New("payload can never be handled"))
		case "member.test.transient.v1":
			if n == 1 {
				return errors.New("database briefly unavailable")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A message that isn't an event at all, published straight to the subject.
	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Publish(ctx, "skool.member.garbage", []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"member.test.permanent.v1", "member.test.transient.v1"} {
		evt, _ := eventbus.NewEvent(typ, "school-1", "test", map[string]string{})
		if err := bus.Publish(ctx, evt); err != nil {
			t.Fatal(err)
		}
	}

	// The transient failure is retried after eventbus.RetryDelay(1) (one second).
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := calls["member.test.transient.v1"] >= 2
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond) // a wrongly redelivered permanent failure would show up by now

	mu.Lock()
	defer mu.Unlock()
	if calls["member.test.transient.v1"] != 2 {
		t.Errorf("transient failure handled %d times, want 2 (fail, then retried and succeeded)", calls["member.test.transient.v1"])
	}
	if calls["member.test.permanent.v1"] != 1 {
		t.Errorf("permanent failure handled %d times, want 1", calls["member.test.permanent.v1"])
	}

	stream, err := js.Stream(ctx, "MEMBER_EVENTS")
	if err != nil {
		t.Fatal(err)
	}
	consumer, err := stream.Consumer(ctx, "failure-test")
	if err != nil {
		t.Fatal(err)
	}
	info, err := consumer.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.NumAckPending != 0 || info.NumPending != 0 {
		t.Errorf("consumer still has %d unacknowledged and %d pending messages; the malformed and permanent ones should have been terminated",
			info.NumAckPending, info.NumPending)
	}
}

func TestRetryDelay(t *testing.T) {
	tests := []struct {
		failed uint64
		want   time.Duration
	}{
		{0, time.Second}, {1, time.Second}, {2, 2 * time.Second}, {3, 4 * time.Second},
		{6, 32 * time.Second}, {7, time.Minute}, {9, time.Minute}, {1000, time.Minute},
	}
	for _, tt := range tests {
		if got := eventbus.RetryDelay(tt.failed); got != tt.want {
			t.Errorf("RetryDelay(%d) = %v, want %v", tt.failed, got, tt.want)
		}
	}
}

func TestPermanent(t *testing.T) {
	cause := errors.New("bad payload")
	err := eventbus.Permanent(cause)
	if !errors.Is(err, eventbus.ErrPermanent) || !errors.Is(err, cause) {
		t.Errorf("Permanent(cause) = %v, want both ErrPermanent and the cause", err)
	}
	if eventbus.Permanent(nil) != nil {
		t.Error("Permanent(nil) should be nil")
	}
}
