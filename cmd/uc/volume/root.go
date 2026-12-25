package volume

import (
	"github.com/spf13/cobra"
)

func NewRootCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "volume",
		Aliases: []string{"vol", "v"},
		Short:   "Manage volumes in the cluster.",
	}
	cmd.AddCommand(
		NewCreateCommand(),
		NewExportCommand(),
		NewImportCommand(),
		NewInspectCommand(),
		NewListCommand(),
		NewRemoveCommand(),
	)
	return cmd
}
