package main

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestPublicIPDiscoveryFlag(t *testing.T) {
	for _, tt := range []struct {
		name string
		env  string
		args []string
		want bool
	}{
		{name: "enabled by default"},
		{name: "disabled by flag", args: []string{"--no-public-ip-discovery"}, want: true},
		{name: "disabled by environment", env: "true", want: true},
		{name: "enabled by environment", env: "false"},
		{name: "flag overrides environment", env: "true", args: []string{"--no-public-ip-discovery=false"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("UNCLOUD_NO_PUBLIC_IP_DISCOVERY", tt.env)
			cmd := newRootCommand()
			cmd.RunE = func(cmd *cobra.Command, args []string) error {
				disabled, err := cmd.Flags().GetBool("no-public-ip-discovery")
				require.NoError(t, err)
				require.Equal(t, tt.want, disabled)
				return nil
			}
			cmd.SetArgs(tt.args)
			require.NoError(t, cmd.Execute())
		})
	}
}

func TestPublicIPDiscoveryInvalidEnvironment(t *testing.T) {
	t.Setenv("UNCLOUD_NO_PUBLIC_IP_DISCOVERY", "invalid")
	cmd := newRootCommand()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		t.Fatal("invalid configuration must be rejected before starting the daemon")
		return nil
	}
	cmd.SetArgs([]string{})
	require.ErrorContains(t, cmd.Execute(), "parse UNCLOUD_NO_PUBLIC_IP_DISCOVERY")
}
