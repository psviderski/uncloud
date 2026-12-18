package hub

import (
	"context"
	"crypto/ecdh"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/psviderski/uncloud/hub/tunnel"
	"github.com/psviderski/uncloud/internal/secret"
	"github.com/siderolabs/grpc-proxy/proxy"
	"google.golang.org/grpc"
)

const (
	defaultMinRetryInterval = time.Second
	defaultMaxRetryInterval = time.Minute
)

// config configures a connector.
type config struct {
	// Endpoint is the Hub gRPC API endpoint that the machine opens tunnels to. An https endpoint uses TLS with
	// the system root certificates. An http endpoint uses plaintext and is only meant for development.
	Endpoint  string
	ClusterID string
	MachineID string
	// PrivateKey is the WireGuard private key of the machine that authenticates it to Hub.
	PrivateKey secret.Secret
}

// State is the state of the tunnel from a machine to Hub.
type State string

const (
	// StateInactive means the machine doesn't open a tunnel.
	StateInactive State = "inactive"
	// StateConnecting means the machine is opening the tunnel.
	StateConnecting State = "connecting"
	// StateConnected means the tunnel is open.
	StateConnected State = "connected"
	// StateRetrying means the tunnel couldn't be opened or has closed, and the machine waits to retry.
	StateRetrying State = "retrying"
	// StateFailed means the machine can't open the tunnel and doesn't retry.
	StateFailed State = "failed"
)

// Status describes the tunnel from a machine to Hub.
type Status struct {
	State State
	// Since is when the tunnel opened if it's connected. Otherwise, it's when the tunnel closed or the machine started
	// opening it, or when it entered the inactive or failed state. It doesn't change while the machine retries.
	Since time.Time
	// RetryAt is when the machine retries to open the tunnel. It's only set in the retrying state.
	RetryAt time.Time
	// LastError is the error that last closed the tunnel or prevented it from opening. It's kept after the tunnel
	// opens again.
	LastError   error
	LastErrorAt time.Time
}

// next returns the status after the transition to state at now caused by err, if any.
func (s Status) next(state State, now time.Time, err error, retryAt time.Time) Status {
	// Since doesn't change while the machine alternates between connecting and retrying because it can't open
	// the tunnel. This way, it shows how long the tunnel has been down.
	opening := (s.State == StateConnecting || s.State == StateRetrying) &&
		(state == StateConnecting || state == StateRetrying)
	if s.Since.IsZero() || (s.State != state && !opening) {
		s.Since = now
	}
	s.State = state
	s.RetryAt = retryAt
	if err != nil {
		s.LastError = err
		s.LastErrorAt = now
	}
	return s
}

// connector keeps a tunnel from the machine to Hub open and serves Hub requests from it.
type connector struct {
	endpoint string
	creds    tunnel.Credentials
	director proxy.StreamDirector

	minRetryInterval time.Duration
	maxRetryInterval time.Duration

	mu     sync.Mutex
	status Status
	// onStatus is called with the new status after every change. It's called from the Run goroutine, so the calls
	// are ordered and none happen after Run returns.
	onStatus func(Status)
}

// newConnector creates a connector that routes Hub requests from the tunnel with the director, see newAPIServer.
func newConnector(cfg config, director proxy.StreamDirector) (*connector, error) {
	if _, _, err := parseEndpoint(cfg.Endpoint); err != nil {
		return nil, err
	}
	if cfg.ClusterID == "" || cfg.MachineID == "" {
		return nil, errors.New("cluster and machine IDs must be set")
	}
	if _, err := ecdh.X25519().NewPrivateKey(cfg.PrivateKey); err != nil {
		return nil, fmt.Errorf("invalid WireGuard private key: %w", err)
	}

	return &connector{
		endpoint: cfg.Endpoint,
		creds: tunnel.Credentials{
			ClusterID:  cfg.ClusterID,
			MachineID:  cfg.MachineID,
			PrivateKey: cfg.PrivateKey,
		},
		director:         director,
		minRetryInterval: defaultMinRetryInterval,
		maxRetryInterval: defaultMaxRetryInterval,
		status:           Status{State: StateInactive},
	}, nil
}

// Status returns the current status of the tunnel.
func (c *connector) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.status
}

// Run keeps a tunnel to Hub open until ctx is cancelled and serves Hub requests from it. It reopens the tunnel with
// exponential backoff when it closes or can't be opened.
func (c *connector) Run(ctx context.Context) {
	defer c.setStatus(StateInactive, nil, time.Time{})

	boff := backoff.NewExponentialBackOff(
		backoff.WithInitialInterval(c.minRetryInterval),
		backoff.WithMaxInterval(c.maxRetryInterval),
		backoff.WithMaxElapsedTime(0),
	)
	for {
		c.setStatus(StateConnecting, nil, time.Time{})
		conn, err := c.open(ctx)
		msg := "Failed to open tunnel to Hub."
		if err == nil {
			opened := time.Now()
			c.setStatus(StateConnected, nil, time.Time{})
			slog.Info("Tunnel to Hub opened.", "endpoint", c.endpoint)

			// TODO: Gracefully stop the server with a timeout before closing the tunnel so that in-flight Hub
			//  requests can complete. It's only worth it on daemon shutdown, and once Hub can call methods that
			//  change state or take long. A disconnect from Hub should still cut off Hub immediately.
			err = tunnel.ServeAPI(conn, c.newServer)
			if errors.Is(err, net.ErrClosed) {
				// Only the server closes the connection of an open tunnel. It does when Hub doesn't reply to a ping
				// in time.
				err = errors.New("Hub stopped responding through the tunnel")
			}
			err = fmt.Errorf("tunnel closed: %w", err)
			msg = "Tunnel to Hub closed."
			// Hub may keep closing tunnels right after accepting them, for example when its database is down. So only
			// a tunnel that stayed open for a while makes the machine retry quickly again.
			if time.Since(opened) > c.maxRetryInterval {
				boff.Reset()
			}
		}
		// Cancelling ctx also ends the open tunnel.
		if ctx.Err() != nil {
			return
		}

		wait := boff.NextBackOff()
		c.setStatus(StateRetrying, err, time.Now().Add(wait))
		slog.Warn(msg, "endpoint", c.endpoint, "retry_in", wait, "err", err)
		if !sleep(ctx, wait) {
			return
		}
	}
}

// newServer creates the API server for a tunnel with the given options.
func (c *connector) newServer(opts ...grpc.ServerOption) *grpc.Server {
	return newAPIServer(c.director, opts...)
}

// open opens a tunnel to Hub over a new client connection that closes when the tunnel ends.
func (c *connector) open(ctx context.Context) (*tunnel.Conn, error) {
	client, err := NewClient(c.endpoint)
	if err != nil {
		return nil, fmt.Errorf("create Hub client: %w", err)
	}

	conn, err := tunnel.Open(ctx, client, c.creds)
	if err != nil {
		client.Close()
		return nil, err
	}

	go func() {
		<-conn.Done()
		client.Close()
	}()

	return conn, nil
}

func (c *connector) setStatus(state State, err error, retryAt time.Time) {
	c.mu.Lock()
	c.status = c.status.next(state, time.Now(), err, retryAt)
	status := c.status
	onStatus := c.onStatus
	c.mu.Unlock()

	if onStatus != nil {
		onStatus(status)
	}
}

// sleep waits for d and returns false if ctx is cancelled first.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}
