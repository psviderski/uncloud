package netpolicy

import (
	"net/netip"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/psviderski/uncloud/internal/machine/store"
	"github.com/psviderski/uncloud/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildAndRender(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("db", "10.210.0.5", "m1", []string{"backend"}),
		record("db", "10.210.1.5", "m2", []string{"backend"}),
		record("api", "10.210.0.6", "m1", []string{"backend", "frontend"}),
		record("web", "10.210.0.3", "m1", nil),
		record("open", "10.210.0.9", "m1", nil),
		record("caddy", "10.210.1.2", "m2", nil),
	}

	p := BuildPolicy("m1", ctrs)
	assert.Equal(t, []netip.Addr{netip.MustParseAddr("10.210.0.5"), netip.MustParseAddr("10.210.0.6")}, p.Protected)
	assert.Equal(t, []netip.Addr{netip.MustParseAddr("10.210.1.2")}, p.Caddy)

	assert.Equal(t, `table ip uncloud_netpolicy {}
delete table ip uncloud_netpolicy
table ip uncloud_netpolicy {
	chain forward {
		type filter hook forward priority filter; policy accept;
		ct state established,related accept
		ip saddr { 10.210.1.2 } ip daddr { 10.210.0.5, 10.210.0.6 } accept
		ip saddr { 10.210.0.5, 10.210.0.6, 10.210.1.5 } ip daddr { 10.210.0.5, 10.210.0.6, 10.210.1.5 } accept
		ip saddr { 10.210.0.3, 10.210.0.9, 10.210.1.2 } ip daddr { 10.210.0.3, 10.210.0.9, 10.210.1.2 } accept
		ip saddr { 10.210.0.6 } ip daddr { 10.210.0.6 } accept
		ip daddr { 10.210.0.5, 10.210.0.6 } drop
	}
}
`, Render(p))
}

func TestBuildAndRender_CaddyTrustedForIngress(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("caddy", "10.210.0.2", "m1", nil),
		record("web", "10.210.0.3", "m1", []string{"frontend"}),
		record("other", "10.210.0.4", "m1", nil),
	}

	ruleset := Render(BuildPolicy("m1", ctrs))
	// Caddy can reach the protected service even though it is not on its network.
	assert.Contains(t, ruleset, "\t\tip saddr { 10.210.0.2 } ip daddr { 10.210.0.3 } accept\n")
	// Other containers on the default network still cannot.
	assert.Contains(t, ruleset, "\t\tip daddr { 10.210.0.3 } drop\n")
}

func TestBuildPolicy_NoProtectedContainers(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("web", "10.210.0.3", "m1", nil),
		record("db", "10.210.1.5", "m2", []string{"backend"}),
	}

	p := BuildPolicy("m1", ctrs)
	require.Empty(t, p.Protected)
	assert.Equal(t, `table ip uncloud_netpolicy {}
delete table ip uncloud_netpolicy
table ip uncloud_netpolicy {
	chain forward {
		type filter hook forward priority filter; policy accept;
		ct state established,related accept
	}
}
`, Render(p))
}

func record(service, ip, machineID string, networks []string) store.ContainerRecord {
	return store.ContainerRecord{
		Container: api.ServiceContainer{
			Container: api.Container{InspectResponse: container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{State: &container.State{Running: true}},
				NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{
					api.DockerNetworkName: {IPAddress: ip},
				}},
				Config: &container.Config{Labels: map[string]string{
					api.LabelServiceID:   service + "-id",
					api.LabelServiceName: service,
				}},
			}},
			ServiceSpec: api.ServiceSpec{
				Name: service,
				Container: api.ContainerSpec{
					Networks: networks,
				},
			},
		},
		MachineID: machineID,
	}
}
