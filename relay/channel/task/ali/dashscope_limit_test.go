package ali

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDashScopeQueryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &queryBudget{slots: make(chan struct{}, 4)}
		start := time.Now()
		for i := 0; i < 4; i++ {
			require.NoError(t, b.acquire(t.Context(), i%2 == 0))
		}
		require.Equal(t, 750*time.Millisecond, time.Since(start))
		// An interactive reader falls back immediately. A poller waits for a slot.
		require.ErrorIs(t, b.acquire(t.Context(), true), ErrQueryBusy)
		ready := make(chan error, 1)
		go func() { ready <- b.acquire(t.Context(), false) }()
		synctest.Wait()
		require.Empty(t, ready)
		b.release()
		require.NoError(t, <-ready)
		require.Equal(t, time.Second, time.Since(start))
		for range 4 {
			b.release()
		}
		b.pause("25")
		time.Sleep(24 * time.Second)
		require.ErrorIs(t, b.acquire(t.Context(), true), ErrQueryBusy)
		time.Sleep(time.Second)
		require.NoError(t, b.acquire(t.Context(), true))
		b.release()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		require.ErrorIs(t, b.acquire(ctx, false), context.Canceled)
	})
}
