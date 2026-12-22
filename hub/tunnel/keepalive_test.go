package tunnel

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/psviderski/uncloud/api/pb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// The tests run with fake time because gRPC clients can't ping more often than every 10 seconds.

func TestKeepalive_IdleTunnelStaysOpen(t *testing.T) {
	t.Parallel()

	for _, interval := range []time.Duration{minKeepaliveInterval, 30 * time.Second, 2 * time.Minute} {
		t.Run(interval.String(), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				tun := openTunnel(t, interval)
				assert.Equal(t, interval, tun.machine.keepaliveInterval)

				time.Sleep(time.Hour)
				synctest.Wait()
				assert.NoError(t, tun.machine.Err())
				assert.NoError(t, tun.hub.Err())
			})
		})
	}
}

func TestKeepalive_DeadTunnelEnds(t *testing.T) {
	t.Parallel()

	for _, interval := range []time.Duration{30 * time.Second, 2 * time.Minute} {
		// The time that the ends take to notice depends on how long before the last ping was.
		for _, idle := range []time.Duration{time.Second, interval / 2, interval - time.Second, interval + time.Second} {
			t.Run(fmt.Sprintf("%s after %s", interval, idle), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					tun := openTunnel(t, interval)
					time.Sleep(idle)
					tun.dropTraffic()
					dropped := time.Now()

					<-tun.hub.Done()
					assert.LessOrEqual(t, time.Since(dropped), interval+KeepaliveTimeout)
					assert.ErrorIs(t, tun.hub.Err(), net.ErrClosed)

					// The machine never learns that Hub ended the tunnel, so it has to notice on its own.
					<-tun.machine.Done()
					assert.LessOrEqual(t, time.Since(dropped), interval+interval/2+KeepaliveTimeout)
					assert.Error(t, tun.machine.Err())
				})
			})
		}
	}
}

func TestOpen_NoKeepaliveInterval(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		key := newKey(t)
		client, _ := serveHub(t, func(stream pb.Hub_TunnelServer) error {
			_, _, err := hubHandshake(stream.Context(), stream, resolveTo(key), 0)
			return err
		})

		_, err := Open(t.Context(), client, credentials(key))
		assert.ErrorContains(t, err, "no keepalive interval")
	})
}

func TestAccept_ShortKeepaliveInterval(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		key := newKey(t)
		client, _ := serveHub(t, func(stream pb.Hub_TunnelServer) error {
			_, _, err := Accept(stream, resolveTo(key), minKeepaliveInterval-1)
			return err
		})

		_, err := Open(t.Context(), client, credentials(key))
		assert.Equal(t, codes.Internal, status.Code(err), err)
	})
}

// testTunnel is an open tunnel with a gRPC connection through it.
type testTunnel struct {
	machine, hub *Conn
	// dropTraffic makes the network silently drop everything between the machine and Hub from now on.
	dropTraffic func()
}

// openTunnel opens a tunnel with the keepalive interval in memory. It closes when the test ends.
func openTunnel(t *testing.T, keepaliveInterval time.Duration) testTunnel {
	t.Helper()

	key := newKey(t)
	accepted := make(chan *Conn, 1)
	client, dropTraffic := serveHub(t, func(stream pb.Hub_TunnelServer) error {
		conn, _, err := Accept(stream, resolveTo(key), keepaliveInterval)
		if err != nil {
			return err
		}
		if _, err = NewAPIConn(conn); err != nil {
			return err
		}
		accepted <- conn
		<-conn.Done()
		return nil
	})

	conn, err := Open(t.Context(), client, credentials(key))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	go ServeAPI(conn, grpc.NewServer)

	return testTunnel{machine: conn, hub: <-accepted, dropTraffic: dropTraffic}
}

// serveHub serves a Hub whose Tunnel method is the handler in memory. It returns a client for it, and a function that
// makes the network between them silently drop everything.
func serveHub(t *testing.T, handler func(pb.Hub_TunnelServer) error) (client pb.HubClient, dropTraffic func()) {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterHubServer(server, &handlerHub{handler: handler})
	go server.Serve(listener)
	t.Cleanup(server.Stop)

	var dropping atomic.Bool
	cc, err := grpc.NewClient("passthrough:///hub",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			conn, err := listener.DialContext(ctx)
			if err != nil {
				return nil, err
			}
			return &lossyConn{Conn: conn, dropping: &dropping}, nil
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { cc.Close() })

	return pb.NewHubClient(cc), func() { dropping.Store(true) }
}

type handlerHub struct {
	pb.UnimplementedHubServer
	handler func(pb.Hub_TunnelServer) error
}

func (h *handlerHub) Tunnel(stream pb.Hub_TunnelServer) error {
	return h.handler(stream)
}

// lossyConn is a connection that silently drops the data in both directions while dropping is set.
type lossyConn struct {
	net.Conn
	dropping *atomic.Bool
}

func (c *lossyConn) Read(p []byte) (int, error) {
	for {
		n, err := c.Conn.Read(p)
		if err != nil || !c.dropping.Load() {
			return n, err
		}
	}
}

func (c *lossyConn) Write(p []byte) (int, error) {
	if c.dropping.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

func newKey(t *testing.T) *ecdh.PrivateKey {
	t.Helper()

	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	require.NoError(t, err)
	return key
}

func credentials(key *ecdh.PrivateKey) Credentials {
	return Credentials{ClusterID: "cluster", MachineID: "machine", PrivateKey: key.Bytes()}
}

// resolveTo returns a resolver that knows every machine by the public key of key.
func resolveTo(key *ecdh.PrivateKey) KeyResolver {
	return func(context.Context, string, string) ([]byte, error) {
		return key.PublicKey().Bytes(), nil
	}
}
