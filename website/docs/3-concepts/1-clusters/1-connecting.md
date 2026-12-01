# Connecting to a cluster

`uc` only needs to reach **one machine** to work with the entire cluster. That machine acts as an **entry point** and
forwards requests to other machines as needed.

`uc` stores **cluster contexts** and **connection details** in a [configuration file](../../7-cli-config-reference.md)
(default location is `~/.config/uncloud/config.yaml`).

When you initialise a new cluster with `uc machine init` or add a machine to an existing cluster with `uc machine add`,
they automatically save the SSH addresses of your machines to the config so you don't have to specify them every time.

## Cluster contexts

The [config file](../../7-cli-config-reference.md) organises connections into **contexts**. Each context represents a
cluster. It has a name and a list of connection details for the machines in that cluster.

A context is not the same thing as a cluster. It is your local view of a cluster: which machines you can connect through
and in what order to try them. Different people or environments may need to reach the same cluster in different ways.

You can also manually create multiple contexts for the same cluster. For example, one that connects through a machine
with a public IP when you're not in the office, and another that connects through a private machine on the office
network when you're on-site to reduce latency. You can switch between them depending on where you are.

### Managing contexts

Use these commands to manage the contexts in your config:

- [`uc ctx`](../../9-cli-reference/uc_ctx.md): Switch contexts using an interactive TUI
- [`uc ctx ls`](../../9-cli-reference/uc_ctx_ls.md): List all contexts and see which one is current
- [`uc ctx use`](../../9-cli-reference/uc_ctx_use.md): Switch the current context by name
- [`uc ctx conn`](../../9-cli-reference/uc_ctx_connection.md): Change the default connection for the current context
  using an interactive TUI

You can also set `x-context` in your Compose file to pin a specific context for deployments. See
[Deploy to a specific cluster context](../../4-guides/1-deployments/1-deploy-app.md#deploy-to-a-specific-cluster-context)
for details.

## Connection resolution

When you run a `uc` command, it determines which cluster to connect to using this priority:

1. If `--connect` is set, `uc` connects directly to that machine and ignores the config file entirely.
2. If `--context` is set, `uc` uses that context from the config.
3. Otherwise, `uc` uses `current_context` from the config.

Once the context is resolved, `uc` tries each connection in the context's `connections` list in order until one
succeeds.

## API socket access

The Uncloud daemon exposes the API through the Unix socket `/run/uncloud/api/uncloud.sock` on each machine. It restricts
access to the `root` user and members of the `uncloud` Linux group.

### User access

When `uc` connects to a machine over SSH, the SSH user must be either `root` or a member of the `uncloud` group.

In most cases you don't need to set this up manually. When you initialise or add a machine with a non-root user,
`uc machine init` and `uc machine add` automatically add that user to the `uncloud` group during installation.

If you want to connect with a different non-root user later, add them to the group on the machine:

```shell
sudo usermod -aG uncloud <username>
```

The group change only applies to new SSH sessions. If `uc` still fails with a permission denied error after adding the
user, close any long-running SSH connections to the machine (for example, SSH ControlMaster sessions) and try again.

The same requirement applies when running `uc` locally on a cluster machine with a `unix://` connection. The local user
must be `root` or a member of the `uncloud` group.

### Container access

If a container needs to talk to the Uncloud API over the socket, mount `/run/uncloud/api` as a read-only directory. Do
not mount the socket file directly. The directory mount lets the container see a replacement socket after the daemon
restarts.

:::warning Full cluster access

Mounting the Uncloud API socket gives the container the same cluster-wide privileges as a local `uc` client. A process
with access can manage workloads across the cluster and may be able to gain root access to cluster machines through the
workloads it creates. Treat the Uncloud API socket like the Docker socket. Only mount it into containers that you fully
trust.

:::

## Global flags and environment variables

These flags are available on every `uc` command. They can also be set with an environment variable. The flag takes
priority if both are set.

| Flag               | Environment variable | Description                                                       |
|--------------------|----------------------|-------------------------------------------------------------------|
| `--uncloud-config` | `UNCLOUD_CONFIG`     | Path to the config file                                           |
| `--context`        | `UNCLOUD_CONTEXT`    | Use a specific context instead of `current_context` in the config |
| `--connect`        | `UNCLOUD_CONNECT`    | Bypass the config file and connect directly                       |

### Connecting directly without a config

The `--connect` flag or `UNCLOUD_CONNECT` environment variable let you run one-off commands against a cluster without
using a config. This is useful for CI pipelines and scripts where you don't want to set up a config file.

It accepts these formats:

```shell
# System 'ssh' command with full SSH config support
uc --connect root@203.0.113.1 ls

# System 'ssh' command (explicit scheme, same as above)
uc --connect ssh://root@203.0.113.1 ls

# Go's built-in SSH library (no SSH config support, useful when the system ssh is not available)
uc --connect ssh+go://root@203.0.113.1 ls

# Direct connection to the Uncloud API over TCP (for advanced users with custom setups)
uc --connect tcp://[fdcc:4439:f545:3ca:5d17:66e5:7c96:40bd]:51000 ls

# Direct connection to the Uncloud API over a Unix socket (for running uc locally on a cluster machine)
uc --connect unix:///run/uncloud/api/uncloud.sock ls
```

:::info

Don't use `--connect` with `uc machine init`. `--connect` is for specifying or overriding the connection to an existing
cluster, but `uc machine init` creates a new one and writes the new cluster context to the config file. You can discard
the config when initialising a cluster with `--uncloud-config /dev/null` if you don't want to save it.

:::

## Disable public IP discovery

By default, the daemon queries external services to discover its public IP when you initialise a cluster or prepare a
machine to join one. For a LAN-only deployment, pass `--no-public-ip-discovery` when you initialise the cluster or add a
machine:

```bash
uc machine init user@192.168.1.10 --no-public-ip-discovery --no-dns --no-caddy --public-ip none --wg-endpoint 192.168.1.10
uc machine add user@192.168.1.11 --no-public-ip-discovery --no-caddy --public-ip none --wg-endpoint 192.168.1.11
```

The installer saves the setting in a systemd drop-in before starting the daemon. The setting persists across restarts
and upgrades. With `--no-install`, the CLI configures and restarts the existing daemon before initialisation. This requires
root or sudo access and cannot undo requests from earlier runs. The remote daemon must support
`UNCLOUD_NO_PUBLIC_IP_DISCOVERY`.

You can also configure the daemon directly.

Set `UNCLOUD_NO_PUBLIC_IP_DISCOVERY=true` in the daemon's environment, or start `uncloudd` with
`--no-public-ip-discovery`. With systemd, run `sudo systemctl edit uncloud` and add:

```ini
[Service]
Environment=UNCLOUD_NO_PUBLIC_IP_DISCOVERY=true
```

Then apply the setting:

```bash
sudo systemctl daemon-reload
sudo systemctl restart uncloud
```

The daemon still discovers local interface addresses for WireGuard. Use `--wg-endpoint` to select a LAN endpoint
explicitly, as shown above.

`--public-ip none` controls the advertised ingress address. It does not disable external discovery by itself.
An explicit `--public-ip` address is still honoured when discovery is disabled.

This setting only disables public IP discovery requests. Managed DNS, Hub connections, image downloads, and certificate
issuance have separate configuration. Use `--no-dns` when initialising a cluster to skip the managed DNS service.
