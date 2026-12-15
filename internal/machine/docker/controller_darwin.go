//go:build darwin

package docker

import (
	"context"
	"fmt"
	"net/netip"
)

// EnsureUncloudNetwork is a stub for Darwin.
func (c *Controller) EnsureUncloudNetwork(
	ctx context.Context, subnet, subnet6 netip.Prefix, mtu int, dnsServer netip.Addr,
) error {
	return fmt.Errorf("not supported on Darwin")
}

// Cleanup is a stub for Darwin.
func (c *Controller) Cleanup() error {
	return fmt.Errorf("not supported on Darwin")
}
