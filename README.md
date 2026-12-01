# terraform-provider-secretbunker

An [OpenTofu](https://opentofu.org) provider that reads secrets from a
[secret-bunker-iroh](https://github.com/fables-for-robots/secret-bunker-iroh)
bunker. It has one ephemeral resource, `secretbunker_group`, which reads the
secrets of a group. Their values are kept in neither state nor plan.

It needs OpenTofu 1.11 or later.

## Usage

```hcl
terraform {
  required_providers {
    secretbunker = {
      source = "fables-for-robots/secretbunker"
    }
    cloudflare = {
      source = "cloudflare/cloudflare"
    }
  }
}

provider "secretbunker" {
  server = "5866666666666666666666666666666666666666666666666666666666666666"
}

ephemeral "secretbunker_group" "prod" {
  group = "prod"
}

provider "cloudflare" {
  api_token = ephemeral.secretbunker_group.prod.values["cloudflare-token"]
}
```

### The provider

| Argument   | Default                | Meaning |
|------------|------------------------|---------|
| `server`   | `SECRET_BUNKER_SERVER` | The bunker's EndpointId, or a replica's. |
| `addrs`    | none                   | Addresses (`ip:port`) to dial it at. Without any, it is found by its id: through n0's relays and discovery, and mDNS. |
| `key_file` | see below              | File that holds the iroh key to connect with. |

The key is the first of: `key_file`; the key itself in `SECRET_BUNKER_KEY`
(for CI); the file named by `SECRET_BUNKER_KEY_FILE`; the client key of the
secret-bunker-iroh CLI, `$XDG_DATA_HOME/secret-bunker-iroh/client.key` or
`~/.local/share/secret-bunker-iroh/client.key`. A key is never generated.

### `ephemeral "secretbunker_group"`

| Argument | Meaning |
|----------|---------|
| `group`  | The group to read. |
| `names`  | Optional: the secrets to read, each of which must exist. Without it, the whole group. |

| Attribute       | Meaning |
|-----------------|---------|
| `values`        | The secrets that are text (valid UTF-8), by name. |
| `values_base64` | All of the secrets, base64-encoded, by name. |

OpenTofu brings every string it handles to Unicode normal form C. A text that
is not in that form differs in `values`; `values_base64` has the bytes as they
are in the bunker.

A block fails as a whole when one of its secrets cannot be read. The bunker
does not tell a group that does not exist from one the key may not read, so
neither does the error.

### What ephemeral means

- OpenTofu takes ephemeral values in the configuration of providers, in
  write-only arguments, in provisioners, and in other ephemeral places. It
  refuses them in ordinary arguments, which go into the state.
- The secrets are read while planning and again while applying. The bunker, or
  a replica, has to be reachable both times, and a value that changes in
  between is a different one in each.

## A key for it

The provider's key needs only `read` on the group. Give it a key of its own:
two processes that are connected with one key at the same time compete for its
session at the relay.

```sh
# where tofu runs; prints the EndpointId
secret-bunker-iroh keygen-endpoint --out ~/.config/tofu-secretbunker/tofu.key

# as an admin of the bunker
secret-bunker-iroh client add-identity --name tofu --id <EndpointId>
secret-bunker-iroh client grant --group prod --identity tofu --perms r
```

```hcl
provider "secretbunker" {
  server   = "5866666666666666666666666666666666666666666666666666666666666666"
  key_file = pathexpand("~/.config/tofu-secretbunker/tofu.key")
}
```

`key_file` is the path of the file, not what is in it. A relative one starts
where tofu runs, and `~` needs `pathexpand`. Generate the key into a directory
of its own, as above: the CLI makes the directory private, and takes no bare
file name.

## Installing

`tofu init` gets the provider from the OpenTofu registry.

To work on the provider itself, build it and name its directory in a
`dev_overrides` entry of `~/.tofurc`. `tofu init` still asks the registry for
an overridden provider.

## Releasing

Push a tag `v1.2.3`. The release workflow builds and signs the files, and the
registry takes them from the GitHub release. A version that is in the registry
cannot be changed.

## Testing

```sh
cargo build --manifest-path ../secret-bunker-iroh/Cargo.toml
SECRET_BUNKER_BIN=$PWD/../secret-bunker-iroh/target/debug/secret-bunker-iroh go test ./...
```

Without `SECRET_BUNKER_BIN`, or without `tofu` in `PATH`, the end-to-end tests
are skipped.

## License

[AGPL-3.0-or-later](LICENSE).
