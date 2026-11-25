package hub

import (
	"context"
	"errors"
	"fmt"

	"github.com/docker/compose/v2/pkg/progress"
	"github.com/psviderski/uncloud/internal/cli"
	"github.com/psviderski/uncloud/pkg/api"
	"github.com/psviderski/uncloud/pkg/client"
	"github.com/spf13/cobra"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func NewDisconnectCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "disconnect",
		Short: "Disconnect the cluster from Uncloud Hub.",
		Long: `Disconnect the cluster from Uncloud Hub.

Every machine of the cluster then closes its tunnel to Hub including machines that are offline
once they come back.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			uncli := cmd.Context().Value("cli").(*cli.CLI)
			return disconnect(cmd.Context(), uncli)
		},
	}
	return cmd
}

func disconnect(ctx context.Context, uncli *cli.CLI) error {
	clusterClient, err := uncli.ConnectCluster(ctx)
	if err != nil {
		return fmt.Errorf("connect to cluster: %w", err)
	}
	defer clusterClient.Close()

	conn, err := clusterClient.DisconnectHub(ctx)
	if err != nil {
		if errors.Is(err, api.ErrNotFound) {
			return errors.New("cluster is not connected to Hub")
		}
		st := status.Convert(err)
		if st.Code() == codes.Unimplemented {
			return errors.New(st.Message())
		}
		return fmt.Errorf("disconnect cluster from Hub: %s", st.Message())
	}
	fmt.Printf("Cluster disconnected from Hub at %s (cluster ID: %s).\n", conn.Endpoint, conn.ClusterId)

	machines, err := clusterClient.ListMachines(ctx, nil)
	if err != nil {
		return fmt.Errorf("list machines: %w", err)
	}

	err = progress.RunWithTitle(ctx, func(ctx context.Context) error {
		return waitTunnels(ctx, clusterClient, machines, client.WaitHubTunnelOptions{
			ClusterID: conn.ClusterId,
			Close:     true,
		})
	}, uncli.ProgressOut(), "Closing tunnels to Hub")
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return fmt.Errorf("%w. The machines will close tunnels in the background", err)
	}

	return nil
}
