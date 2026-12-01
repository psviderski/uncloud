package machine

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/psviderski/uncloud/internal/machine/network"
	"github.com/psviderski/uncloud/internal/secret"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"
)

type publicIPTransport func(*http.Request) (*http.Response, error)

func (f publicIPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestPublicIPDiscovery(t *testing.T) {
	// Do not run in parallel: replace the HTTP client so no real discovery requests can escape.
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })

	for _, disabled := range []bool{false, true} {
		name := "enabled"
		if disabled {
			name = "disabled"
		}
		t.Run(name, func(t *testing.T) {
			requests := 0
			http.DefaultClient = &http.Client{Transport: publicIPTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("203.0.113.10")),
					Header:     make(http.Header),
					Request:    req,
				}, nil
			})}
			m := &Machine{
				config: Config{DisablePublicIPDiscovery: disabled},
				state:  &State{Network: &network.Config{PublicKey: secret.Secret("public-key")}},
			}

			// Cluster initialisation uses the same discovery policy.
			ip, err := m.discoverPublicIP()
			require.NoError(t, err)
			if disabled {
				require.False(t, ip.IsValid())
			} else {
				require.Equal(t, netip.MustParseAddr("203.0.113.10"), ip)
			}

			resp, err := m.Token(context.Background(), &emptypb.Empty{})
			require.NoError(t, err)
			token, err := ParseToken(resp.Token)
			require.NoError(t, err)
			if disabled {
				require.Zero(t, requests, "disabled discovery must not make HTTP requests")
				require.False(t, token.PublicIP.IsValid())
				for _, endpoint := range token.Endpoints {
					require.True(t, endpoint.IsValid(), "LAN endpoints must remain valid")
				}
			} else {
				require.Equal(t, 2, requests)
				require.Equal(t, ip, token.PublicIP)
				require.Contains(t, token.Endpoints, netip.AddrPortFrom(ip, uint16(network.DefaultWireGuardPort)))
			}
		})
	}
}
