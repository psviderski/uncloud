package netpolicy

import "context"

// Apply is a no-op on Darwin, there's no nftables.
func Apply(ctx context.Context, ruleset string) error {
	return nil
}
