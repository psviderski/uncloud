package netpolicy

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/psviderski/uncloud/internal/machine/store"
)

const (
	// re-apply even without changes, in case something wiped the ruleset
	periodicReconcileInterval = 30 * time.Second
	retryInterval             = time.Second
	// batch bursts of changes into one apply
	debounceInterval = 200 * time.Millisecond
)

type Controller struct {
	machineId   string
	store       *store.Store
	log         *slog.Logger
	lastRuleset string
}

func NewController(machineId string, store *store.Store) *Controller {
	return &Controller{
		machineId: machineId,
		store:     store,
		log:       slog.With("component", "netpolicy-controller"),
	}
}

func (c *Controller) Run(ctx context.Context) error {
	// Initial snapshot is ignored
	_, ctrChanges, err := c.store.SubscribeContainers(ctx)
	if err != nil {
		return fmt.Errorf("subscribe to container changes: %w", err)
	}
	_, machineChanges, err := c.store.SubscribeMachines(ctx)
	if err != nil {
		return fmt.Errorf("subscribe to machine changes: %w", err)
	}
	c.log.Info("Subscribed to container and machine changes for the network policy")

	periodic := time.NewTicker(periodicReconcileInterval)
	defer periodic.Stop()

	// block the timer if its nil
	var debounceC, retryC <-chan time.Time

	run := func(force, logFailure bool) {
		if err := c.reconcile(ctx, force); err != nil {
			if logFailure {
				c.log.Error("Failed to apply network policy, will retry.", "err", err)
			}
			retryC = time.After(retryInterval)
			return
		}
		retryC = nil
	}

	run(true, true)

	for {
		select {
		case _, ok := <-ctrChanges:
			if !ok {
				return fmt.Errorf("subscription to container changes in cluster store failed")
			}
			// start debounce on first change
			if debounceC == nil {
				debounceC = time.After(debounceInterval)
			}
		case _, ok := <-machineChanges:
			if !ok {
				return fmt.Errorf("subscription to machine changes in cluster store failed")
			}
			// start debounce on first change
			if debounceC == nil {
				debounceC = time.After(debounceInterval)
			}
		case <-debounceC:
			debounceC = nil
			run(false, true)
		case <-periodic.C:
			run(true, true)
		case <-retryC:
			// don't log retries, periodic run logs every 30s
			run(false, false)
		case <-ctx.Done():
			return nil
		}
	}
}

// skips apply if ruleset didn't change, unless forced
func (c *Controller) reconcile(ctx context.Context, force bool) error {
	ctrs, err := c.store.ListContainers(ctx, store.ListOptions{})
	if err != nil {
		return fmt.Errorf("list containers: %w", err)
	}
	machines, err := c.store.ListMachines(ctx)
	if err != nil {
		return fmt.Errorf("list machines: %w", err)
	}

	policy, warnings := BuildPolicy(c.machineId, ctrs, machines)
	ruleset := Render(policy)

	changed := ruleset != c.lastRuleset
	if !changed && !force {
		return nil
	}

	if err := Apply(ctx, ruleset); err != nil {
		return fmt.Errorf("apply nftables ruleset: %w", err)
	}
	c.lastRuleset = ruleset

	// only log on change so periodic applies don't spam
	if changed {
		for _, w := range warnings {
			c.log.Warn("Ignoring invalid network policy label.", "err", w)
		}
		c.log.Info("Applied network policy.", "protected_containers", policy.ProtectedCount())
	}
	return nil
}
