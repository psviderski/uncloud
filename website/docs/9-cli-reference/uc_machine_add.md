# uc machine add

Add a remote machine to a cluster.

## Synopsis

Add a new machine to an existing Uncloud cluster.

By default, it installs Docker and the Uncloud daemon on the machine over SSH unless --no-install
is specified, which assumes they are already installed and running.

Connection methods:
  [ssh://]user@host   - Use system 'ssh' command with full SSH config support (default, no prefix required)
  ssh+go://user@host  - Use Go's built-in SSH library

```
uc machine add [USER@]HOST[:PORT] [flags]
```

## Options

```
  -h, --help                     help for add
  -n, --name string              Assign a name to the machine. (default is the machine's hostname)
      --no-caddy                 Don't deploy Caddy reverse proxy service to the machine.
      --no-install               Skip installation of Docker and the Uncloud daemon on the machine. Assumes they're already installed and running.
      --no-public-ip-discovery   Disable external public IP discovery before initialisation. With --no-install, configure and restart the existing daemon (requires root or sudo).
      --public-ip string         Public IP address of the machine for ingress configuration. Use 'auto' for automatic detection, blank '' or 'none' to disable ingress on this machine, or specify an IP address. (default "auto")
  -i, --ssh-key string           Path to SSH private key for remote login (if not already added to SSH agent). (default "~/.ssh/id_ed25519")
      --version string           Version of the Uncloud daemon to install on the machine. [$UNCLOUD_DAEMON_VERSION] (default "latest")
      --wg-endpoint strings      WireGuard endpoint address that other machines in the cluster should use to establish WireGuard connections
                                 to this machine. This doesn't change the address/port WireGuard listens on the machine.
                                 Format: IP, IP:PORT, IPv6, or [IPv6]:PORT. Default port is the value of --wg-port if omitted.
                                 Multiple endpoints can be specified by repeating the flag or using a comma-separated list.
                                 Defaults to the auto-detected public and routable machine IPs.
      --wg-mtu int               MTU of the WireGuard network interface on the machine. (default auto-detects the optimal value)
      --wg-port int              UDP port WireGuard listens on for incoming connections from other machines. (default 51820)
  -y, --yes                      Auto-confirm prompts (e.g., resetting an already initialised machine).
                                 Should be explicitly set when running non-interactively, e.g., in CI/CD pipelines. [$UNCLOUD_AUTO_CONFIRM]
```

## Options inherited from parent commands

```
      --connect string          Connect to a remote cluster machine without using the Uncloud configuration file. [$UNCLOUD_CONNECT]
                                Format: [ssh://]user@host[:port], ssh+go://user@host[:port], tcp://host:port, or unix:///path/to/uncloud.sock
  -c, --context string          Name of the cluster context to use (default is the current context). [$UNCLOUD_CONTEXT]
      --uncloud-config string   Path to the Uncloud configuration file. [$UNCLOUD_CONFIG] (default "~/.config/uncloud/config.yaml")
```

## See also

* [uc machine](uc_machine.md)	 - Manage machines in the cluster.

