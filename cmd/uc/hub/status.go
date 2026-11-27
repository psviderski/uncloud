package hub

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/docker/go-units"
	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/internal/cli"
	"github.com/psviderski/uncloud/internal/cli/tui"
	"github.com/psviderski/uncloud/pkg/api"
	"github.com/spf13/cobra"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// statusTimeout is how long to wait for the machines to report their tunnels.
const statusTimeout = 10 * time.Second

func NewStatusCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the status of the cluster connection and machine tunnels to Uncloud Hub.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			uncli := cmd.Context().Value("cli").(*cli.CLI)
			return printStatus(cmd.Context(), uncli)
		},
	}
	return cmd
}

func printStatus(ctx context.Context, uncli *cli.CLI) error {
	clusterClient, err := uncli.ConnectCluster(ctx)
	if err != nil {
		return fmt.Errorf("connect to cluster: %w", err)
	}
	defer clusterClient.Close()

	conn, err := clusterClient.InspectHubConnection(ctx)
	if err != nil {
		if errors.Is(err, api.ErrNotFound) {
			fmt.Println("Cluster is not connected to Hub.")
			return nil
		}
		st := status.Convert(err)
		if st.Code() == codes.Unimplemented {
			return errors.New(st.Message())
		}
		return fmt.Errorf("inspect Hub connection: %w", err)
	}

	var (
		machines   api.MachineMembersList
		tunnels    []*pb.HubTunnel
		tunnelErrs []error
	)
	err = tui.RunSpinner(ctx, "Checking tunnels to Hub...", func(ctx context.Context) error {
		var err error
		if machines, err = clusterClient.ListMachines(ctx, nil); err != nil {
			return fmt.Errorf("list machines: %w", err)
		}
		slices.SortFunc(machines, func(a, b *pb.MachineMember) int {
			return strings.Compare(a.Machine.Name, b.Machine.Name)
		})

		tunnels = make([]*pb.HubTunnel, len(machines))
		tunnelErrs = make([]error, len(machines))
		inspectCtx, cancel := context.WithTimeout(ctx, statusTimeout)
		defer cancel()

		var wg sync.WaitGroup
		for i, m := range machines {
			// A machine that is down can't report its tunnel, and a request to it would only time out.
			if m.State == pb.MachineMember_DOWN {
				continue
			}
			wg.Go(func() {
				tunnels[i], tunnelErrs[i] = clusterClient.InspectHubTunnel(inspectCtx, m.Machine.Id)
			})
		}
		wg.Wait()

		// Report cancellation as is rather than as tunnel errors.
		return ctx.Err()
	})
	if err != nil {
		return err
	}

	fmt.Printf("Hub endpoint:  %s\n", conn.Endpoint)
	fmt.Printf("Cluster ID:    %s\n", conn.ClusterId)
	fmt.Printf("Connected:     %s ago\n", units.HumanDuration(time.Since(conn.CreatedAt.AsTime())))
	fmt.Println()

	t := tui.NewTable()
	t.Headers("MACHINE", "TUNNEL", "SINCE", "ERROR")
	for i, m := range machines {
		tun, tunErr := tunnels[i], tunnelErrs[i]
		state, since, lastErr := "Unknown", "-", ""

		switch {
		case m.State == pb.MachineMember_DOWN:
			state = tui.Red.Render("Machine down")
		case status.Code(tunErr) == codes.DeadlineExceeded:
			lastErr = "no response from machine"
		case status.Code(tunErr) == codes.Unimplemented:
			state, lastErr = "Unsupported", "upgrade machine daemon"
		case tunErr != nil:
			lastErr = status.Convert(tunErr).Message()
		// The machine hasn't received the current cluster connection yet.
		case tun.ClusterId != conn.ClusterId:
			state = tui.Yellow.Render("Not synced")
		default:
			if tun.Since != nil {
				since = units.HumanDuration(time.Since(tun.Since.AsTime())) + " ago"
			}

			switch tun.State {
			case pb.HubTunnel_CONNECTED:
				state = tui.Green.Render("Connected")
			case pb.HubTunnel_CONNECTING:
				state = tui.Yellow.Render("Connecting")
			case pb.HubTunnel_RETRYING:
				state = "Retrying"
				if retryIn := time.Until(tun.RetryAt.AsTime()).Round(time.Second); retryIn > 0 {
					state = fmt.Sprintf("Retrying in %s", retryIn)
				}
				// The last error is kept after the tunnel opens again, so it's only current when the machine
				// retries or fails.
				state, lastErr = tui.Yellow.Render(state), tun.LastError
			case pb.HubTunnel_FAILED:
				state, lastErr = tui.Red.Render("Failed"), tun.LastError
			}
		}

		t.Row(m.Machine.Name, state, since, lastErr)
	}
	lipgloss.Println(t)

	return nil
}
