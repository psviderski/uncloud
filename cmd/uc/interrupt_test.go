package main

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNotifyInterrupt(t *testing.T) {
	t.Run("signal cancels context with interrupted cause", func(t *testing.T) {
		ctx, stop := notifyInterrupt(context.Background())
		defer stop()

		require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))

		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("context not cancelled after SIGINT")
		}

		interrupted, ok := errors.AsType[*interruptedError](context.Cause(ctx))
		require.True(t, ok, "cause: %v", context.Cause(ctx))
		assert.Equal(t, syscall.SIGINT, interrupted.signal)
		assert.Equal(t, 130, interrupted.exitCode())
	})

	t.Run("stop cancels context without interrupted cause", func(t *testing.T) {
		ctx, stop := notifyInterrupt(context.Background())
		stop()

		<-ctx.Done()
		_, ok := errors.AsType[*interruptedError](context.Cause(ctx))
		assert.False(t, ok)
		assert.ErrorIs(t, context.Cause(ctx), context.Canceled)
	})
}
