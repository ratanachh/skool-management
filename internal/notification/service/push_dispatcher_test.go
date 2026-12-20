package service_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/internal/notification/service"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"github.com/ratanachh/skool-management/pkg/rbac"
)

// memoryDeliveryRepo is an in-memory domain.PushDeliveryRepository with the claim semantics of the
// Postgres one.
type memoryDeliveryRepo struct {
	mu         sync.Mutex
	subs       map[string]domain.PushSubscription // by ID
	deliveries map[string]time.Time               // school|key -> sent_at
	overrides  map[string]bool                    // school|user|event
	successes  map[string]int
	now        func() time.Time
}

func newMemoryDeliveryRepo(subs ...domain.PushSubscription) *memoryDeliveryRepo {
	r := &memoryDeliveryRepo{
		subs: map[string]domain.PushSubscription{}, deliveries: map[string]time.Time{},
		overrides: map[string]bool{}, successes: map[string]int{}, now: time.Now,
	}
	for _, sub := range subs {
		r.subs[sub.ID] = sub
	}
	return r
}

func (r *memoryDeliveryRepo) ListSubscriptionsForUsers(_ context.Context, schoolID string, userIDs []string) ([]domain.PushSubscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.PushSubscription
	for _, sub := range r.subs {
		if sub.SchoolID == schoolID && slices.Contains(userIDs, sub.UserID) {
			out = append(out, sub)
		}
	}
	slices.SortFunc(out, func(a, b domain.PushSubscription) int { return compareStrings(a.ID, b.ID) })
	return out, nil
}

func (r *memoryDeliveryRepo) ListSubscriptionsForRoles(_ context.Context, schoolID string, roles []rbac.Role) ([]domain.PushSubscription, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.PushSubscription
	for _, sub := range r.subs {
		if sub.SchoolID == schoolID && slices.Contains(roles, sub.Role) {
			out = append(out, sub)
		}
	}
	slices.SortFunc(out, func(a, b domain.PushSubscription) int { return compareStrings(a.ID, b.ID) })
	return out, nil
}

func compareStrings(a string, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func (r *memoryDeliveryRepo) PreferenceOverrides(_ context.Context, schoolID string, event domain.NotificationEvent, userIDs []string) (map[string]bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]bool{}
	for _, userID := range userIDs {
		if enabled, ok := r.overrides[schoolID+"|"+userID+"|"+string(event)]; ok {
			out[userID] = enabled
		}
	}
	return out, nil
}

func (r *memoryDeliveryRepo) ClaimDelivery(_ context.Context, schoolID string, dedupKey string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.deliveries[schoolID+"|"+dedupKey]; ok {
		return false, nil
	}
	r.deliveries[schoolID+"|"+dedupKey] = r.now()
	return true, nil
}

func (r *memoryDeliveryRepo) ClaimRepeatingDelivery(_ context.Context, schoolID string, dedupKey string, interval time.Duration) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sentAt, ok := r.deliveries[schoolID+"|"+dedupKey]; ok && !sentAt.Before(r.now().Add(-interval)) {
		return false, nil
	}
	r.deliveries[schoolID+"|"+dedupKey] = r.now()
	return true, nil
}

func (r *memoryDeliveryRepo) MarkPushSuccess(_ context.Context, schoolID string, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sub, ok := r.subs[id]; ok && sub.SchoolID == schoolID {
		sub.FailureCount = 0
		r.subs[id] = sub
		r.successes[id]++
	}
	return nil
}

func (r *memoryDeliveryRepo) MarkPushFailure(_ context.Context, schoolID string, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sub, ok := r.subs[id]; ok && sub.SchoolID == schoolID {
		sub.FailureCount++
		r.subs[id] = sub
	}
	return nil
}

func (r *memoryDeliveryRepo) DeletePushSubscriptionByID(_ context.Context, schoolID string, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sub, ok := r.subs[id]; ok && sub.SchoolID == schoolID {
		delete(r.subs, id)
	}
	return nil
}

func (r *memoryDeliveryRepo) ListPushSchools(context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var schools []string
	for _, sub := range r.subs {
		if !slices.Contains(schools, sub.SchoolID) {
			schools = append(schools, sub.SchoolID)
		}
	}
	slices.Sort(schools)
	return schools, nil
}

func (r *memoryDeliveryRepo) ListSubscribedUsers(_ context.Context, schoolID string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var users []string
	for _, sub := range r.subs {
		if sub.SchoolID == schoolID && !slices.Contains(users, sub.UserID) {
			users = append(users, sub.UserID)
		}
	}
	slices.Sort(users)
	return users, nil
}

func (r *memoryDeliveryRepo) DeleteUserPushSubscriptions(_ context.Context, schoolID string, userID string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var n int64
	for id, sub := range r.subs {
		if sub.SchoolID == schoolID && sub.UserID == userID {
			delete(r.subs, id)
			n++
		}
	}
	return n, nil
}

func (r *memoryDeliveryRepo) PruneDeliveries(context.Context, string, time.Time) (int64, error) {
	return 0, nil
}

func (r *memoryDeliveryRepo) DeleteFailingSubscriptions(context.Context, string, int, time.Time) (int64, error) {
	return 0, nil
}

func (r *memoryDeliveryRepo) has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.subs[id]
	return ok
}

func (r *memoryDeliveryRepo) sub(id string) domain.PushSubscription {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.subs[id]
}

// sentPush is one call a recordingSender received.
type sentPush struct {
	sub domain.PushSubscription
	msg domain.PushMessage
}

// recordingSender records every send and answers with the status set for the subscription (201 by
// default). With hold set, each send waits until released, to observe the pool's bound.
type recordingSender struct {
	mu       sync.Mutex
	sent     []sentPush
	statuses map[string][]int // subscription ID -> answers in order, the last one repeating
	errs     map[string]error
	hold     chan struct{}
	inFlight atomic.Int32
	maxSeen  atomic.Int32
}

func newRecordingSender() *recordingSender {
	return &recordingSender{statuses: map[string][]int{}, errs: map[string]error{}}
}

func (s *recordingSender) Send(ctx context.Context, sub domain.PushSubscription, msg domain.PushMessage) (int, error) {
	n := s.inFlight.Add(1)
	defer s.inFlight.Add(-1)
	for {
		seen := s.maxSeen.Load()
		if n <= seen || s.maxSeen.CompareAndSwap(seen, n) {
			break
		}
	}
	if s.hold != nil {
		select {
		case <-s.hold:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, sentPush{sub: sub, msg: msg})
	if err := s.errs[sub.ID]; err != nil {
		return 0, err
	}
	answers := s.statuses[sub.ID]
	if len(answers) == 0 {
		return http.StatusCreated, nil
	}
	status := answers[0]
	if len(answers) > 1 {
		s.statuses[sub.ID] = answers[1:]
	}
	return status, nil
}

func (s *recordingSender) all() []sentPush {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

func pushSub(id string, school string, user string, role string) domain.PushSubscription {
	return domain.PushSubscription{ID: id, SchoolID: school, UserID: user, Endpoint: "https://fcm.googleapis.com/fcm/send/" + id, Locale: "en", Role: rbac.Role(role)}
}

// A 2xx records a success, 404 and 410 delete the row, a 429/5xx is retried once then counted, and a
// send with no answer is retried once then counted.
func TestPushDispatcher_AppliesThePushServiceAnswer(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		answers     []int
		err         error
		wantSends   int
		wantDeleted bool
		wantFails   int
		wantSuccess int
	}{
		{"created", []int{201}, nil, 1, false, 0, 1},
		{"accepted", []int{202}, nil, 1, false, 0, 1},
		{"not found deletes", []int{404}, nil, 1, true, 0, 0},
		{"gone deletes", []int{410}, nil, 1, true, 0, 0},
		{"too large is only logged", []int{413}, nil, 1, false, 0, 0},
		{"bad request counts", []int{400}, nil, 1, false, 1, 0},
		{"rate limited then ok", []int{429, 201}, nil, 2, false, 0, 1},
		{"server error twice counts once", []int{503, 500}, nil, 2, false, 1, 0},
		{"no answer is retried then counted", nil, errors.New("connection reset"), 2, false, 1, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := newMemoryDeliveryRepo(pushSub("ps-1", "school-a", "u-1", "PARENT"))
			sender := newRecordingSender()
			sender.statuses["ps-1"] = tt.answers
			if tt.err != nil {
				sender.errs["ps-1"] = tt.err
			}
			d := service.NewPushDispatcher(repo, sender, 2)
			d.SetTiming(time.Second, time.Millisecond)
			service.SendForTest(context.Background(), d, []domain.PushSubscription{repo.sub("ps-1")})

			if got := len(sender.all()); got != tt.wantSends {
				t.Errorf("sends = %d, want %d", got, tt.wantSends)
			}
			if deleted := !repo.has("ps-1"); deleted != tt.wantDeleted {
				t.Errorf("deleted = %v, want %v", deleted, tt.wantDeleted)
			}
			if !tt.wantDeleted && repo.sub("ps-1").FailureCount != tt.wantFails {
				t.Errorf("failure_count = %d, want %d", repo.sub("ps-1").FailureCount, tt.wantFails)
			}
			if repo.successes["ps-1"] != tt.wantSuccess {
				t.Errorf("successes = %d, want %d", repo.successes["ps-1"], tt.wantSuccess)
			}
		})
	}
}

// No more than the configured number of sends run at once, and the call returns only when all
// sends are done.
func TestPushDispatcher_BoundsConcurrentSends(t *testing.T) {
	t.Parallel()
	var subs []domain.PushSubscription
	for i := range 20 {
		subs = append(subs, pushSub("ps-"+string(rune('a'+i)), "school-a", "u-1", "PARENT"))
	}
	repo := newMemoryDeliveryRepo(subs...)
	sender := newRecordingSender()
	sender.hold = make(chan struct{})
	d := service.NewPushDispatcher(repo, sender, 3)

	done := make(chan struct{})
	go func() {
		service.SendForTest(context.Background(), d, subs)
		close(done)
	}()
	deadline := time.After(5 * time.Second)
	for released := 0; released < len(subs); {
		select {
		case sender.hold <- struct{}{}:
			released++
		case <-deadline:
			t.Fatal("sends did not finish")
		}
	}
	<-done
	if got := sender.maxSeen.Load(); got > 3 || got < 1 {
		t.Errorf("at most %d sends ran at once, want 1..3", got)
	}
	if len(sender.all()) != len(subs) {
		t.Errorf("sent %d, want %d", len(sender.all()), len(subs))
	}
}

// A send that hangs is cut off by the per-send timeout and counted as a failure.
func TestPushDispatcher_TimesOutASlowEndpoint(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(pushSub("ps-1", "school-a", "u-1", "PARENT"))
	sender := newRecordingSender()
	sender.hold = make(chan struct{}) // never released
	d := service.NewPushDispatcher(repo, sender, 1)
	d.SetTiming(50*time.Millisecond, time.Millisecond)

	start := time.Now()
	service.SendForTest(context.Background(), d, []domain.PushSubscription{repo.sub("ps-1")})
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("send took %v, want it cut at the timeout", elapsed)
	}
	if repo.sub("ps-1").FailureCount != 1 {
		t.Errorf("failure_count = %d, want 1", repo.sub("ps-1").FailureCount)
	}
}

// linkAnswers answers GetAuthorizedStudents per user.
type linkAnswers map[string]any // *memberclient.AuthorizedStudents or error

func (l linkAnswers) GetAuthorizedStudents(_ context.Context, _ string, userID string) (*memberclient.AuthorizedStudents, error) {
	switch v := l[userID].(type) {
	case error:
		return nil, v
	case *memberclient.AuthorizedStudents:
		return v, nil
	}
	return nil, memberclient.ErrAccessDenied
}

// The sweep deletes the rows of users no longer linked to any student of the school (C-17) and keeps
// those it cannot check.
func TestPushDispatcher_SweepDeletesUnlinkedUsers(t *testing.T) {
	t.Parallel()
	repo := newMemoryDeliveryRepo(
		pushSub("ps-linked", "school-a", "u-linked", "PARENT"),
		pushSub("ps-unlinked", "school-a", "u-unlinked", "PARENT"),
		pushSub("ps-nochildren", "school-a", "u-nochildren", "PARENT"),
		pushSub("ps-unknown", "school-a", "u-unknown", "PARENT"),
	)
	d := service.NewPushDispatcher(repo, newRecordingSender(), 1)
	err := d.Sweep(context.Background(), linkAnswers{
		"u-linked":     &memberclient.AuthorizedStudents{Role: "PARENT", StudentIDs: []string{"st-1"}},
		"u-unlinked":   memberclient.ErrAccessDenied,
		"u-nochildren": &memberclient.AuthorizedStudents{Role: "PARENT"},
		"u-unknown":    memberclient.ErrUnavailable,
	})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	for id, want := range map[string]bool{"ps-linked": true, "ps-unlinked": false, "ps-nochildren": false, "ps-unknown": true} {
		if repo.has(id) != want {
			t.Errorf("%s kept = %v, want %v", id, repo.has(id), want)
		}
	}
}
