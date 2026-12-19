package netpolicy

import (
	"net/netip"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/internal/machine/store"
	"github.com/psviderski/uncloud/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testMachines() []*pb.MachineInfo {
	return []*pb.MachineInfo{
		{Network: &pb.NetworkConfig{Subnet: pb.NewIPPrefix(netip.MustParsePrefix("10.210.1.0/24"))}},
		{Network: &pb.NetworkConfig{Subnet: pb.NewIPPrefix(netip.MustParsePrefix("10.210.0.0/24"))}},
	}
}

func TestParseRules(t *testing.T) {
	rules, errs := parseRules(" web:5432, @machines:9100/udp,, bad, x:0, y:80/icmp, :80, z:70000")
	assert.Equal(t, []Rule{
		{From: "web", Proto: "tcp", Port: 5432},
		{From: "@machines", Proto: "udp", Port: 9100},
	}, rules)
	assert.Len(t, errs, 5)

	rules, errs = parseRules("")
	assert.Empty(t, rules)
	assert.Empty(t, errs)
}

func TestBuildAndRender_Networks(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("db", "10.210.0.5", "m1", []string{"backend"}, nil),
		record("db", "10.210.1.5", "m2", []string{"backend"}, nil),
		record("api", "10.210.0.6", "m1", []string{"backend", "frontend"}, nil),
		record("web", "10.210.0.3", "m1", nil, nil),
		record("open", "10.210.0.9", "m1", nil, nil),
		record("caddy", "10.210.1.2", "m2", nil, nil),
	}

	p, warnings := BuildPolicy("m1", ctrs, testMachines())
	require.Empty(t, warnings)
	assert.Equal(t, []netip.Addr{netip.MustParseAddr("10.210.0.5"), netip.MustParseAddr("10.210.0.6")},
		p.ProtectedNetworks)
	assert.Empty(t, p.ProtectedLabels)
	assert.Equal(t, []netip.Addr{netip.MustParseAddr("10.210.1.2")}, p.Caddy)

	assert.Equal(t, `table ip uncloud_netpolicy {}
delete table ip uncloud_netpolicy
table ip uncloud_netpolicy {
	chain forward {
		type filter hook forward priority filter; policy accept;
		ct state established,related accept
		ip saddr { 10.210.1.2 } ip daddr { 10.210.0.5, 10.210.0.6 } accept
		ip saddr { 10.210.0.5, 10.210.0.6, 10.210.1.5 } ip daddr { 10.210.0.5, 10.210.0.6 } accept
		ip saddr { 10.210.0.6 } ip daddr { 10.210.0.6 } accept
		ip daddr { 10.210.0.5, 10.210.0.6 } drop
	}
}
`, Render(p))
}

func TestBuildAndRender_Labels(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("db", "10.210.0.5", "m1", nil, map[string]string{LabelAllow: "web:5432, ghost:1, @machines:9100"}),
		record("db", "10.210.1.5", "m2", nil, map[string]string{LabelAllow: "web:5432"}),
		record("web", "10.210.1.3", "m2", nil, nil),
		record("web", "10.210.0.3", "m1", nil, nil),
		record("open", "10.210.0.9", "m1", nil, nil),
	}

	p, warnings := BuildPolicy("m1", ctrs, testMachines())
	require.Empty(t, warnings)
	assert.Empty(t, p.ProtectedNetworks)
	assert.Equal(t, map[netip.Addr]string{netip.MustParseAddr("10.210.0.5"): "db"}, p.ProtectedLabels)

	assert.Equal(t, `table ip uncloud_netpolicy {}
delete table ip uncloud_netpolicy
table ip uncloud_netpolicy {
	chain forward {
		type filter hook forward priority filter; policy accept;
		ct state established,related accept
		ip daddr 10.210.0.5 ip saddr { 10.210.0.3, 10.210.1.3 } tcp dport 5432 accept
		ip daddr 10.210.0.5 ip saddr { 10.210.0.1, 10.210.1.1 } tcp dport 9100 accept
		ip daddr { 10.210.0.5 } drop
	}
}
`, Render(p))
}

func TestBuildAndRender_NetworksAndLabels(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("app", "10.210.0.5", "m1", []string{"backend"}, map[string]string{LabelAllow: "worker:8080"}),
		record("db", "10.210.0.6", "m1", []string{"backend"}, nil),
		record("worker", "10.210.0.7", "m1", nil, nil),
		record("caddy", "10.210.1.2", "m2", nil, nil),
	}

	p, warnings := BuildPolicy("m1", ctrs, testMachines())
	require.Empty(t, warnings)
	assert.Equal(t, `table ip uncloud_netpolicy {}
delete table ip uncloud_netpolicy
table ip uncloud_netpolicy {
	chain forward {
		type filter hook forward priority filter; policy accept;
		ct state established,related accept
		ip saddr { 10.210.1.2 } ip daddr { 10.210.0.5, 10.210.0.6 } accept
		ip saddr { 10.210.0.5, 10.210.0.6 } ip daddr { 10.210.0.5, 10.210.0.6 } accept
		ip daddr 10.210.0.5 ip saddr { 10.210.0.7 } tcp dport 8080 accept
		ip daddr { 10.210.0.5, 10.210.0.6 } drop
	}
}
`, Render(p))
}

func TestBuildAndRender_LabelOnDefaultNetwork(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("app", "10.210.0.5", "m1", []string{"frontend"}, nil),
		record("secret", "10.210.0.6", "m1", nil, map[string]string{LabelAllow: "app:80"}),
		record("other", "10.210.0.7", "m1", nil, nil),
	}

	ruleset := Render(func() *Policy {
		p, _ := BuildPolicy("m1", ctrs, testMachines())
		return p
	}())
	required := []string{
		// The network rule only targets containers protected by that network.
		"\t\tip saddr { 10.210.0.5 } ip daddr { 10.210.0.5 } accept\n",
		// The default network must not open secret to other default containers.
		"\t\tip daddr 10.210.0.6 ip saddr { 10.210.0.5 } tcp dport 80 accept\n",
		"\t\tip daddr { 10.210.0.5, 10.210.0.6 } drop\n",
	}
	for _, line := range required {
		assert.Contains(t, ruleset, line)
	}
	assert.NotContains(t, ruleset, "{ 10.210.0.6, 10.210.0.7 }")
}

func TestBuildAndRender_CaddyTrustedForIngress(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("caddy", "10.210.0.2", "m1", nil, nil),
		record("web", "10.210.0.3", "m1", []string{"frontend"}, nil),
		record("other", "10.210.0.4", "m1", nil, nil),
	}

	ruleset := Render(func() *Policy {
		p, _ := BuildPolicy("m1", ctrs, testMachines())
		return p
	}())
	// Caddy can reach the protected service even though it is not on its network.
	assert.Contains(t, ruleset, "\t\tip saddr { 10.210.0.2 } ip daddr { 10.210.0.3 } accept\n")
	// Other containers on the default network still cannot.
	assert.Contains(t, ruleset, "\t\tip daddr { 10.210.0.3 } drop\n")
}

func TestBuildPolicy_NoProtectedContainers(t *testing.T) {
	ctrs := []store.ContainerRecord{
		record("web", "10.210.0.3", "m1", nil, nil),
		record("db", "10.210.1.5", "m2", []string{"backend"}, nil),
	}

	p, warnings := BuildPolicy("m1", ctrs, testMachines())
	require.Empty(t, warnings)
	require.Empty(t, p.ProtectedNetworks)
	require.Empty(t, p.ProtectedLabels)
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

func record(service, ip, machineID string, networks []string, labels map[string]string) store.ContainerRecord {
	l := map[string]string{api.LabelServiceID: service + "-id", api.LabelServiceName: service}
	for k, v := range labels {
		l[k] = v
	}
	return store.ContainerRecord{
		Container: api.ServiceContainer{
			Container: api.Container{InspectResponse: container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{State: &container.State{Running: true}},
				NetworkSettings: &container.NetworkSettings{Networks: map[string]*network.EndpointSettings{
					api.DockerNetworkName: {IPAddress: ip},
				}},
				Config: &container.Config{Labels: l},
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
