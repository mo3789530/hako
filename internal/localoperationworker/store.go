package localoperationworker

import (
	"context"
	"time"

	"github.com/mo3789530/hako/internal/store/outbox"
	"github.com/mo3789530/hako/internal/store/transaction"
)

// StoreAdapter binds a worker to the outbox for a single local Resource Plane.
type StoreAdapter struct {
	Pool    transaction.Beginner
	Policy  transaction.Policy
	PlaneID string
}

func (s StoreAdapter) ClaimWorkspaceOperations(ctx context.Context, limit int, lease time.Duration, now time.Time) ([]outbox.Event, error) {
	return outbox.ClaimLocalWorkspaceOperations(ctx, s.Pool, s.Policy, limit, lease, now, s.PlaneID)
}

func (s StoreAdapter) MarkPublished(ctx context.Context, event outbox.Event, now time.Time) error {
	return outbox.MarkPublished(ctx, s.Pool, s.Policy, event, now)
}

func (s StoreAdapter) ReleaseAfterFailure(ctx context.Context, event outbox.Event, retryAt time.Time) error {
	return outbox.ReleaseAfterFailure(ctx, s.Pool, s.Policy, event, retryAt)
}
