package observability

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOutboxKeepsTheLatestAndRetriesInOrder(t *testing.T) {
	box := outbox{backoff: minSendBackoff}
	for i := range maxPending + 1 {
		require.Equal(t, i == maxPending, box.push(Batch{Epoch: string(rune('a' + i))}))
	}
	var sent []string
	var answer error
	send := func(_ context.Context, batch Batch) (time.Duration, error) {
		sent = append(sent, batch.Epoch)
		return 0, answer
	}
	now := time.Now()

	answer = errors.New("the Server is away")
	require.ErrorIs(t, box.trySend(t.Context(), now, send), answer)
	require.Equal(t, 2*minSendBackoff, box.backoff)
	require.NoError(t, box.trySend(t.Context(), now, send), "not due yet")
	require.Equal(t, []string{"b"}, sent)

	answer = ErrBatchRejected
	require.ErrorIs(t, box.trySend(t.Context(), now.Add(time.Minute), send), answer)
	answer = nil
	require.NoError(t, box.trySend(t.Context(), now.Add(time.Minute), send))
	require.Equal(t, []string{"b", "b", "c"}, sent)
	require.Equal(t, minSendBackoff, box.backoff)
	require.Len(t, box.pending, maxPending-2)
}
