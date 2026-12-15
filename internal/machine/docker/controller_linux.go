package docker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strconv"

	"github.com/containerd/errdefs"
	dockercontainer "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	dnetwork "github.com/docker/docker/api/types/network"
	"github.com/docker/docker/libnetwork/iptables"
	"github.com/psviderski/uncloud/internal/machine/dns"
	"github.com/psviderski/uncloud/internal/machine/firewall"
	"github.com/psviderski/uncloud/internal/machine/network"
	"github.com/psviderski/uncloud/pkg/api"
)

// driverMTUOption is the Docker bridge network option that sets the MTU on the bridge and on each container's
// interface attached to the network. It is immutable, so changing it requires recreating the network.
const driverMTUOption = "com.docker.network.driver.mtu"

// EnsureUncloudNetwork creates the Docker bridge network NetworkName with the provided machine subnet, optional
// IPv6 subnet, and MTU if it doesn't exist. The subnets and MTU are immutable Docker network options, so if
// the existing network has a different IPv4 subnet it is removed and recreated. If it has a different IPv6 subnet
// or MTU, it is recreated only when no containers are attached (otherwise the change is deferred with a warning
// to avoid disrupting running services).
// It also configures iptables to allow container access from the WireGuard network.
// The zero subnet6 means IPv6 is not managed by Uncloud: the network is created with the Docker daemon defaults
// (IPv4-only unless configured otherwise) and the IPv6 configuration of an existing network is left untouched.
func (c *Controller) EnsureUncloudNetwork(
	ctx context.Context, subnet, subnet6 netip.Prefix, mtu int, dnsServer netip.Addr,
) error {
	// Ensure the Docker network 'uncloud' is created with the correct subnets and MTU.
	needsCreation := false
	mtuStr := strconv.Itoa(mtu)
	// currentSubnet6 is the IPv6 subnet the Docker network is actually configured with. It may differ from
	// subnet6 if the network couldn't be recreated because it's in use.
	currentSubnet6 := subnet6

	nw, err := c.client.NetworkInspect(ctx, NetworkName, dnetwork.InspectOptions{})
	if err != nil {
		if !errdefs.IsNotFound(err) {
			return fmt.Errorf("inspect Docker network '%s': %w", NetworkName, err)
		}
		needsCreation = true
	} else if nwSubnet, nwSubnet6 := networkSubnets(nw); nwSubnet != subnet {
		// Remove the Docker network if the subnet is different.
		// It could be a leftover from a previous incomplete cleanup.
		slog.Info(
			"Removing Docker network with old subnet.", "name", NetworkName, "subnet", nwSubnet,
		)
		// Delete the iptables rules for the old IPv6 subnet as they are not reconciled by configureIptables.
		if nwSubnet6.IsValid() && nwSubnet6 != subnet6 {
			if err = cleanupIp6tables(bridgeName(nw), nwSubnet6); err != nil {
				slog.Warn("Failed to clean up ip6tables rules for old Docker network.", "err", err)
			}
		}
		if err = c.client.NetworkRemove(ctx, NetworkName); err != nil {
			// It can still fail if the network is in use by a container. Leave it to the user to resolve the issue.
			return fmt.Errorf("remove Docker network '%s': %w", NetworkName, err)
		}
		needsCreation = true
	} else if (subnet6.IsValid() && nwSubnet6 != subnet6) || nw.Options[driverMTUOption] != mtuStr {
		// The IPv6 subnet or MTU changed. Recreating the network is the only way to apply them, which is only
		// possible when no containers are attached. Don't disrupt running services. Defer the change with
		// a warning otherwise.
		if len(nw.Containers) == 0 {
			slog.Info("Recreating Docker network to apply new IPv6 subnet or MTU.",
				"name", NetworkName, "subnet6", subnet6.String(), "mtu", mtu)
			if nwSubnet6.IsValid() && nwSubnet6 != subnet6 {
				if err = cleanupIp6tables(bridgeName(nw), nwSubnet6); err != nil {
					slog.Warn("Failed to clean up ip6tables rules for old Docker network.", "err", err)
				}
			}
			if err = c.client.NetworkRemove(ctx, NetworkName); err != nil {
				return fmt.Errorf("remove Docker network '%s': %w", NetworkName, err)
			}
			needsCreation = true
		} else {
			if nwSubnet6 != subnet6 {
				// Don't configure ip6tables for the subnet the network isn't configured with yet.
				currentSubnet6 = netip.Prefix{}
			}
			slog.Warn("New IPv6 subnet or WireGuard MTU can't be applied to the Docker network because it must be "+
				"recreated but it's in use by the running service containers. You can either remove all service "+
				"containers on the machine and restart the daemon (uncloud.service). Or disconnect them from "+
				"the network (docker network disconnect), restart the daemon, and reconnect them back "+
				"(docker network connect) without removing them.",
				"name", NetworkName,
				"current_subnet6", nwSubnet6.String(), "desired_subnet6", subnet6.String(),
				"current_mtu", nw.Options[driverMTUOption], "desired_mtu", mtu,
				"containers", len(nw.Containers))
		}
	}

	if needsCreation {
		ipamConfig := []dnetwork.IPAMConfig{
			{
				Subnet: subnet.String(),
			},
		}
		// Leave EnableIPv6 unset (the Docker daemon default) unless IPv6 is enabled for the cluster.
		var enableIPv6Opt *bool
		enableIPv6 := subnet6.IsValid()
		if enableIPv6 {
			enableIPv6Opt = &enableIPv6
			// Docker assigns the first address in the subnet to the bridge as the gateway for containers.
			ipamConfig = append(ipamConfig, dnetwork.IPAMConfig{
				Subnet: subnet6.String(),
			})
		}

		if _, err = c.client.NetworkCreate(
			ctx, NetworkName, dnetwork.CreateOptions{
				Driver:     "bridge",
				Scope:      "local",
				EnableIPv6: enableIPv6Opt,
				IPAM: &dnetwork.IPAM{
					Config: ipamConfig,
				},
				Labels: map[string]string{
					api.LabelManaged: "",
				},
				Options: map[string]string{
					// Starting with Docker 28.2.0 (https://github.com/moby/moby/pull/49832), we have to explicitly
					// allow direct routing from the WireGuard interface to the bridge network.
					"com.docker.network.bridge.trusted_host_interfaces": network.WireGuardInterfaceName,
					// Match the container interfaces' MTU to the WireGuard interface so cross-machine container
					// traffic is right-sized for the tunnel.
					driverMTUOption: mtuStr,
				},
			},
		); err != nil {
			if enableIPv6 {
				return fmt.Errorf("create Docker network '%s' with IPv6 subnet %s (make sure IPv6 is not disabled "+
					"in the kernel and the Docker daemon): %w", NetworkName, subnet6, err)
			}
			return fmt.Errorf("create Docker network '%s': %w", NetworkName, err)
		}
		if enableIPv6 {
			slog.Info("Docker network created.",
				"name", NetworkName, "subnet", subnet.String(), "subnet6", subnet6.String(), "mtu", mtu)
		} else {
			slog.Info("Docker network created.", "name", NetworkName, "subnet", subnet.String(), "mtu", mtu)
		}

		if nw, err = c.client.NetworkInspect(ctx, NetworkName, dnetwork.InspectOptions{}); err != nil {
			return fmt.Errorf("inspect Docker network '%s': %w", NetworkName, err)
		}
	}

	// Configure iptables to allow WireGuard network to access containers. The Docker daemon should have already
	// created the DOCKER-USER chain at this point.
	// TODO: check if this works when firewalld used instead of raw iptables. The Docker daemon has a different
	//  code path for firewalld.
	if err = configureIptables(bridgeName(nw), subnet, dnsServer); err != nil {
		return fmt.Errorf("configure iptables for Docker network '%s': %w", NetworkName, err)
	}
	if currentSubnet6.IsValid() {
		if err = configureIp6tables(bridgeName(nw), currentSubnet6); err != nil {
			return fmt.Errorf("configure ip6tables for Docker network '%s': %w", NetworkName, err)
		}
	}

	return nil
}

// bridgeName returns the name of the Linux bridge interface Docker creates for the network.
// Bridge name doesn't seem to be documented but this is the source code where it is generated:
// https://github.com/moby/moby/blob/v27.2.1/libnetwork/drivers/bridge/bridge_linux.go#L664
func bridgeName(nw dnetwork.Inspect) string {
	return "br-" + nw.ID[:12]
}

// networkSubnets returns the IPv4 and IPv6 subnets the Docker network is configured with. A zero prefix is returned
// for an address family that's not configured.
func networkSubnets(nw dnetwork.Inspect) (subnet, subnet6 netip.Prefix) {
	for _, cfg := range nw.IPAM.Config {
		prefix, err := netip.ParsePrefix(cfg.Subnet)
		if err != nil {
			continue
		}
		if prefix.Addr().Is4() {
			if !subnet.IsValid() {
				subnet = prefix
			}
		} else if !subnet6.IsValid() {
			subnet6 = prefix
		}
	}
	return subnet, subnet6
}

// configureIptables configures iptables rules for the uncloud Docker network.
func configureIptables(bridgeName string, subnet netip.Prefix, dnsServer netip.Addr) error {
	ipt := iptables.GetIptable(iptables.IPv4)
	// Allow traffic from other machines and their containers through the WG mesh to the Uncloud containers
	// on the machine.
	wgRule := []string{
		"--in-interface", network.WireGuardInterfaceName,
		"--out-interface", bridgeName,
		"-j", "ACCEPT",
	}
	if err := ipt.ProgramRule(iptables.Filter, firewall.DockerUserChain, iptables.Insert, wgRule); err != nil {
		return fmt.Errorf("insert iptables rule: %w", err)
	}

	// Allow DNS queries from Uncloud containers to the embedded DNS server.
	for _, proto := range []string{"udp", "tcp"} {
		dnsRule := []string{
			"--in-interface", bridgeName,
			"--dst", dnsServer.String(),
			"--protocol", proto,
			"--dport", strconv.Itoa(dns.Port),
			"-j", "ACCEPT",
		}
		if err := ipt.ProgramRule(iptables.Filter, firewall.UncloudInputChain, iptables.Insert, dnsRule); err != nil {
			return fmt.Errorf("insert iptables rule: %w", err)
		}
	}

	// Skip masquerading for the container traffic going from the uncloud Docker network through the WG mesh.
	// https://uncloud.run/blog/connect-docker-containers-across-hosts-wireguard#step-3-configure-ip-routing
	skipMasqueradeRule := []string{
		"--src", subnet.String(),
		"--out-interface", network.WireGuardInterfaceName,
		"-j", "RETURN",
	}
	// Delete and reinsert the rule to ensure it's at the top of the POSTROUTING chain before the MASQUERADE rule
	// added by Docker: POSTROUTING -s 10.210.X.0/24 ! -o br-XXX -j MASQUERADE
	if err := ipt.ProgramRule(iptables.Nat, "POSTROUTING", iptables.Delete, skipMasqueradeRule); err != nil {
		return fmt.Errorf("delete iptables rule: %w", err)
	}
	if err := ipt.ProgramRule(iptables.Nat, "POSTROUTING", iptables.Insert, skipMasqueradeRule); err != nil {
		return fmt.Errorf("insert iptables rule: %w", err)
	}

	return nil
}

// ip6tablesWGRule returns the ip6tables rule that allows traffic from the WireGuard network to the Docker bridge.
func ip6tablesWGRule(bridgeName string) []string {
	return []string{
		"--in-interface", network.WireGuardInterfaceName,
		"--out-interface", bridgeName,
		"-j", "ACCEPT",
	}
}

// ip6tablesSkipMasqueradeRule returns the ip6tables rule that skips masquerading for the container IPv6 traffic
// going from the uncloud Docker network through the WG mesh.
func ip6tablesSkipMasqueradeRule(subnet6 netip.Prefix) []string {
	return []string{
		"--src", subnet6.String(),
		"--out-interface", network.WireGuardInterfaceName,
		"-j", "RETURN",
	}
}

// configureIp6tables configures ip6tables rules for the IPv6 subnet of the uncloud Docker network. They mirror
// the IPv4 rules in configureIptables except for the DNS rules as the embedded DNS server listens only on
// the machine IPv4 address which is reachable from dual-stack containers.
func configureIp6tables(bridgeName string, subnet6 netip.Prefix) error {
	ipt := iptables.GetIptable(iptables.IPv6)
	// The Docker daemon manages ip6tables by default since 27.0. When it doesn't, there are no Docker rules
	// filtering or masquerading the IPv6 container traffic we need to make exceptions for.
	if !ipt.ExistChain(firewall.DockerUserChain, iptables.Filter) {
		slog.Warn("ip6tables chain is missing, skipping ip6tables configuration for the Docker network. "+
			"Make sure the Docker daemon is version 27.0+ and manages ip6tables (\"ip6tables\": true) for IPv6 "+
			"networking between machines to work as expected.", "chain", firewall.DockerUserChain)
		return nil
	}

	// Allow traffic from other machines and their containers through the WG mesh to the Uncloud containers
	// on the machine.
	if err := ipt.ProgramRule(
		iptables.Filter, firewall.DockerUserChain, iptables.Insert, ip6tablesWGRule(bridgeName),
	); err != nil {
		return fmt.Errorf("insert ip6tables rule: %w", err)
	}

	// Delete and reinsert the rule to ensure it's at the top of the POSTROUTING chain before the MASQUERADE rule
	// added by Docker: POSTROUTING -s fdXX:XXXX:XXXX:N::/64 ! -o br-XXX -j MASQUERADE
	skipMasqueradeRule := ip6tablesSkipMasqueradeRule(subnet6)
	if err := ipt.ProgramRule(iptables.Nat, "POSTROUTING", iptables.Delete, skipMasqueradeRule); err != nil {
		return fmt.Errorf("delete ip6tables rule: %w", err)
	}
	if err := ipt.ProgramRule(iptables.Nat, "POSTROUTING", iptables.Insert, skipMasqueradeRule); err != nil {
		return fmt.Errorf("insert ip6tables rule: %w", err)
	}

	return nil
}

// cleanupIptables deletes the iptables rules for the uncloud Docker network.
func cleanupIptables(bridgeName string, subnet netip.Prefix) error {
	ipt := iptables.GetIptable(iptables.IPv4)
	// Delete the rule allowing traffic from the WireGuard network to the Docker bridge.
	wgRule := []string{
		"--in-interface", network.WireGuardInterfaceName,
		"--out-interface", bridgeName,
		"-j", "ACCEPT",
	}
	if err := ipt.ProgramRule(iptables.Filter, firewall.DockerUserChain, iptables.Delete, wgRule); err != nil {
		return fmt.Errorf("delete iptables rule: %w", err)
	}

	// Delete the rule that skips masquerading for the container traffic going from the uncloud Docker network
	// through the WG mesh.
	skipMasqueradeRule := []string{
		"--src", subnet.String(),
		"--out-interface", network.WireGuardInterfaceName,
		"-j", "RETURN",
	}
	if err := ipt.ProgramRule(iptables.Nat, "POSTROUTING", iptables.Delete, skipMasqueradeRule); err != nil {
		return fmt.Errorf("delete iptables rule: %w", err)
	}

	// Rules in uncloud-owned chains will be automatically cleaned up by the machine cleanup.

	return nil
}

// cleanupIp6tables deletes the ip6tables rules for the IPv6 subnet of the uncloud Docker network.
func cleanupIp6tables(bridgeName string, subnet6 netip.Prefix) error {
	ipt := iptables.GetIptable(iptables.IPv6)
	if !ipt.ExistChain(firewall.DockerUserChain, iptables.Filter) {
		// The rules haven't been configured. See configureIp6tables.
		return nil
	}

	if err := ipt.ProgramRule(
		iptables.Filter, firewall.DockerUserChain, iptables.Delete, ip6tablesWGRule(bridgeName),
	); err != nil {
		return fmt.Errorf("delete ip6tables rule: %w", err)
	}
	if err := ipt.ProgramRule(
		iptables.Nat, "POSTROUTING", iptables.Delete, ip6tablesSkipMasqueradeRule(subnet6),
	); err != nil {
		return fmt.Errorf("delete ip6tables rule: %w", err)
	}

	return nil
}

// Cleanup removes all uncloud-managed containers and the uncloud Docker network.
func (c *Controller) Cleanup() error {
	ctx := context.Background()
	var errs []error

	// Remove uncloud-managed Docker containers.
	containers, err := c.client.ContainerList(ctx, dockercontainer.ListOptions{
		All: true, // Include stopped containers.
		Filters: filters.NewArgs(
			filters.Arg("label", api.LabelManaged),
		),
	})
	if err != nil {
		errs = append(errs, fmt.Errorf("list uncloud-managed Docker containers: %w", err))
	} else if len(containers) > 0 {
		slog.Info("Removing uncloud-managed Docker containers.", "count", len(containers))
		removed := 0

		for _, ctr := range containers {
			err = c.client.ContainerStop(ctx, ctr.ID, dockercontainer.StopOptions{})
			if err != nil && !errdefs.IsNotFound(err) {
				errs = append(errs, fmt.Errorf("stop container '%s': %w", ctr.ID, err))
			}

			err = c.client.ContainerRemove(ctx, ctr.ID, dockercontainer.RemoveOptions{
				// Remove anonymous volumes created by the container.
				RemoveVolumes: true,
			})
			if err == nil {
				removed++
			} else if !errdefs.IsNotFound(err) {
				errs = append(errs, fmt.Errorf("remove container '%s': %w", ctr.ID, err))
			}
		}
		slog.Info("Removed uncloud-managed Docker containers.", "count", removed)
	}

	// Remove the uncloud Docker network and related iptables rules.
	nw, err := c.client.NetworkInspect(ctx, NetworkName, dnetwork.InspectOptions{})
	if err == nil {
		bridge := bridgeName(nw)
		subnet, subnet6 := networkSubnets(nw)

		if subnet.IsValid() {
			if err = cleanupIptables(bridge, subnet); err != nil {
				errs = append(errs, fmt.Errorf("cleanup iptables for Docker network '%s': %w", NetworkName, err))
			} else {
				slog.Info("Cleaned up iptables rules for Docker network.", "name", NetworkName, "bridge", bridge)
			}
		}
		if subnet6.IsValid() {
			if err = cleanupIp6tables(bridge, subnet6); err != nil {
				errs = append(errs, fmt.Errorf("cleanup ip6tables for Docker network '%s': %w", NetworkName, err))
			} else {
				slog.Info("Cleaned up ip6tables rules for Docker network.", "name", NetworkName, "bridge", bridge)
			}
		}

		if err = c.client.NetworkRemove(ctx, NetworkName); err == nil {
			slog.Info("Docker network removed.", "name", NetworkName)
		} else if !errdefs.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("remove Docker network '%s': %w", NetworkName, err))
		}
	} else if !errdefs.IsNotFound(err) {
		errs = append(errs, fmt.Errorf("inspect Docker network '%s': %w", NetworkName, err))
	}

	return errors.Join(errs...)
}
