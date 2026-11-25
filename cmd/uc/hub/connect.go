package hub

import (
	"context"
	"errors"
	"fmt"

	"github.com/docker/compose/v2/pkg/progress"
	"github.com/psviderski/uncloud/internal/cli"
	"github.com/psviderski/uncloud/pkg/client"
	"github.com/spf13/cobra"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type connectOptions struct {
	endpoint string
	token    string
}

func NewConnectCommand() *cobra.Command {
	opts := connectOptions{}

	cmd := &cobra.Command{
		Use:   "connect",
		Short: "Connect the cluster to Uncloud Hub.",
		Long: `Connect the cluster to Uncloud Hub with a connection token issued in the Hub web app.
The token works only once and only for a short time. Every machine of the cluster then opens
a tunnel to Hub, including machines added to the cluster later.

Hub uses the tunnels to read information about the cluster and its resources. It can't change anything
in the cluster or read secrets and environment variables.`,
		Example: "  uc hub connect --token TOKEN",
		Args:    cobra.NoArgs,
		PreRun: func(cmd *cobra.Command, args []string) {
			cli.BindEnvToFlag(cmd, "token", "UNCLOUD_HUB_TOKEN")
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			uncli := cmd.Context().Value("cli").(*cli.CLI)
			return connect(cmd.Context(), uncli, opts)
		},
	}

	cmd.Flags().StringVar(&opts.token, "token", "",
		"Connection token issued in the Hub web app. [$UNCLOUD_HUB_TOKEN]")
	cmd.Flags().StringVar(&opts.endpoint, "endpoint", client.DefaultHubEndpoint, "API endpoint of Uncloud Hub.")
	_ = cmd.MarkFlagRequired("token")

	return cmd
}

func connect(ctx context.Context, uncli *cli.CLI, opts connectOptions) error {
	clusterClient, err := uncli.ConnectCluster(ctx)
	if err != nil {
		return fmt.Errorf("connect to cluster: %w", err)
	}
	defer clusterClient.Close()

	conn, err := clusterClient.ConnectHub(ctx, opts.token, client.ConnectHubOptions{Endpoint: opts.endpoint})
	if err != nil {
		st := status.Convert(err)
		switch st.Code() {
		case codes.Unimplemented:
			return errors.New(st.Message())
		case codes.AlreadyExists:
			return fmt.Errorf("%s. Run 'uc hub disconnect' first to connect it again", st.Message())
		}
		return fmt.Errorf("connect cluster to Hub at %s: %s", opts.endpoint, st.Message())
	}
	fmt.Printf("Cluster connected to Hub at %s (cluster ID: %s).\n", conn.Endpoint, conn.ClusterId)

	machines, err := clusterClient.ListMachines(ctx, nil)
	if err != nil {
		return fmt.Errorf("list machines: %w", err)
	}

	err = progress.RunWithTitle(ctx, func(ctx context.Context) error {
		return waitTunnels(ctx, clusterClient, machines, client.WaitHubTunnelOptions{ClusterID: conn.ClusterId})
	}, uncli.ProgressOut(), "Opening tunnels to Hub")
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return fmt.Errorf("%w. The machines will keep trying to open tunnels in the background", err)
	}

	return nil
}
