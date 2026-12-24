package leaserenewal

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestALeaseThatCannotBeRenewedStopsItsHolderWhenItLapses(t *testing.T) {
	outage := errors.New("the API is away")
	attempts := 0
	renewal := Renewal{
		Duration: 100 * time.Millisecond, RetryDelay: 10 * time.Millisecond,
		Renew: func(context.Context) error { attempts++; return outage }, Lost: func(error) bool { return false },
	}
	claimed := time.Now()
	if err := renewal.Keep(t.Context(), claimed); err == nil || attempts < 2 || time.Since(claimed) < renewal.Duration {
		t.Fatalf("%v after %d renewals and %s", err, attempts, time.Since(claimed))
	}
}
