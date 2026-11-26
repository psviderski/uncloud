package tui

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"charm.land/huh/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestConfirmForm(in io.Reader, confirmed *bool) *huh.Form {
	return huh.NewForm(
		huh.NewGroup(
			huh.NewConfirm().Title("Continue?").Value(confirmed),
		),
	).WithAccessible(true).
		WithInput(in).
		WithOutput(io.Discard)
}

func TestRunAccessibleForm(t *testing.T) {
	t.Run("returns when form is submitted", func(t *testing.T) {
		var confirmed bool
		form := newTestConfirmForm(strings.NewReader("y\n"), &confirmed)

		require.NoError(t, runAccessibleForm(context.Background(), form))
		assert.True(t, confirmed)
	})

	t.Run("returns when context is cancelled while waiting for input", func(t *testing.T) {
		// The pipe is never written to so the form blocks waiting for input.
		r, w := io.Pipe()
		t.Cleanup(func() { w.Close() })

		var confirmed bool
		form := newTestConfirmForm(r, &confirmed)

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			errCh <- runAccessibleForm(ctx, form)
		}()
		cancel()

		select {
		case err := <-errCh:
			assert.ErrorIs(t, err, context.Canceled)
		case <-time.After(5 * time.Second):
			t.Fatal("runAccessibleForm didn't return after context cancellation")
		}
	})
}
