package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/psviderski/uncloud/internal/cli/tui"
	"github.com/psviderski/uncloud/internal/daemon"
	"github.com/psviderski/uncloud/internal/log"
	"github.com/psviderski/uncloud/internal/machine"
	"github.com/psviderski/uncloud/internal/metrics"
	"github.com/psviderski/uncloud/internal/version"
	"github.com/spf13/cobra"
)

func main() {
	logger := slog.New(log.NewSlogTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}))
	slog.SetDefault(logger)

	cmd := newRootCommand()

	metrics.Version.WithLabelValues(version.String()).Set(1)

	// ctx is canceled when the daemon command is interrupted.
	ctx, cancel := context.WithCancel(context.Background())

	// Handle interrupt signals and cancel the context.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigs
		slog.Info("Received signal, stopping daemon.", "signal", sig)
		cancel()
	}()

	cobra.CheckErr(cmd.ExecuteContext(ctx))
}

func newRootCommand() *cobra.Command {
	var dataDir string
	var disablePublicIPDiscovery bool
	cmd := &cobra.Command{
		Use:           "uncloudd",
		Short:         "Uncloud machine daemon.",
		Long:          "Uncloud machine daemon.\n" + tui.URLStyle.Render(version.WebsiteURL),
		SilenceUsage:  true,
		SilenceErrors: true,
		PreRunE: func(cmd *cobra.Command, args []string) error {
			if value := os.Getenv("UNCLOUD_NO_PUBLIC_IP_DISCOVERY"); value != "" &&
				!cmd.Flags().Changed("no-public-ip-discovery") {
				if err := cmd.Flags().Set("no-public-ip-discovery", value); err != nil {
					return fmt.Errorf("parse UNCLOUD_NO_PUBLIC_IP_DISCOVERY: %w", err)
				}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := daemon.New(dataDir, disablePublicIPDiscovery)
			if err != nil {
				return err
			}
			if err = d.Run(cmd.Context()); err == nil {
				slog.Info("Daemon stopped.")
			}
			return err
		},
	}
	cmd.PersistentFlags().StringVarP(&dataDir, "data-dir", "d", machine.DefaultDataDir,
		"Directory for storing persistent machine state.")
	cmd.Flags().BoolVar(&disablePublicIPDiscovery, "no-public-ip-discovery", false,
		"Disable requests to external public IP discovery services. [$UNCLOUD_NO_PUBLIC_IP_DISCOVERY]")
	_ = cmd.MarkFlagDirname("data-dir")

	cmd.AddCommand(newDialStdioCommand())
	cmd.AddCommand(newVersionCommand())

	return cmd
}
