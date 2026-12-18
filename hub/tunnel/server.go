package tunnel

import (
	"net"
	"sync/atomic"

	"google.golang.org/grpc"
)

// ServeAPI serves the Uncloud API to Hub through the tunnel connection on the machine side. It blocks until the tunnel
// ends and returns why it ended.
//
// newServer creates the gRPC server for this tunnel with the given options, which set up keepalive for the interval
// that Hub chose. Each tunnel needs its own server because gRPC configures keepalive per server. ServeAPI stops
// the server when the tunnel ends, which cancels the calls in flight.
func ServeAPI(conn *Conn, newServer func(opts ...grpc.ServerOption) *grpc.Server) error {
	defer conn.Close()

	server := newServer(machineKeepalive(conn.keepaliveInterval)...)
	defer server.Stop()

	// Serve returns once the tunnel connection ends, with the error of the listener. The connection has the reason.
	_ = server.Serve(&connListener{conn: conn})
	return conn.Err()
}

// connListener is a net.Listener that accepts the tunnel connection once. After that, Accept blocks until
// the connection ends.
type connListener struct {
	conn     *Conn
	accepted atomic.Bool
}

var _ net.Listener = (*connListener)(nil)

// Accept implements net.Listener.
func (l *connListener) Accept() (net.Conn, error) {
	if !l.accepted.Swap(true) {
		return l.conn, nil
	}
	<-l.conn.Done()
	return nil, net.ErrClosed
}

// Close implements net.Listener. It closes the tunnel connection, which unblocks Accept.
func (l *connListener) Close() error {
	return l.conn.Close()
}

// Addr implements net.Listener.
func (l *connListener) Addr() net.Addr {
	return l.conn.LocalAddr()
}
