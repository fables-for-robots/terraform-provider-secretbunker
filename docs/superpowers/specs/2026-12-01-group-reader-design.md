# secretbunker provider: read a group's secrets

Date: 2026-12-01
Status: approved 2026-12-01

## Intent

An OpenTofu provider that lets `.tf` code read the secrets of one
secret-bunker-iroh group. Asked for as: "for now, just reading secrets from a
given group should be enough".

## Goals, non-goals, anti-goals

- **Goal:** one ephemeral resource, `secretbunker_group`, that reads a group.
- **Non-goals (now):** writing secrets; groups, identities and grants; a data
  source; server aliases; registry publishing; signed epochs.
- **Anti-goal:** a secret value or the provider's key in state, in a plan file,
  in a log or in an error message.

## Constraints

- OpenTofu >= 1.11 (ephemeral resources).
- The key needs only `r` on the group. The bunker's uniform denial hides
  whether a group is missing or forbidden; the error says both are possible.
- Values are fetched at plan and again at apply, so the bunker (or a replica)
  must be reachable for both, and a value may change in between.

## Approaches

- **A. Ephemeral only — picked by the user.** Nothing reaches state or plan.
  Not accepted in ordinary resource arguments.
- **B. Data source only.** Works anywhere; every value lands in state, in
  plaintext unless state encryption is on.
- **C. Both.** Covers everything; the leaky option is one word away from the
  safe one.

A data source can be added later without breaking A.

## Interface

```hcl
terraform {
  required_providers {
    secretbunker = { source = "fables-for-robots/secretbunker" }
  }
}

provider "secretbunker" {
  server   = "1a984b…27b6"          # EndpointId; or SECRET_BUNKER_SERVER
  addrs    = ["192.0.2.10:4433"]    # optional: dial directly, no discovery
  key_file = "ci.key"               # optional
}

ephemeral "secretbunker_group" "prod" {
  group = "prod"
  names = ["cloudflare-token"]      # optional: default is the whole group
}

# ephemeral.secretbunker_group.prod.values["cloudflare-token"]
# ephemeral.secretbunker_group.prod.values_base64["tls-keystore"]
```

Everything from here down is my call unless marked otherwise.

- **Key:** `key_file`, else `SECRET_BUNKER_KEY` (the key itself, for CI), else
  `SECRET_BUNKER_KEY_FILE`, else the CLI's default `client.key` under
  `$XDG_DATA_HOME/secret-bunker-iroh` (or `~/.local/share/…`). A key is never
  generated: a missing one is an error naming where the provider looked. There
  is no `key` argument, so no key gets written into `.tf` files.
- **`values`:** map of name to text, only for values that are valid UTF-8.
  **`values_base64`:** map of name to base64, for every value. Both sensitive.
- **`names`:** at least one entry when set. A name that is not in the group is
  an error listing all the missing names. Without `names` an empty group gives
  empty maps.
- **All or nothing:** if any read fails, the block fails with no values. A
  secret deleted between listing and reading is such a failure.
- **Timeout:** one minute for a whole read, dial included.

## How it works

Go, `terraform-plugin-framework` (protocol 6), on `go-secret-bunker-iroh`.
Opening the ephemeral resource dials the bunker, sends `List`, sends a `Get`
per wanted secret (a few at a time), and closes the connection. Opens within a
provider process run one after another: two endpoints with the same key at the
same time compete for one relay session. The README says to give the provider
its own key for the same reason. A new endpoint for each read also keeps clear
of go-iroh 0.3.0's failure to reconnect to a restarted peer.

## Repository

`~/fables-for-robots/terraform-provider-secretbunker`: top-level packages (no
`internal/`), AGPL-3.0-or-later, nixos-26.05 flake with a dev shell (Go,
opentofu, gofmt/vet) and a gonixgo package. README covers local installation
through `dev_overrides`, the identity and grant setup, and the example above.
No GitHub repository is created and nothing is pushed without being asked.

## Tests

- Unit: key lookup order, text/base64 split, missing names, error wording.
- End to end (with `SECRET_BUNKER_BIN`, as in the Go client): the real Rust
  server and the real `tofu` binary. A read with `r` works for text and binary
  values; `names` filters; a missing name, a denied group and a missing key
  each give their error; after an apply, the state, a saved plan and the
  `TF_LOG=TRACE` log contain none of the secret values or the key.
- CI runs both on GitHub Actions, building the server as the Go client's does.

## Left to the builder

File layout, exact error wording, the number of concurrent reads.
