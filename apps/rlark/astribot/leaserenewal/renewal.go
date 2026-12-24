// Package leaserenewal keeps a claimed Lease for as long as its holder works.
package leaserenewal

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Renewal keeps a Lease its holder has claimed, and says when the holder may no longer write: another may take
// the Lease once Duration has passed since the last renewal that is known to have succeeded.
type Renewal struct {
	Duration   time.Duration
	RetryDelay time.Duration
	Renew      func(context.Context) error
	// Lost says whether an error of Renew shows the Lease is no longer the holder's; any other is asked again.
	Lost func(error) bool
	// Stopped is why the holder's work ends once the Lease is lost or has lapsed.
	Stopped error
}

// Start keeps the Lease in the background. The holder works under the returned context, which is cancelled when it may
// no longer write; stop ends the renewal, waits for it and may be called again.
func (l Renewal) Start(ctx context.Context, claimed time.Time) (work context.Context, stop func()) {
	work, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := l.Keep(work, claimed); err != nil {
			cancel(fmt.Errorf("%w: %w", l.Stopped, err))
		}
	}()
	return work, func() {
		cancel(context.Canceled)
		<-done
	}
}

// Keep renews every fifth of Duration from claimed on. It returns nil once ctx is done and an error once the Lease is
// lost or has lapsed.
func (l Renewal) Keep(ctx context.Context, claimed time.Time) error {
	period, expires := l.Duration/5, claimed.Add(l.Duration)
	timer := time.NewTimer(time.Until(claimed.Add(period)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		started := time.Now()
		if !started.Before(expires) {
			return errors.New("the lease expired")
		}
		call, cancel := context.WithTimeout(ctx, min(10*time.Second, time.Until(expires)))
		err := l.Renew(call)
		cancel()
		if err == nil {
			expires = started.Add(l.Duration)
			timer.Reset(time.Until(started.Add(period)))
			continue
		}
		remaining := time.Until(expires)
		if remaining <= 0 || l.Lost(err) {
			return err
		}
		timer.Reset(min(l.RetryDelay, remaining))
	}
}
