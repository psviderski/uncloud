package machine

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/docker/compose/v2/pkg/progress"
	"github.com/psviderski/uncloud/api/pb"
	"github.com/psviderski/uncloud/cmd/uc/caddy"
	"github.com/psviderski/uncloud/cmd/uc/dns"
	"github.com/psviderski/uncloud/internal/cli"
	"github.com/psviderski/uncloud/internal/cli/config"
	"github.com/psviderski/uncloud/internal/cli/tui"
	"github.com/psviderski/uncloud/internal/machine/cluster"
	"github.com/psviderski/uncloud/internal/machine/network"
	"github.com/psviderski/uncloud/pkg/client"
	"github.com/spf13/cobra"
)

type initOptions struct {
	context     string
	dnsEndpoint string
	ipv6        bool
	ipv6Network string
	name        string
	network     string
	noCaddy     bool
	noDNS       bool
	noInstall   bool
	publicIP    string
	sshKey      string
	version     string
	wgEndpoints []string
	wgPort      int
	wgMTU       int
	yes         bool
}

func NewInitCommand() *cobra.Command {
	opts := initOptions{}
	cmd := &cobra.Command{
		Use:   "init [schema://]USER@HOST[:PORT]",
		Short: "Initialise a new cluster with a remote machine as the first member.",
		Long: `Initialise a new cluster by setting up a remote machine as the first member.
This command creates a new context in your Uncloud config to manage the cluster.

By default, it installs Docker and the Uncloud daemon on the machine over SSH unless --no-install
is specified, which assumes they are already installed and running.

Connection methods:
  [ssh://]user@host   - Use system 'ssh' command with full SSH config support (default, no prefix required)
  ssh+go://user@host  - Use Go's built-in SSH library`,
		Example: `  # Initialise a new cluster with default settings.
  uc machine init root@<your-server-ip>

  # Initialise with a context name 'prod' in the Uncloud config (~/.config/uncloud/config.yaml) and machine name 'vps1'.
  uc machine init root@<your-server-ip> -c prod -n vps1

  # Initialise with a non-root user and custom SSH port and key.
  uc machine init ubuntu@<your-server-ip>:2222 -i ~/.ssh/mykey

  # Initialise a dual-stack cluster: containers get an IPv6 address in addition to IPv4 from a randomly generated
  # private (ULA) IPv6 network. Use --ipv6-network to provide your own IPv6 network instead.
  uc machine init root@<your-server-ip> --ipv6

  # Initialise without Caddy (no reverse proxy) and without an automatically managed domain name (xxxxxx.uncld.dev).
  # You can deploy Caddy with 'uc caddy deploy' and reserve a domain with 'uc dns reserve' later.
  uc machine init root@<your-server-ip> --no-caddy --no-dns`,
		// TODO: support initialising a cluster on the local machine.
		Args: cobra.MaximumNArgs(1),
		PreRunE: func(cmd *cobra.Command, args []string) error {
			cli.BindEnvToFlag(cmd, "yes", "UNCLOUD_AUTO_CONFIRM")
			cli.BindEnvToFlag(cmd, "version", "UNCLOUD_DAEMON_VERSION")
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			uncli := cmd.Context().Value("cli").(*cli.CLI)

			var remoteMachine *cli.RemoteMachine
			if len(args) > 0 {
				// Determine connection mode and strip scheme.
				destination := args[0]
				useSSHGo := strings.HasPrefix(destination, "ssh+go://")
				destination = strings.TrimPrefix(destination, "ssh+go://")
				destination = strings.TrimPrefix(destination, "ssh+cli://")
				destination = strings.TrimPrefix(destination, "ssh://")

				user, host, port, err := config.SSHDestination(destination).Parse()
				if err != nil {
					return fmt.Errorf("parse remote machine: %w", err)
				}
				remoteMachine = &cli.RemoteMachine{
					User:     user,
					Host:     host,
					Port:     port,
					KeyPath:  opts.sshKey,
					UseSSHGo: useSSHGo,
				}
			}

			return initCluster(cmd.Context(), uncli, remoteMachine, opts)
		},
	}

	cmd.Flags().StringVarP(
		&opts.context, "context", "c", cli.DefaultContextName,
		"Name of the new context to be created in the Uncloud config to manage the cluster.",
	)
	cmd.Flags().StringVar(&opts.dnsEndpoint, "dns-endpoint", dns.DefaultUncloudDNSAPIEndpoint,
		"API endpoint for the Uncloud DNS service.")
	cmd.Flags().BoolVar(
		&opts.ipv6, "ipv6", false,
		"Enable IPv6 for machines and services in addition to IPv4 (dual-stack). Every machine is allocated "+
			"a /64 IPv6 subnet\nand service containers get both an IPv4 and IPv6 address. "+
			"Requires Docker 27.0+ and IPv6 enabled in the kernel on all machines.\n"+
			"Can't be changed after the cluster is initialised.",
	)
	cmd.Flags().StringVar(
		&opts.ipv6Network, "ipv6-network", "",
		"IPv6 network CIDR (/64 or larger) to use for machines and services. Implies --ipv6.\n"+
			"(default is a randomly generated unique local (ULA) fdXX:XXXX:XXXX::/48 network)",
	)
	cmd.Flags().StringVarP(
		&opts.name, "name", "n", "",
		"Assign a name to the machine. (default is the machine's hostname)",
	)
	cmd.Flags().StringVar(
		&opts.network, "network", cluster.DefaultNetwork.String(),
		"IPv4 network CIDR to use for machines and services.",
	)
	cmd.Flags().BoolVar(
		&opts.noCaddy, "no-caddy", false,
		"Don't deploy Caddy reverse proxy service to the machine. You can deploy it later with 'uc caddy deploy'.",
	)
	cmd.Flags().BoolVar(
		&opts.noDNS, "no-dns", false,
		"Don't reserve a cluster domain in Uncloud DNS. You can reserve it later with 'uc dns reserve'.",
	)
	cmd.Flags().BoolVar(
		&opts.noInstall, "no-install", false,
		"Skip installation of Docker and the Uncloud daemon on the machine. "+
			"Assumes they're already installed and running.",
	)
	cmd.Flags().StringVar(
		&opts.publicIP, "public-ip", "auto",
		"Public IP address of the machine for ingress configuration. Use 'auto' for automatic detection, "+
			fmt.Sprintf("blank '' or '%s' to disable ingress on this machine, or specify an IP address.", PublicIPNone),
	)
	cmd.Flags().StringVarP(
		&opts.sshKey, "ssh-key", "i", "",
		fmt.Sprintf("Path to SSH private key for remote login (if not already added to SSH agent). (default %q)",
			cli.DefaultSSHKeyPath),
	)
	cmd.Flags().StringVar(
		&opts.version, "version", "latest",
		"Version of the Uncloud daemon to install on the machine. [$UNCLOUD_DAEMON_VERSION]",
	)
	cmd.Flags().StringSliceVar(
		&opts.wgEndpoints, "wg-endpoint", nil,
		"WireGuard endpoint address that other machines in the cluster should use to establish "+
			"WireGuard connections\n"+
			"to this machine. This doesn't change the address/port WireGuard listens on the machine.\n"+
			"Format: IP, IP:PORT, IPv6, or [IPv6]:PORT. Default port is the value of --wg-port if omitted.\n"+
			"Multiple endpoints can be specified by repeating the flag or using a comma-separated list.\n"+
			"Defaults to the auto-detected public and routable machine IPs.",
	)
	cmd.Flags().IntVar(
		&opts.wgMTU, "wg-mtu", 0,
		"MTU of the WireGuard network interface on the machine. (default auto-detects the optimal value)",
	)
	cmd.Flags().IntVar(
		&opts.wgPort, "wg-port", network.DefaultWireGuardPort,
		"UDP port WireGuard listens on for incoming connections from other machines.",
	)
	cmd.Flags().BoolVarP(&opts.yes, "yes", "y", false,
		"Auto-confirm prompts (e.g., resetting an already initialised machine).\n"+
			"Should be explicitly set when running non-interactively, e.g., in CI/CD pipelines. [$UNCLOUD_AUTO_CONFIRM]")

	return cmd
}

func initCluster(ctx context.Context, uncli *cli.CLI, remoteMachine *cli.RemoteMachine, opts initOptions) error {
	if uncli.Config == nil {
		// Config is nil when connecting directly to a remote machine (--connect) without using Uncloud config
		// or when being logged in on a machine and using the uncloud socket directly.
		return fmt.Errorf(
			"do not use --connect when initialising a new cluster: --connect is for overriding the connection " +
				"to an existing cluster, but 'machine init' creates a new one and writes the new cluster context " +
				"to the Uncloud config file (--uncloud-config), when logged in on a cluster machine, 'machine init' " +
				"is not supported")
	}

	netPrefix, err := netip.ParsePrefix(opts.network)
	if err != nil {
		return fmt.Errorf("parse network CIDR: %w", err)
	}

	// IPv6 is opt-in. The zero prefix means the cluster is IPv4-only.
	var netPrefix6 netip.Prefix
	if opts.ipv6Network != "" {
		if netPrefix6, err = netip.ParsePrefix(opts.ipv6Network); err != nil {
			return fmt.Errorf("parse IPv6 network CIDR (--ipv6-network): %w", err)
		}
		if err = network.ValidateNetwork6(netPrefix6); err != nil {
			return fmt.Errorf("invalid IPv6 network (--ipv6-network): %w", err)
		}
		netPrefix6 = netPrefix6.Masked()
	} else if opts.ipv6 {
		if netPrefix6, err = network.NewRandomULANetwork(); err != nil {
			return fmt.Errorf("generate IPv6 network: %w", err)
		}
	}

	var publicIP *netip.Addr
	switch opts.publicIP {
	case "auto":
		publicIP = &netip.Addr{}
	case "", PublicIPNone:
		publicIP = nil
	default:
		ip, err := netip.ParseAddr(opts.publicIP)
		if err != nil {
			return fmt.Errorf("parse public IP: %w", err)
		}
		publicIP = &ip
	}
	if opts.wgPort < 1 || opts.wgPort > 65535 {
		return fmt.Errorf("invalid WireGuard port %d: must be between 1 and 65535", opts.wgPort)
	}
	if opts.wgMTU != 0 && (opts.wgMTU < network.MinWireGuardMTU || opts.wgMTU > 65535) {
		return fmt.Errorf("invalid WireGuard MTU %d: must be 0 (auto-detect) or between %d and 65535",
			opts.wgMTU, network.MinWireGuardMTU)
	}
	initOpts := cli.InitClusterOptions{
		Context:       opts.context,
		MachineName:   opts.name,
		Network:       netPrefix,
		Network6:      netPrefix6,
		PublicIP:      publicIP,
		RemoteMachine: remoteMachine,
		SkipInstall:   opts.noInstall,
		Version:       opts.version,
		WireguardMTU:  opts.wgMTU,
		WireguardPort: opts.wgPort,
		AutoConfirm:   opts.yes,
	}
	if len(opts.wgEndpoints) > 0 {
		expanded := cli.ExpandCommaSeparatedValues(opts.wgEndpoints)
		endpoints, err := cli.ParseWireGuardEndpoints(expanded, uint16(opts.wgPort))
		if err != nil {
			return fmt.Errorf("parse WireGuard endpoint (--wg-endpoint): %w", err)
		}
		initOpts.WireguardEndpoints = endpoints
	}

	clusterClient, err := uncli.InitCluster(ctx, initOpts)
	if err != nil {
		return err
	}
	defer clusterClient.Close()

	// Since the cluster API needs a few moments to become ready after cluster initialisation,
	// we keep the user informed during this wait. We wait here even if no Caddy or DNS is requested
	// as the cluster needs to be ready so that commands such as 'uc machine ls' work immediately after init.
	err = tui.RunSpinner(ctx, "Waiting for the cluster to be ready...", func(ctx context.Context) error {
		return clusterClient.WaitClusterReady(ctx, 1*time.Minute)
	})
	if err != nil {
		return fmt.Errorf("wait for cluster to be ready: %w", err)
	}
	fmt.Println("Cluster is ready.")

	if opts.noCaddy && opts.noDNS {
		return nil
	}

	fmt.Println()

	if !opts.noDNS {
		domain, err := clusterClient.ReserveDomain(ctx, &pb.ReserveDomainRequest{Endpoint: opts.dnsEndpoint})
		if err != nil {
			return fmt.Errorf("reserve cluster domain in Uncloud DNS: %w", err)
		}
		fmt.Printf("Reserved cluster domain: %s\n", domain.Name)
	}

	if !opts.noCaddy {
		d, err := clusterClient.Caddy.NewDeployment(ctx, client.CaddyDeploymentOptions{})
		if err != nil {
			return fmt.Errorf("create caddy deployment: %w", err)
		}

		err = progress.RunWithTitle(ctx, func(ctx context.Context) error {
			if _, err = d.Run(ctx); err != nil {
				return fmt.Errorf("deploy caddy: %w", err)
			}
			return nil
		}, uncli.ProgressOut(), fmt.Sprintf("Deploying service %s", d.Spec.Name))
		if err != nil {
			return err
		}

		fmt.Println()
		return caddy.UpdateDomainRecords(ctx, clusterClient, uncli.ProgressOut())
	}

	return nil
}
