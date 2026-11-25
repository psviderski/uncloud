package hub

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/docker/compose/v2/pkg/progress"
	"github.com/psviderski/uncloud/api/pb"
	cliprogress "github.com/psviderski/uncloud/internal/cli/progress"
	"github.com/psviderski/uncloud/pkg/client"
)

// tunnelTimeout is how long to wait for the tunnel of each machine to open or close.
const tunnelTimeout = time.Minute

// waitTunnels waits for the tunnels from all machines to Hub to open or close and reports the progress of each
// machine to the progress writer from ctx. Machines that are down are reported as failed without waiting. It returns
// an error that lists the machines whose tunnels didn't open or close, or the ctx error if ctx is cancelled.
func waitTunnels(
	ctx context.Context, c *client.Client, machines []*pb.MachineMember, opts client.WaitHubTunnelOptions,
) error {
	waitCtx, cancel := context.WithTimeout(ctx, tunnelTimeout)
	defer cancel()

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed []string
	)
	pw := progress.ContextWriter(ctx)
	for _, m := range machines {
		// A machine that is down can't report its tunnel, and a wait for it would only time out.
		if m.State == pb.MachineMember_DOWN {
			pw.Event(progress.ErrorMessageEvent(cliprogress.HubTunnelEventID(m.Machine.Name), "Machine is down"))
			mu.Lock()
			failed = append(failed, m.Machine.Name)
			mu.Unlock()
			continue
		}

		wg.Go(func() {
			if err := c.WaitHubTunnel(waitCtx, m.Machine.Name, opts); err != nil {
				mu.Lock()
				failed = append(failed, m.Machine.Name)
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	// Report cancellation as is rather than as tunnel failures.
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	if len(failed) > 0 {
		action := "open"
		if opts.Close {
			action = "close"
		}
		slices.Sort(failed)
		return fmt.Errorf("tunnels to Hub didn't %s on machines: %s", action, strings.Join(failed, ", "))
	}
	return nil
}
