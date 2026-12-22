package agent

import (
	"context"
	"errors"
	"time"
)

// awaitLocalRead repeats read until it succeeds or ctx ends. After a host reboot the local apiserver starts after
// this Pod: exiting instead of waiting costs a restart and a longer tunnel gap.
func awaitLocalRead(ctx context.Context, read func(context.Context) error) error {
	for {
		err := read(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-time.After(time.Second):
		}
	}
}
