---
page_title: "secretbunker_group ephemeral resource"
description: |-
  Reads the secrets of a group.
---

# secretbunker_group (ephemeral)

Reads the secrets of a group. The provider's key needs `read` on it.

```hcl
ephemeral "secretbunker_group" "prod" {
  group = "prod"
}
```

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

## What ephemeral means

- OpenTofu takes ephemeral values in the configuration of providers, in
  write-only arguments, in provisioners, and in other ephemeral places. It
  refuses them in ordinary arguments, which go into the state.
- The secrets are read while planning and again while applying. The bunker, or
  a replica, has to be reachable both times, and a value that changes in
  between is a different one in each.
