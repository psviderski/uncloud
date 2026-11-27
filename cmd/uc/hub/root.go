package hub

import (
	"fmt"

	"github.com/psviderski/uncloud/internal/version"
	"github.com/spf13/cobra"
)

func NewRootCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hub",
		Short: "Manage the cluster connection to Uncloud Hub.",
		Long: fmt.Sprintf(`Manage the cluster connection to Uncloud Hub (%s/hub).

Every machine of a connected cluster opens a tunnel to Hub. Hub uses the tunnels to read information about
the cluster and its resources. It can't change anything in the cluster or read secrets and environment variables.`,
			version.WebsiteURL),
		// Hide the commands until Hub is released.
		Hidden: true,
	}
	cmd.AddCommand(
		NewConnectCommand(),
		NewDisconnectCommand(),
		NewStatusCommand(),
	)

	return cmd
}
