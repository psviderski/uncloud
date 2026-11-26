// Package grpcshutdown ends open gRPC server streams on shutdown so they don't block a graceful stop of the server.
package grpcshutdown

import (
	"context"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// StreamCanceller ends open server streams when cancelled.
type StreamCanceller struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func NewStreamCanceller() *StreamCanceller {
	ctx, cancel := context.WithCancel(context.Background())
	return &StreamCanceller{ctx: ctx, cancel: cancel}
}

// Cancel ends all open streams and any started later.
func (c *StreamCanceller) Cancel() {
	c.cancel()
}

// Interceptor ends the stream with codes.Unavailable if the canceller is cancelled while the stream is open.
func (c *StreamCanceller) Interceptor(
	srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler,
) error {
	ctx, cancel := context.WithCancel(ss.Context())
	defer cancel()
	stop := context.AfterFunc(c.ctx, func() {
		slog.Debug("Cancelling open gRPC stream on shutdown.", "method", info.FullMethod)
		cancel()
	})

	err := handler(srv, &cancellableServerStream{ServerStream: ss, ctx: ctx})
	if !stop() {
		// A missing log for a cancelled stream means its handler ignores the context and blocks the shutdown.
		slog.Debug("Cancelled gRPC stream ended.", "method", info.FullMethod, "err", err)
		// Report the shutdown instead of the error the handler returned for its cancelled context.
		return status.Error(codes.Unavailable, "machine is shutting down")
	}
	return err
}

// cancellableServerStream is a server stream with a context that can be cancelled before the client ends the stream.
type cancellableServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *cancellableServerStream) Context() context.Context {
	return s.ctx
}
