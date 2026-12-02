package cli

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/internal/machine"
	"github.com/psviderski/uncloud/internal/secret"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/stretchr/testify/assert"
)

func TestInstallCmd(t *testing.T) {
	const scriptB64 = "SCRIPT_BASE64_PLACEHOLDER"

	tests := []struct {
		name    string
		user    string
		version string
		want    string
	}{
		{
			name: "root",
			user: "root",
			want: "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | bash",
		},
		{
			name:    "root with version",
			user:    "root",
			version: "v1.2.3",
			want:    "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | UNCLOUD_VERSION=v1.2.3 bash",
		},
		{
			name: "nonroot",
			user: "nonroot",
			want: "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | sudo UNCLOUD_GROUP_ADD_USER=nonroot bash",
		},
		{
			name:    "nonroot with version",
			user:    "nonroot",
			version: "v1.2.3",
			want: "printf '%s' SCRIPT_BASE64_PLACEHOLDER | base64 -d | " +
				"sudo UNCLOUD_GROUP_ADD_USER=nonroot UNCLOUD_VERSION=v1.2.3 bash",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, installCmd(scriptB64, tt.user, tt.version))
		})
	}
}

// The embedded interface fails the test if setup makes any unexpected RPC.
type addMachineTokenClient struct {
	pb.MachineClient
	tokenCalls   int
	inspectCalls int
	inspectErr   error
	publicKey    []byte
}

func (c *addMachineTokenClient) InspectMachine(context.Context, *emptypb.Empty, ...grpc.CallOption) (*pb.InspectMachineResponse, error) {
	c.inspectCalls++
	return &pb.InspectMachineResponse{Machines: []*pb.MachineDetails{{Machine: &pb.MachineInfo{Network: &pb.NetworkConfig{PublicKey: c.publicKey}}}}}, c.inspectErr
}

func (c *addMachineTokenClient) Token(context.Context, *emptypb.Empty, ...grpc.CallOption) (*pb.TokenResponse, error) {
	c.tokenCalls++
	token := machine.NewToken(secret.Secret("token-key"), netip.MustParseAddr("203.0.113.10"), []netip.AddrPort{netip.MustParseAddrPort("203.0.113.10:51820")})
	encoded, err := token.String()
	return &pb.TokenResponse{Token: encoded}, err
}

func TestGetAddMachineToken(t *testing.T) {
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
			c := &addMachineTokenClient{publicKey: []byte("fresh-inspection-key")}
			opts := AddMachineOptions{}
			if tt.endpoints {
				opts.WireguardEndpoints = []*pb.IPPort{pb.NewIPPort(netip.MustParseAddrPort("192.168.1.10:51820"))}
			}
			switch tt.publicIP {
			case "auto":
				opts.PublicIP = new(netip.Addr)
			case "none":
			default:
				ip := netip.MustParseAddr(tt.publicIP)
				opts.PublicIP = &ip
			}
			token, err := getAddMachineToken(context.Background(), c, opts)
			require.NoError(t, err)
			if tt.wantDiscovery {
				require.Equal(t, 1, c.tokenCalls)
				require.Zero(t, c.inspectCalls)
				require.Equal(t, secret.Secret("token-key"), token.PublicKey)
				require.Equal(t, netip.MustParseAddr("203.0.113.10"), token.PublicIP)
				require.Len(t, token.Endpoints, 1)
			} else {
				require.Zero(t, c.tokenCalls, "Token RPC would perform external public IP discovery")
				require.Equal(t, 1, c.inspectCalls)
				require.Equal(t, secret.Secret(c.publicKey), token.PublicKey)
				require.False(t, token.PublicIP.IsValid())
				require.Empty(t, token.Endpoints)
			}
		})
	}
}

func TestGetAddMachineTokenInspectionFailure(t *testing.T) {
	for _, tt := range []struct {
		name       string
		inspectErr error
		wantError  string
	}{
		{"RPC failure", errors.New("inspection failed"), "inspection failed"},
		{"missing key", nil, "did not return a public key"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &addMachineTokenClient{inspectErr: tt.inspectErr}
			_, err := getAddMachineToken(context.Background(), c, AddMachineOptions{
				WireguardEndpoints: []*pb.IPPort{pb.NewIPPort(netip.MustParseAddrPort("192.168.1.10:51820"))},
			})
			require.ErrorContains(t, err, tt.wantError)
			require.Zero(t, c.tokenCalls, "inspection failures must not fall back to discovery")
		})
	}
}
