package netpolicy

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/internal/machine/caddyconfig"
	"github.com/psviderski/uncloud/internal/machine/network"
	"github.com/psviderski/uncloud/internal/machine/store"
)

const (
	// LabelAllow marks a container as protected: only the listed sources can open connections to it.
	// Value: comma-separated "<service>:<port>[/tcp|udp]" or "@machines:<port>[/tcp|udp]". Empty denies all.
	// Not under "uncloud." since users can't set labels with that prefix.
	LabelAllow = "netpolicy.allow"
	// MachinesSource allows the machine IPs (10.210.N.1) of every cluster machine.
	MachinesSource = "@machines"

	// containers without networks are on it, and it stays open to everyone unless they have a netpolicy label
	defaultNetwork = "default"

	table = "ip uncloud_netpolicy"
)

type Rule struct {
	From  string // service name, or "@machines"
	Proto string // "tcp" | "udp"
	Port  uint16
}

type Policy struct {
	Networks          map[string][]netip.Addr // network name -> container IPs across the cluster
	Members           map[string][]netip.Addr // service name -> container IPs across the cluster
	Machines          []netip.Addr            // 10.210.N.1 of each machine
	Caddy             []netip.Addr            // Caddy containers, let into every protected network for ingress
	ProtectedNetworks []netip.Addr            // local containers that joined named networks
	ProtectedLabels   map[netip.Addr]string   // local labelled container IP -> its service name
	Rules             map[string][]Rule       // service name -> allow rules from its netpolicy.allow label
}

// BuildPolicy turns cluster state into what this machine should enforce.
func BuildPolicy(machineID string, ctrs []store.ContainerRecord, machines []*pb.MachineInfo) (*Policy, []error) {
	p := &Policy{
		Networks:        map[string][]netip.Addr{},
		Members:         map[string][]netip.Addr{},
		ProtectedLabels: map[netip.Addr]string{},
		Rules:           map[string][]Rule{},
	}
	var warnings []error

	for _, m := range machines {
		subnet, err := m.GetNetwork().GetSubnet().ToPrefix()
		if err != nil {
			continue
		}
		p.Machines = append(p.Machines, network.MachineIP(subnet))
	}

	for _, cr := range ctrs {
		ctr := cr.Container
		ip := ctr.UncloudNetworkIP()
		name := ctr.ServiceName()
		if !ip.IsValid() || name == "" {
			continue
		}
		// hooks and unhealthy containers count too, e.g. a migration hook must reach its db
		p.Members[name] = append(p.Members[name], ip)
		if name == caddyconfig.CaddyServiceName {
			p.Caddy = append(p.Caddy, ip)
		}

		nets := ctr.ServiceSpec.Container.Networks
		if len(nets) == 0 {
			nets = []string{defaultNetwork}
		} else if cr.MachineID == machineID {
			p.ProtectedNetworks = append(p.ProtectedNetworks, ip)
		}
		for _, n := range nets {
			p.Networks[n] = append(p.Networks[n], ip)
		}

		allow, ok := ctr.Config.Labels[LabelAllow]
		if !ok || cr.MachineID != machineID {
			continue
		}
		p.ProtectedLabels[ip] = name
		// replicas of a service share the label, so parse it once
		if _, ok := p.Rules[name]; ok {
			continue
		}
		rules, errs := parseRules(allow)
		p.Rules[name] = rules
		for _, err := range errs {
			warnings = append(warnings, fmt.Errorf("service '%s': %w", name, err))
		}
	}

	// sorted so the same state always renders the same ruleset
	slices.SortFunc(p.Caddy, netip.Addr.Compare)
	slices.SortFunc(p.Machines, netip.Addr.Compare)
	slices.SortFunc(p.ProtectedNetworks, netip.Addr.Compare)
	for _, ips := range p.Networks {
		slices.SortFunc(ips, netip.Addr.Compare)
	}
	for _, ips := range p.Members {
		slices.SortFunc(ips, netip.Addr.Compare)
	}
	return p, warnings
}

// ProtectedCount returns the number of local containers with any network policy.
func (p *Policy) ProtectedCount() int {
	count := len(p.ProtectedNetworks)
	for ip := range p.ProtectedLabels {
		if !slices.Contains(p.ProtectedNetworks, ip) {
			count++
		}
	}
	return count
}

// invalid entries are skipped, so a typo denies rather than allows
func parseRules(value string) ([]Rule, []error) {
	rules := []Rule{}
	var errs []error
	for item := range strings.SplitSeq(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		from, portProto, _ := strings.Cut(item, ":")
		portStr, proto, hasProto := strings.Cut(portProto, "/")
		if !hasProto {
			proto = "tcp"
		}
		port, err := strconv.ParseUint(portStr, 10, 16)
		if from == "" || err != nil || port == 0 || (proto != "tcp" && proto != "udp") {
			errs = append(errs, fmt.Errorf("invalid rule '%s', want '<service>:<port>[/tcp|udp]'", item))
			continue
		}
		rules = append(rules, Rule{From: from, Proto: proto, Port: uint16(port)})
	}
	return rules, errs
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

	if len(p.ProtectedNetworks) > 0 {
		protected := join(p.ProtectedNetworks)
		if len(p.Caddy) > 0 {
			fmt.Fprintf(&b, "\t\tip saddr %s ip daddr %s accept\n", join(p.Caddy), protected)
		}
		for _, name := range slices.Sorted(maps.Keys(p.Networks)) {
			members := p.Networks[name]
			var destinations []netip.Addr
			for _, ip := range p.ProtectedNetworks {
				if slices.Contains(members, ip) {
					destinations = append(destinations, ip)
				}
			}
			if len(destinations) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\t\tip saddr %s ip daddr %s accept\n", join(members), join(destinations))
		}
	}

	for _, ip := range slices.SortedFunc(maps.Keys(p.ProtectedLabels), netip.Addr.Compare) {
		for _, r := range p.Rules[p.ProtectedLabels[ip]] {
			srcs := p.Members[r.From]
			if r.From == MachinesSource {
				srcs = p.Machines
			}
			// `ip saddr { }` is a syntax error and would fail the whole script
			if len(srcs) == 0 {
				continue
			}
			fmt.Fprintf(&b, "\t\tip daddr %s ip saddr %s %s dport %d accept\n",
				ip, join(srcs), r.Proto, r.Port)
		}
	}

	protected := map[netip.Addr]struct{}{}
	for _, ip := range p.ProtectedNetworks {
		protected[ip] = struct{}{}
	}
	for ip := range p.ProtectedLabels {
		protected[ip] = struct{}{}
	}
	if len(protected) > 0 {
		fmt.Fprintf(&b, "\t\tip daddr %s drop\n",
			join(slices.SortedFunc(maps.Keys(protected), netip.Addr.Compare)))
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
