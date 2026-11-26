package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// interruptedError is the cause of the command context cancellation when uc receives a termination signal.
type interruptedError struct {
	signal syscall.Signal
}

func (e *interruptedError) Error() string {
	return e.signal.String() + " signal received"
}

// exitCode returns the conventional exit code for a process terminated by the signal.
func (e *interruptedError) exitCode() int {
	return 128 + int(e.signal)
}

// notifyInterrupt returns a context that is cancelled with *interruptedError on the first SIGINT or SIGTERM.
// The handler is removed after the first signal so the next one terminates the process with the default
// behaviour, e.g. when a command hangs while cleaning up. The returned stop function removes the handler
// and cancels the context without an interrupt cause.
func notifyInterrupt(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case sig := <-sigCh:
			signal.Stop(sigCh)
			cancel(&interruptedError{signal: sig.(syscall.Signal)})
		case <-ctx.Done():
		}
	}()

	return ctx, func() {
		signal.Stop(sigCh)
		cancel(nil)
	}
}
