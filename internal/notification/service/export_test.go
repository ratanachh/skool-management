package service

import (
	"context"

	"github.com/ratanachh/skool-management/internal/notification/domain"
)

// SendForTest sends a fixed payload to each subscription through the dispatcher's pool.
func SendForTest(ctx context.Context, d *PushDispatcher, subs []domain.PushSubscription) {
	jobs := make([]pushJob, 0, len(subs))
	for _, sub := range subs {
		jobs = append(jobs, pushJob{sub: sub, msg: domain.PushMessage{Payload: []byte(`{}`)}, event: domain.EventAttendanceAbsent})
	}
	d.sendAll(ctx, jobs)
}
