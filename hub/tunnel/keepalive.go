package tunnel

import (
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"
)

const (
	// KeepaliveTimeout is how long either end of a tunnel waits for a reply to its ping before it closes the tunnel.
	// So Hub closes a dead tunnel at most the keepalive interval and this timeout after it last received anything.
	KeepaliveTimeout = 10 * time.Second
	// minKeepaliveInterval is the minimum interval between pings of gRPC clients. They silently raise shorter ones.
	minKeepaliveInterval = 10 * time.Second
	// minPingInterval is how often a machine allows Hub to ping it before it closes the tunnel for too many pings.
	// It's below the minimum interval of gRPC clients, so that machines don't limit the interval that Hub chooses.
	minPingInterval = 5 * time.Second
)

// The pings of both ends travel inside the tunnel stream as data. So they check the whole path between a machine and
// Hub, including proxies in front of Hub, and keep the proxies from closing the tunnel as idle.

// hubKeepalive returns the option for the Hub gRPC client to ping the machine after the tunnel is idle for
// the interval, and to close the tunnel if the machine doesn't reply.
func hubKeepalive(interval time.Duration) grpc.DialOption {
	return grpc.WithKeepaliveParams(keepalive.ClientParameters{
		Time:    interval,
		Timeout: KeepaliveTimeout,
		// Tunnels have no calls most of the time.
		PermitWithoutStream: true,
	})
}

// machineKeepalive returns the options for the machine gRPC server of a tunnel that Hub pings after it's idle for
// the hubInterval.
//
// Only the machine can reopen the tunnel, so it must notice on its own that the tunnel is dead. Its server pings Hub
// after it hears nothing for longer than the hubInterval, and closes the tunnel if Hub doesn't reply. The pings from
// Hub keep the server from pinging through a working tunnel.
func machineKeepalive(hubInterval time.Duration) []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    hubInterval + hubInterval/2,
			Timeout: KeepaliveTimeout,
		}),
		// gRPC servers by default close connections whose clients ping this often or without calls.
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             minPingInterval,
			PermitWithoutStream: true,
		}),
	}
}
