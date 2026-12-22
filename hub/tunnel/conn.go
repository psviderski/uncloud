package tunnel

import (
	"context"
	"errors"
	"time"

	"github.com/psviderski/uncloud/api/pb"
	grpcnetconn "github.com/unlabs-dev/go-grpc-net-conn"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

const (
	// Network is the network name of tunnel connection addresses.
	Network = "hub-tunnel"
	// maxDataSize is the maximum number of bytes in one data message. gRPC writes HTTP/2 frames through a 32 KiB
	// buffer so most writes fit in one message.
	maxDataSize = 32 * 1024
)

var errUnexpectedMessage = errors.New("unexpected tunnel message: expected data")

// Addr is the address of an end of a tunnel connection.
type Addr string

func (a Addr) Network() string {
	return Network
}

func (a Addr) String() string {
	return string(a)
}

// Conn is a net.Conn over a tunnel stream after a successful handshake. Done and Err report when and why it ended.
// On the machine side, Close cancels the tunnel stream. On the Hub side, Close closes Done so the Tunnel handler can
// return and end the stream.
type Conn struct {
	*grpcnetconn.Conn

	// keepaliveInterval is how long the tunnel can be idle before Hub pings the machine through it. Hub chooses it and
	// tells the machine in the handshake, so both ends of the tunnel have the same one.
	keepaliveInterval time.Duration
	// rtt is the round-trip time that Hub measured in the handshake.
	rtt time.Duration
}

// RTT returns the round-trip time between Hub and the machine, measured once in the handshake. It's only known on the
// Hub side and is zero on the machine side.
func (c *Conn) RTT() time.Duration {
	return c.rtt
}

func newConn(
	stream grpc.Stream, cancel context.CancelFunc, local, remote Addr, keepaliveInterval time.Duration,
) *Conn {
	return &Conn{
		Conn: &grpcnetconn.Conn{
			Stream:   stream,
			Request:  &pb.TunnelMessage{},
			Response: &pb.TunnelMessage{},
			Encode:   grpcnetconn.ChunkedEncoder(encodeData, maxDataSize),
			Decode:   decodeData,
			Cancel:   cancel,
			Local:    local,
			Remote:   remote,
		},
		keepaliveInterval: keepaliveInterval,
	}
}

func encodeData(msg proto.Message, p []byte) (int, error) {
	msg.(*pb.TunnelMessage).Message = &pb.TunnelMessage_Data{Data: p}
	return len(p), nil
}

func decodeData(msg proto.Message, offset int, p []byte) ([]byte, error) {
	data, ok := msg.(*pb.TunnelMessage).Message.(*pb.TunnelMessage_Data)
	if !ok {
		return nil, errUnexpectedMessage
	}

	copy(p, data.Data[offset:])
	return data.Data, nil
}
