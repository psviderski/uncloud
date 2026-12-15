package tunnel

import "time"

const (
	// KeepaliveTime is how long a tunnel can be idle before the machine pings Hub through it. So Hub hears from a
	// working tunnel at least every KeepaliveTime.
	KeepaliveTime = 30 * time.Second
	// KeepaliveTimeout is how long the machine waits for Hub to reply to a ping before it closes the tunnel.
	KeepaliveTimeout = 10 * time.Second
)
