package agent

import (
	"context"
	"errors"

	"golang.org/x/sync/errgroup"
)

// together runs the parts of an agent until the first of them stops, then stops the others: an agent left
// running without one part (its first watches did not sync, say) would hold its lease and do nothing. The process
// ends instead, and its Deployment or DaemonSet starts it anew.
type together struct {
	eg   *errgroup.Group
	ctx  context.Context
	stop context.CancelFunc
}

// newTogether returns the group and the context its parts run in.
func newTogether(ctx context.Context) (*together, context.Context) {
	eg, ctx := errgroup.WithContext(ctx)
	ctx, stop := context.WithCancel(ctx)
	return &together{eg: eg, ctx: ctx, stop: stop}, ctx
}

func (t *together) Go(part func() error) {
	t.eg.Go(func() error {
		defer t.stop()
		if err := part(); err != nil {
			return err
		}
		if t.ctx.Err() == nil {
			return errors.New("a manager stopped while the agent was to run")
		}
		return nil
	})
}

// Wait returns why the first part stopped, once all have.
func (t *together) Wait() error {
	defer t.stop()
	return t.eg.Wait()
}

// startTogether runs starts together.
func startTogether(ctx context.Context, starts ...func(context.Context) error) error {
	parts, ctx := newTogether(ctx)
	for _, start := range starts {
		parts.Go(func() error { return start(ctx) })
	}
	return parts.Wait()
}
