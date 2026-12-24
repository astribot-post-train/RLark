package observability

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"time"
)

const (
	maxPending     = 6
	minSendBackoff = 2 * time.Second
	maxSendBackoff = 30 * time.Second
)

// outbox keeps the last maxPending unsent batches, the oldest first, and when
// that one may be tried again.
type outbox struct {
	pending []Batch
	retryAt time.Time
	backoff time.Duration
}

// push adds a batch and reports whether the oldest was dropped to make room.
func (o *outbox) push(batch Batch) (dropped bool) {
	if dropped = len(o.pending) == maxPending; dropped {
		o.pending = slices.Delete(o.pending, 0, 1)
	}
	o.pending = append(o.pending, batch)
	return dropped
}

// trySend sends the oldest batch when it is due. A batch the Server rejects for
// good goes; after any other error it stays, and the next try backs off.
func (o *outbox) trySend(ctx context.Context, now time.Time, send func(context.Context, Batch) (time.Duration, error)) error {
	if len(o.pending) == 0 || now.Before(o.retryAt) {
		return nil
	}
	retryAfter, err := send(ctx, o.pending[0])
	if err != nil && !errors.Is(err, ErrBatchRejected) {
		o.retryAt = time.Now().Add(max(o.backoff, retryAfter) + rand.N(500*time.Millisecond))
		o.backoff = min(o.backoff*2, maxSendBackoff)
		return err
	}
	o.backoff = minSendBackoff
	o.pending = slices.Delete(o.pending, 0, 1)
	return err
}
