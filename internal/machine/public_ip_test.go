package machine

import (
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/psviderski/uncloud/api/pb"
	"github.com/stretchr/testify/require"
)

type publicIPTransport func(*http.Request) (*http.Response, error)

func (f publicIPTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDiscoverInitPublicIP(t *testing.T) {
	// Replace the HTTP client so no real discovery requests can escape. Do not run in parallel.
	original := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = original })
	for _, tt := range []struct {
		name          string
		endpoints     bool
		publicIP      string
		wantDiscovery bool
	}{
		{"none with explicit endpoints", true, "none", false},
		{"explicit IP and endpoints", true, "203.0.113.20", false},
		{"auto IP with explicit endpoints", true, "auto", true},
		{"none with automatic endpoints", false, "none", true},
		{"explicit IP with automatic endpoints", false, "203.0.113.20", true},
		{"automatic IP and endpoints", false, "auto", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			http.DefaultClient = &http.Client{Transport: publicIPTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("203.0.113.10")), Header: make(http.Header), Request: req}, nil
			})}
			req := &pb.InitClusterRequest{}
			if tt.endpoints {
				req.WireguardEndpoints = []*pb.IPPort{pb.NewIPPort(netip.MustParseAddrPort("192.168.1.10:51820"))}
			}
			switch tt.publicIP {
			case "auto":
				req.PublicIpConfig = &pb.InitClusterRequest_PublicIpAuto{PublicIpAuto: true}
			case "none":
			default:
				req.PublicIpConfig = &pb.InitClusterRequest_PublicIp{PublicIp: pb.NewIP(netip.MustParseAddr(tt.publicIP))}
			}
			ip, err := discoverInitPublicIP(req)
			require.NoError(t, err)
			if tt.wantDiscovery {
				require.Equal(t, 1, requests)
				require.Equal(t, netip.MustParseAddr("203.0.113.10"), ip)
			} else {
				require.Zero(t, requests)
				require.False(t, ip.IsValid())
			}
		})
	}
}
