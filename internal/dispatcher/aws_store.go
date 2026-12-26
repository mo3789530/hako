package dispatcher

import (
	"context"
	"time"

	"github.com/mo3789530/hako/internal/store/outbox"
	"github.com/mo3789530/hako/internal/store/transaction"
)

// StoreAdapter binds the generic dispatcher contract to the transactional
// Outbox repository and the application's OCC retry policy.
type StoreAdapter struct {
	Pool   transaction.Beginner
	Policy transaction.Policy
}

func (s StoreAdapter) ReadPendingMetrics(ctx context.Context, now time.Time) (outbox.PendingMetrics, error) {
	return outbox.ReadPendingMetrics(ctx, s.Pool, s.Policy, now)
}

func (s StoreAdapter) Claim(ctx context.Context, limit int, lease time.Duration, now time.Time) ([]outbox.Event, error) {
	return outbox.ClaimAWS(ctx, s.Pool, s.Policy, limit, lease, now)
}

func (s StoreAdapter) MarkPublished(ctx context.Context, event outbox.Event, now time.Time) error {
	return outbox.MarkPublished(ctx, s.Pool, s.Policy, event, now)
}

func (s StoreAdapter) ReleaseAfterFailure(ctx context.Context, event outbox.Event, retryAt time.Time) error {
	return outbox.ReleaseAfterFailure(ctx, s.Pool, s.Policy, event, retryAt)
}
