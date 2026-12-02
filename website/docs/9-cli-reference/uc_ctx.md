# uc ctx

Switch between different cluster contexts. Contains subcommands to manage contexts.

## Synopsis

Switch between different cluster contexts.

A single argument that is not a subcommand, switch to the context with that name, without arguments you
can select a context interactively.

```
uc ctx [CONTEXT] [flags]
```

## Examples

```
  # Interactively pick a context.
  uc ctx

  # Switch directly to the context "prod".
  uc ctx prod

  # List contexts.
  uc ctx ls
```

## Options

```
  -h, --help   help for ctx
```

## Options inherited from parent commands

```
      --connect string          Connect to a remote cluster machine without using the Uncloud configuration file. [$UNCLOUD_CONNECT]
                                Format: [ssh://]user@host[:port], ssh+go://user@host[:port], tcp://host:port, or unix:///path/to/uncloud.sock
  -c, --context string          Name of the cluster context to use (default is the current context). [$UNCLOUD_CONTEXT]
      --uncloud-config string   Path to the Uncloud configuration file. [$UNCLOUD_CONFIG] (default "~/.config/uncloud/config.yaml")
```

## See also

* [uc](uc.md)	 - A CLI tool for managing Uncloud resources such as machines, services, and volumes.
* [uc ctx connection](uc_ctx_connection.md)	 - Choose a new default connection for the current context.
* [uc ctx ls](uc_ctx_ls.md)	 - List available cluster contexts.
* [uc ctx show](uc_ctx_show.md)	 - Show current cluster context.
* [uc ctx use](uc_ctx_use.md)	 - Switch to a different cluster context.

