package netpolicy

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/psviderski/uncloud/internal/machine/caddyconfig"
	"github.com/psviderski/uncloud/internal/machine/store"
)

const (
	// containers without networks are on it, and it stays open to everyone
	defaultNetwork = "default"

	table = "ip uncloud_netpolicy"
)

type Policy struct {
	Networks  map[string][]netip.Addr // network name -> container IPs across the cluster
	Caddy     []netip.Addr            // Caddy containers, let into every network for ingress
	Protected []netip.Addr            // local containers that joined named networks
}

// BuildPolicy turns cluster state into what this machine should enforce.
func BuildPolicy(machineID string, ctrs []store.ContainerRecord) *Policy {
	p := &Policy{Networks: map[string][]netip.Addr{}}

	for _, cr := range ctrs {
		ctr := cr.Container
		ip := ctr.UncloudNetworkIP()
		if !ip.IsValid() || ctr.ServiceName() == "" {
			continue
		}
		if ctr.ServiceName() == caddyconfig.CaddyServiceName {
			p.Caddy = append(p.Caddy, ip)
		}

		// hooks count too, e.g. a migration hook must reach its db
		nets := ctr.ServiceSpec.Container.Networks
		if len(nets) == 0 {
			nets = []string{defaultNetwork}
		} else if cr.MachineID == machineID {
			p.Protected = append(p.Protected, ip)
		}
		for _, n := range nets {
			p.Networks[n] = append(p.Networks[n], ip)
		}
	}

	// sorted so the same state always renders the same ruleset
	slices.SortFunc(p.Caddy, netip.Addr.Compare)
	slices.SortFunc(p.Protected, netip.Addr.Compare)
	for _, ips := range p.Networks {
		slices.SortFunc(ips, netip.Addr.Compare)
	}
	return p
}

// Render produces a complete, idempotent nft script for the policy.
func Render(p *Policy) string {
	var b strings.Builder
	// declaring the table first makes the delete safe when it doesn't exist yet. nft -f applies it all atomically
	fmt.Fprintf(&b, "table %s {}\ndelete table %s\ntable %s {\n", table, table, table)
	b.WriteString("\tchain forward {\n")
	b.WriteString("\t\ttype filter hook forward priority filter; policy accept;\n")
	// replies to connections the protected container opened itself
	b.WriteString("\t\tct state established,related accept\n")

	if len(p.Protected) > 0 {
		protected := join(p.Protected)
		if len(p.Caddy) > 0 {
			fmt.Fprintf(&b, "\t\tip saddr %s ip daddr %s accept\n", join(p.Caddy), protected)
		}
		for _, name := range slices.Sorted(maps.Keys(p.Networks)) {
			members := join(p.Networks[name])
			fmt.Fprintf(&b, "\t\tip saddr %s ip daddr %s accept\n", members, members)
		}
		fmt.Fprintf(&b, "\t\tip daddr %s drop\n", protected)
	}

	b.WriteString("\t}\n}\n")
	return b.String()
}

// join renders a non-empty nft set of addresses.
func join(ips []netip.Addr) string {
	strs := make([]string, len(ips))
	for i, ip := range ips {
		strs[i] = ip.String()
	}
	return "{ " + strings.Join(strs, ", ") + " }"
}
