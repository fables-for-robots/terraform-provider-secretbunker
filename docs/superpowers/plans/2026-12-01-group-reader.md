# Group Reader Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An OpenTofu provider with one ephemeral resource that reads the secrets of a secret-bunker-iroh group.

**Architecture:** Package `bunker` finds the key and reads a group through a small interface that `*secretbunker.Client` satisfies. Package `provider` maps that onto terraform-plugin-framework. `main.go` serves it. Package `e2e` drives the real server and the real `tofu`.

**Tech Stack:** Go 1.26, terraform-plugin-framework v1.19.0, go-secret-bunker-iroh v0.1.0, go-iroh v0.3.0, OpenTofu 1.11.

**Spec:** `docs/superpowers/specs/2026-12-01-group-reader-design.md`

## Global Constraints

- OpenTofu >= 1.11; provider address `fables-for-robots/secretbunker`.
- No `internal/` packages; AGPL-3.0-or-later; nixos-26.05; gonixgo v0.2.0.
- No secret value or key in state, plan, log or error text.
- Key order: `key_file`, `SECRET_BUNKER_KEY`, `SECRET_BUNKER_KEY_FILE`, `$XDG_DATA_HOME/secret-bunker-iroh/client.key` (else `~/.local/share/…`). Never generated.
- One minute per read, dial included. Reads in a process run one after another.
- No GitHub repository, no push. Remove built binaries when done.

## Review Focus

- A malformed key (in a file or in `SECRET_BUNKER_KEY`): an error that does not repeat the key. Task 1.
- An environment variable set to the empty string: the same as unset. Task 1.
- A malformed or missing `server`: an error on the attribute, before any dial. Task 3.
- Two group blocks in one configuration, one key: both succeed. Task 4.
- A bunker that cannot be reached: an error within the timeout, not a hang. Task 4.

---

### Task 1: Finding the key

**Files:** Create `go.mod`, `LICENSE` (copy of the Go client's), `.gitignore`, `bunker/key.go`; Test `bunker/key_test.go`

**Interfaces:** Produces `func FindKey(keyFile string, getenv func(string) string) (key.SecretKey, error)`

- [ ] **Step 1: Failing tests** in `bunker/key_test.go`: 
  - `TestFindKeyOrder`: with all four sources holding different keys, removing them one at a time gives the next one in the order above.
  - `TestFindKeyEmptyVariableIsUnset`: `SECRET_BUNKER_KEY=""` falls to the next source.
  - `TestFindKeyTrimsWhitespace`: a key file ending in `"\n"` parses.
  - `TestFindKeyMissing`: no source: error contains the default path, `key_file`, `SECRET_BUNKER_KEY` and `SECRET_BUNKER_KEY_FILE`, and no file was created.
  - `TestFindKeyNamedFileMissing`: a missing `key_file` is an error, though the default exists.
  - `TestFindKeyMalformedIsNotRepeated`: for file and variable, with content `"zz-not-a-key-zz"`: error, not containing that content.
- [ ] **Step 2:** `go test ./bunker` fails: `undefined: FindKey`.
- [ ] **Step 3:** Implement `FindKey`. A parse error names the source only; the parser's own error is not wrapped.
- [ ] **Step 4:** `go test ./bunker` passes.
- [ ] **Step 5:** Commit.

### Task 2: Reading a group

**Files:** Create `bunker/read.go`; Test `bunker/read_test.go`

**Interfaces:** Produces

```go
type Source interface {
	List(ctx context.Context, group string) (secretbunker.Names, error)
	Get(ctx context.Context, group, name string) (secretbunker.Secret, error)
}
func ReadGroup(ctx context.Context, src Source, group string, names []string) (map[string][]byte, error)

type Config struct { Server string; Addrs []string; Key key.SecretKey }
type Reader struct{ /* Config, mutex */ }
func NewReader(cfg Config) *Reader
func (r *Reader) Read(ctx context.Context, group string, names []string) (map[string][]byte, error)
```

- [ ] **Step 1: Failing tests** with a fake `Source`:
  - whole group with nil `names`; only the named secrets otherwise; an empty group gives an empty non-nil map.
  - names `{"a","x","y"}` of a group holding `a`: error names both `x` and `y`, and no `Get` was sent.
  - duplicate names: each read once.
  - `List` giving `ErrDenied`: `errors.Is(err, secretbunker.ErrDenied)`, and the text says the group may not exist or the key may lack read.
  - one `Get` failing: error names that secret, map is nil, and no value appears in the text.
  - never more than 8 `Get`s at a time, for a group of 50.
- [ ] **Step 2:** `go test ./bunker` fails: `undefined: ReadGroup`.
- [ ] **Step 3:** Implement both. `Read` takes the mutex, then starts the one-minute timeout, dials, calls `ReadGroup`, closes the client.
- [ ] **Step 4:** `go test -race ./bunker` passes.
- [ ] **Step 5:** Commit.

### Task 3: The provider

**Files:** Create `provider/provider.go`, `provider/group.go`, `main.go`; Test `provider/provider_test.go`, `provider/group_test.go`

**Interfaces:** Consumes `FindKey`, `Config`, `NewReader`, `Reader.Read`. Produces `func New(version string) func() provider.Provider`; `func split(values map[string][]byte) (text, base64 map[string]string)`.

- [ ] **Step 1: Failing tests:**
  - `TestSchemasAreValid`: the provider schema and the group schema pass `ValidateImplementation`; `values` and `values_base64` are computed and sensitive.
  - `TestSplit`: `"hi"` is in both maps; `{0xff,0x00}` is only in base64, as `/wA=`.
  - `TestConfigureServer`: no `server` and no `SECRET_BUNKER_SERVER`: error on attribute `server`; `server = "nope"`: error on `server`; an `addrs` entry `"nope"`: error on `addrs`; the variable is used when the argument is null.
  - `TestConfigureUnknownServer`: unknown `server` gives no error and no resource data; `Open` without data gives an error that says the provider's configuration is not known yet.
- [ ] **Step 2:** `go test ./provider` fails to build.
- [ ] **Step 3:** Implement. `names` has a size-at-least-one check; `group` must not be empty. The provider sets `EphemeralResourceData` only. `main.go` serves `registry.opentofu.org/fables-for-robots/secretbunker` with a `-debug` flag and `var version = "dev"`.
- [ ] **Step 4:** `go vet ./... && go test ./...` passes.
- [ ] **Step 5:** Commit.

### Task 4: End to end

**Files:** Create `e2e/e2e_test.go`, `flake.nix`, `.envrc`

**Interfaces:** Consumes the built program through `dev_overrides` in a `TF_CLI_CONFIG_FILE` for the test. Skips unless `SECRET_BUNKER_BIN` is set and `tofu` is in `PATH`.

Values reach the assertions without reaching state through `terraform_data` with a `local-exec` provisioner that writes `jsonencode` of the two maps, taken from its `environment`, to a file.

- [ ] **Step 1: Tests**, one server with group `g` holding `text` (`sentinel-text-value`) and `bin` (`{0xff,0x00,0x01}`), and group `other`; the reader key has `r` on `g` only. The sentinel is randomised for each run.
  - `TestReadGroup`: `tofu apply` gives `values == {text}` and `values_base64 == {text, bin}`.
  - `TestNames`: `names = ["text"]` gives only `text`; `["text","nope"]` fails naming `nope`.
  - `TestTwoGroupsOneKey`: two blocks on `g` in one configuration both succeed.
  - `TestDenied`: `other` and a nonexistent group fail with the same message except for the group's name.
  - `TestNoKey`: fails naming `key_file`.
  - `TestUnreachable`: `addrs` at a closed UDP port fails within 90 seconds.
  - `TestNothingLeaks`: after `plan -out`, `apply`, with `TF_LOG=TRACE`: state, every entry of the plan zip, the trace log and stdout hold neither the value, its base64, nor the key's hex.
- [ ] **Step 2:** Run with `SECRET_BUNKER_BIN` set inside `nix develop`; all pass, none skipped. See `TestNothingLeaks` fail once on purpose by writing the value to the log, to know that it can.
- [ ] **Step 3:** `nix build` gives `result/bin/terraform-provider-secretbunker`; remove `result`.
- [ ] **Step 4:** Commit.

### Task 5: README and CI

**Files:** Create `README.md`, `.github/workflows/ci.yml`

- [ ] **Step 1:** README: what it does, the interface, key setup (`key generate client`, `add-identity`, `grant --perms r`), a key of its own, where ephemeral values are accepted, fetching at plan and apply, local installation through `dev_overrides`, testing.
- [ ] **Step 2:** CI as the Go client's, plus `opentofu/setup-opentofu@v1` at 1.11.14 with the wrapper off.
- [ ] **Step 3:** The README's example passes `tofu fmt -check`; `gofmt -l .` is empty; everything passes once more. Commit. Remove built binaries.
