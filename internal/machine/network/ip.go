package network

import (
	"crypto/rand"
	"fmt"
	"net"
	"net/netip"

	"github.com/psviderski/uncloud/internal/secret"
)

// MachineIP returns the IP address of the machine which is the first address in the subnet.
func MachineIP(subnet netip.Prefix) netip.Addr {
	return subnet.Masked().Addr().Next()
}

// ManagementIP returns the IPv6 address of a peer derived from the first 14 bytes of its public key.
// This address always starts with fdcc: and is intended for cluster management traffic.
func ManagementIP(publicKey secret.Secret) netip.Addr {
	bytes := [16]byte{0xfd, 0xcc}
	copy(bytes[2:], publicKey[:14])
	return netip.AddrFrom16(bytes)
}

// Subnet6Bits is the size of the IPv6 subnet allocated to every machine for its containers when IPv6 is enabled
// for the cluster. A /64 is what Docker and most IPv6 tooling expect for a single L2 segment.
const Subnet6Bits = 64

// ManagementNetwork is the IPv6 range the management IPs of all machines and users are derived from.
// See ManagementIP.
var ManagementNetwork = netip.MustParsePrefix("fdcc::/16")

// NewRandomULANetwork generates a random IPv6 unique local address (ULA) /48 network as described in RFC 4193:
// the fd00::/8 prefix followed by a random 40-bit global ID. The result never overlaps with ManagementNetwork.
func NewRandomULANetwork() (netip.Prefix, error) {
	for {
		bytes := [16]byte{0xfd}
		if _, err := rand.Read(bytes[1:6]); err != nil {
			return netip.Prefix{}, fmt.Errorf("generate random IPv6 global ID: %w", err)
		}
		prefix := netip.PrefixFrom(netip.AddrFrom16(bytes), 48)
		if !ManagementNetwork.Overlaps(prefix) {
			return prefix, nil
		}
	}
}

// ValidateNetwork6 checks that the prefix can be used as the cluster IPv6 network machine subnets (/64)
// are allocated from.
func ValidateNetwork6(prefix netip.Prefix) error {
	if !prefix.IsValid() {
		return fmt.Errorf("invalid IPv6 network")
	}
	if !prefix.Addr().Is6() || prefix.Addr().Is4In6() {
		return fmt.Errorf("'%s' is not an IPv6 network", prefix)
	}
	if prefix.Bits() == 0 || prefix.Bits() > Subnet6Bits {
		return fmt.Errorf("IPv6 network '%s' must have a prefix length between /1 and /%d "+
			"to allocate a /%d subnet for every machine", prefix, Subnet6Bits, Subnet6Bits)
	}
	if prefix.Overlaps(ManagementNetwork) {
		return fmt.Errorf("IPv6 network '%s' overlaps with the network '%s' reserved for cluster management traffic",
			prefix, ManagementNetwork)
	}
	if addr := prefix.Addr(); addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsLoopback() ||
		addr.IsUnspecified() {
		return fmt.Errorf("IPv6 network '%s' must be a unique local (ULA) or global unicast range", prefix)
	}
	return nil
}

func prefixToIPNet(prefix netip.Prefix) net.IPNet {
	return net.IPNet{
		IP:   prefix.Addr().AsSlice(),
		Mask: net.CIDRMask(prefix.Bits(), prefix.Addr().BitLen()),
	}
}

// ipNetToPrefix returns a netip.Prefix from the net.IPNet type. If ipNet is invalid, ok is false.
// Based on https://github.com/tailscale/tailscale/blob/main/net/netaddr/netaddr.go
func ipNetToPrefix(ipNet net.IPNet) (netip.Prefix, error) {
	ip, ok := netip.AddrFromSlice(ipNet.IP)
	if !ok {
		return netip.Prefix{}, fmt.Errorf("invalid IP network")
	}
	ip = ip.Unmap()

	if l := len(ipNet.Mask); l != net.IPv4len && l != net.IPv6len {
		return netip.Prefix{}, fmt.Errorf("invalid IP network mask length: %d", l)
	}

	ones, bits := ipNet.Mask.Size()
	if ones == 0 && bits == 0 {
		return netip.Prefix{}, fmt.Errorf("non-contiguous IP network mask")
	}

	return netip.PrefixFrom(ip, ones), nil
}

func addrToSingleIPPrefix(addr netip.Addr) (netip.Prefix, error) {
	if !addr.IsValid() {
		return netip.Prefix{}, fmt.Errorf("invalid IP address")
	}
	bits := 32
	if addr.Is6() {
		bits = 128
	}
	return addr.Prefix(bits)
}
