package grpcshutdown_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/psviderski/uncloud/internal/grpcshutdown"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestStreamCanceller_EndsOpenStreams(t *testing.T) {
	t.Parallel()

	streams := grpcshutdown.NewStreamCanceller()
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.StreamInterceptor(streams.Interceptor))
	// The health Watch stream stays open until its context is done.
	healthpb.RegisterHealthServer(server, health.NewServer())
	go server.Serve(listener) //nolint:errcheck
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient(
		"passthrough:///machine",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := healthpb.NewHealthClient(conn).Watch(ctx, &healthpb.HealthCheckRequest{})
	require.NoError(t, err)
	_, err = stream.Recv()
	require.NoError(t, err)

	stopped := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(stopped)
	}()
	isStopped := func() bool {
		select {
		case <-stopped:
			return true
		default:
			return false
		}
	}
	assert.Never(t, isStopped, 200*time.Millisecond, 10*time.Millisecond,
		"graceful stop should wait for the open stream")

	streams.Cancel()

	_, err = stream.Recv()
	require.Equal(t, codes.Unavailable, status.Code(err))
	require.ErrorContains(t, err, "machine is shutting down")
	assert.Eventually(t, isStopped, 5*time.Second, 10*time.Millisecond,
		"graceful stop should return after the open stream ends")
}
