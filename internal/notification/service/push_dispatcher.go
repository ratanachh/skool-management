package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/ratanachh/skool-management/internal/notification/domain"
	"github.com/ratanachh/skool-management/pkg/logger"
	"github.com/ratanachh/skool-management/pkg/memberclient"
	"go.uber.org/zap"
)

// Push send and sweep settings (ADR-002, architecture I2-2.7).
const (
	// DefaultPushWorkers is how many pushes are sent at once when WEBPUSH_WORKERS is not set.
	DefaultPushWorkers = 8
	// PushSendTimeout bounds one send to one endpoint, its single retry included.
	PushSendTimeout = 10 * time.Second
	// pushRetryDelay is the wait before the one retry of a 429, 5xx or unanswered send.
	pushRetryDelay = time.Second
	// pushDeliveryRetention is how long delivery records are kept: longer than the 7-day reminder window.
	pushDeliveryRetention = 8 * 24 * time.Hour
	// pushFailureLimit and pushFailureAge: a subscription failing this often with no success for this
	// long is deleted by the sweep.
	pushFailureLimit = 10
	pushFailureAge   = 30 * 24 * time.Hour
	// pushSweepInterval is how often the sweep runs.
	pushSweepInterval = 24 * time.Hour
)

// LinkedStudentsSource says which students a user is linked to (pkg/memberclient.Client).
type LinkedStudentsSource interface {
	GetAuthorizedStudents(ctx context.Context, schoolID string, userID string) (*memberclient.AuthorizedStudents, error)
}

// PushDispatcher sends push messages from a bounded pool and applies the push service's answer to the
// subscription: success is recorded, 404 and 410 delete the row, other failures count. It never logs
// an endpoint, a key or a payload.
type PushDispatcher struct {
	repo        domain.PushDeliveryRepository
	sender      domain.PushSender
	slots       chan struct{}
	sendTimeout time.Duration
	retryDelay  time.Duration
	now         func() time.Time
}

// NewPushDispatcher builds a dispatcher that sends at most workers pushes at once (DefaultPushWorkers
// when workers < 1). A nil sender means push is disabled: nothing is sent.
func NewPushDispatcher(repo domain.PushDeliveryRepository, sender domain.PushSender, workers int) *PushDispatcher {
	if workers < 1 {
		workers = DefaultPushWorkers
	}
	return &PushDispatcher{
		repo:        repo,
		sender:      sender,
		slots:       make(chan struct{}, workers),
		sendTimeout: PushSendTimeout,
		retryDelay:  pushRetryDelay,
		now:         time.Now,
	}
}

// SetTiming changes the per-send timeout and the retry wait (tests).
func (d *PushDispatcher) SetTiming(sendTimeout time.Duration, retryDelay time.Duration) {
	d.sendTimeout = sendTimeout
	d.retryDelay = retryDelay
}

// Enabled reports whether the dispatcher has a sender.
func (d *PushDispatcher) Enabled() bool {
	return d != nil && d.sender != nil
}

// pushJob is one message for one subscription.
type pushJob struct {
	sub   domain.PushSubscription
	msg   domain.PushMessage
	event domain.NotificationEvent
}

// sendAll sends every job, at most cap(slots) at once across all callers, and returns when all are
// done, so the event that caused them is acknowledged only after its sends finished (back-pressure).
func (d *PushDispatcher) sendAll(ctx context.Context, jobs []pushJob) {
	var wg sync.WaitGroup
	for _, job := range jobs {
		select {
		case d.slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Go(func() {
			defer func() { <-d.slots }()
			d.sendOne(ctx, job)
		})
	}
	wg.Wait()
}

// sendOne sends one job within sendTimeout, retrying once after retryDelay on a 429, a 5xx or no
// answer, and records the outcome on the subscription.
func (d *PushDispatcher) sendOne(ctx context.Context, job pushJob) {
	sendCtx, cancel := context.WithTimeout(ctx, d.sendTimeout)
	defer cancel()

	status, err := d.sender.Send(sendCtx, job.sub, job.msg)
	if retryable(status, err) {
		timer := time.NewTimer(d.retryDelay)
		select {
		case <-timer.C:
			status, err = d.sender.Send(sendCtx, job.sub, job.msg)
		case <-sendCtx.Done():
			timer.Stop()
		}
	}
	d.record(ctx, job, status, err)
}

func retryable(status int, err error) bool {
	return err != nil || status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

// record applies a send outcome to the subscription row.
func (d *PushDispatcher) record(ctx context.Context, job pushJob, status int, sendErr error) {
	fields := []zap.Field{
		zap.String("school_id", job.sub.SchoolID),
		zap.String("subscription_id", job.sub.ID),
		zap.String("event", string(job.event)),
		zap.Int("status", status),
	}
	var err error
	switch {
	case sendErr == nil && status >= 200 && status < 300:
		err = d.repo.MarkPushSuccess(ctx, job.sub.SchoolID, job.sub.ID)
	case sendErr == nil && (status == http.StatusNotFound || status == http.StatusGone):
		logger.Info("Push subscription is gone; deleting it", fields...)
		err = d.repo.DeletePushSubscriptionByID(ctx, job.sub.SchoolID, job.sub.ID)
	case sendErr == nil && status == http.StatusRequestEntityTooLarge:
		logger.Error("Push service refused the payload as too large", fields...)
	default:
		if sendErr != nil {
			fields = append(fields, zap.Error(sendErr))
		}
		logger.Warn("Push send failed", fields...)
		err = d.repo.MarkPushFailure(ctx, job.sub.SchoolID, job.sub.ID)
	}
	if err != nil {
		logger.Error("Failed to record push outcome", append(fields, zap.Error(err))...)
	}
}

// RunSweep runs Sweep now and then every day until ctx ends.
func (d *PushDispatcher) RunSweep(ctx context.Context, links LinkedStudentsSource) {
	ticker := time.NewTicker(pushSweepInterval)
	defer ticker.Stop()
	for {
		if err := d.Sweep(ctx, links); err != nil && ctx.Err() == nil {
			logger.Error("Push sweep failed", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Sweep does the daily clean-up, one school at a time: delivery records older than 8 days, rows that
// kept failing for 30 days, and (C-17, F-15) every row of a user who is no longer linked to any
// student of that school. A user whose link member-service cannot confirm or deny keeps their rows.
func (d *PushDispatcher) Sweep(ctx context.Context, links LinkedStudentsSource) error {
	schools, err := d.repo.ListPushSchools(ctx)
	if err != nil {
		return fmt.Errorf("push sweep: %w", err)
	}
	now := d.now()
	var errs []error
	for _, schoolID := range schools {
		if _, err := d.repo.PruneDeliveries(ctx, schoolID, now.Add(-pushDeliveryRetention)); err != nil {
			errs = append(errs, err)
		}
		if _, err := d.repo.DeleteFailingSubscriptions(ctx, schoolID, pushFailureLimit, now.Add(-pushFailureAge)); err != nil {
			errs = append(errs, err)
		}
		if links != nil {
			if err := d.sweepUnlinked(ctx, links, schoolID); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// sweepUnlinked deletes the subscriptions of users of schoolID with no student link left.
func (d *PushDispatcher) sweepUnlinked(ctx context.Context, links LinkedStudentsSource, schoolID string) error {
	users, err := d.repo.ListSubscribedUsers(ctx, schoolID)
	if err != nil {
		return err
	}
	for _, userID := range users {
		authorized, err := links.GetAuthorizedStudents(ctx, schoolID, userID)
		switch {
		case errors.Is(err, memberclient.ErrAccessDenied), err == nil && (authorized == nil || len(authorized.StudentIDs) == 0):
			deleted, delErr := d.repo.DeleteUserPushSubscriptions(ctx, schoolID, userID)
			if delErr != nil {
				return delErr
			}
			logger.Info("Deleted push subscriptions of a user with no student link",
				zap.String("school_id", schoolID), zap.String("user_id", userID), zap.Int64("deleted", deleted))
		case err != nil:
			// Not a definite answer: keep the rows and try again on the next sweep.
			logger.Warn("Push sweep could not check a user's links", zap.String("school_id", schoolID), zap.Error(err))
		}
	}
	return nil
}
