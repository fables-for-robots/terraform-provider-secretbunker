// Package e2e drives the provider with the real tofu against the real
// secret-bunker-iroh server. The tests are skipped unless SECRET_BUNKER_BIN
// names the server's binary and tofu is in PATH:
//
//	SECRET_BUNKER_BIN=../secret-bunker-iroh/target/debug/secret-bunker-iroh go test ./e2e
package e2e

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	secretbunker "github.com/fables-for-robots/go-secret-bunker-iroh"
	"github.com/tmc/go-iroh/key"
)

var (
	bin      string // the server
	provider string // the directory of the built provider
	b        bunkerServer
)

// bunkerServer is a running bunker. Its reader may read the group "g", and
// not the group "other".
type bunkerServer struct {
	id, addr string
	reader   string // the key, in hex
	text     string // the value of the secret "text" of g
}

var binary = []byte{0xff, 0x00, 0x01} // the value of the secret "bin" of g

func TestMain(m *testing.M) {
	os.Exit(func() int {
		bin = os.Getenv("SECRET_BUNKER_BIN")
		if _, err := exec.LookPath("tofu"); bin == "" || err != nil {
			fmt.Println("e2e: skipped: needs SECRET_BUNKER_BIN and tofu")
			return 0
		}
		dir, err := os.MkdirTemp("", "e2e")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		provider = filepath.Join(dir, "provider")
		if out, err := exec.Command("go", "build", "-o", filepath.Join(provider, "terraform-provider-secretbunker"), "..").CombinedOutput(); err != nil {
			panic(string(out))
		}
		stop, err := startBunker(dir)
		defer stop()
		if err != nil {
			panic(err)
		}
		return m.Run()
	}())
}

func newKey() key.SecretKey {
	k, err := key.GenerateSecretKey()
	if err != nil {
		panic(err)
	}
	return k
}

// startBunker runs a bunker and fills b.
func startBunker(dir string) (stop func(), err error) {
	stop = func() {}
	env := append(os.Environ(), "XDG_DATA_HOME="+filepath.Join(dir, "xdg"))
	run := func(args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%v: %w\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out)), nil
	}
	db := filepath.Join(dir, "bunker.sqlite")
	backup, err := run("keygen-age", "--out", filepath.Join(dir, "backup.age"))
	if err != nil {
		return stop, err
	}
	admin, reader := newKey(), newKey()
	if _, err := run("init", "--db", db, "--backup-pubkey", backup, "--admin-id", admin.Public().EndpointID().String()); err != nil {
		return stop, err
	}

	logPath := filepath.Join(dir, "serve.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return stop, err
	}
	serve := exec.Command(bin, "serve", "--db", db, "--no-relay", "--no-mdns")
	serve.Env = env
	serve.Stderr = logFile
	if err := serve.Start(); err != nil {
		return stop, err
	}
	stop = func() {
		_ = serve.Process.Signal(syscall.SIGINT)
		_ = serve.Wait()
		_ = logFile.Close()
	}
	for start := time.Now(); b.id == "" || b.addr == ""; time.Sleep(50 * time.Millisecond) {
		contents, _ := os.ReadFile(logPath)
		if time.Since(start) > 20*time.Second {
			return stop, fmt.Errorf("the bunker is not ready:\n%s", contents)
		}
		for line := range strings.Lines(string(contents)) {
			line = strings.TrimSpace(line)
			if id, ok := strings.CutPrefix(line, "bunker endpoint id: "); ok {
				b.id = id
			}
			if port, ok := strings.CutPrefix(line, "bound: 0.0.0.0:"); ok {
				b.addr = "127.0.0.1:" + port
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := secretbunker.Dial(ctx, admin, b.id, b.addr)
	if err != nil {
		return stop, err
	}
	defer c.Close(ctx)
	seed := reader.Bytes()
	b.reader = hex.EncodeToString(seed[:])
	unique := newKey().Bytes()
	b.text = "sentinel-" + hex.EncodeToString(unique[:12])
	for _, do := range []func() error{
		func() error { return c.CreateGroup(ctx, "g") },
		func() error { return c.CreateGroup(ctx, "other") },
		func() error { _, err := c.Put(ctx, "g", "text", []byte(b.text), 0); return err },
		func() error { _, err := c.Put(ctx, "g", "bin", binary, 0); return err },
		func() error { return c.AddIdentity(ctx, "reader", reader.Public().EndpointID().String(), false) },
		func() error { return c.Grant(ctx, "g", "reader", 1) },
	} {
		if err := do(); err != nil {
			return stop, err
		}
	}
	return stop, nil
}

// module is a directory with a configuration, to run tofu in.
type module struct {
	t   *testing.T
	dir string
	env []string
}

func newModule(t *testing.T, config string) *module {
	t.Helper()
	m := &module{t: t, dir: t.TempDir()}
	rc := filepath.Join(m.dir, "tofu.rc")
	m.write("tofu.rc", fmt.Sprintf("provider_installation {\n  dev_overrides { \"fables-for-robots/secretbunker\" = %q }\n  direct {}\n}\n", provider))
	m.write("main.tf", "terraform {\n  required_providers {\n    secretbunker = { source = \"fables-for-robots/secretbunker\" }\n  }\n}\n"+config)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "SECRET_BUNKER_") && !strings.HasPrefix(v, "TF_") {
			m.env = append(m.env, v)
		}
	}
	m.env = append(m.env, "TF_CLI_CONFIG_FILE="+rc, "HOME="+m.dir, "XDG_DATA_HOME="+filepath.Join(m.dir, "xdg"),
		"SECRET_BUNKER_SERVER="+b.id, "SECRET_BUNKER_KEY="+b.reader)
	return m
}

func (m *module) write(name, contents string) {
	m.t.Helper()
	if err := os.WriteFile(filepath.Join(m.dir, name), []byte(contents), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *module) read(name string) []byte {
	m.t.Helper()
	contents, err := os.ReadFile(filepath.Join(m.dir, name))
	if err != nil {
		m.t.Fatal(err)
	}
	return contents
}

func (m *module) tofu(args ...string) (string, error) {
	cmd := exec.CommandContext(m.t.Context(), "tofu", append(args, "-no-color")...)
	cmd.Dir, cmd.Env = m.dir, m.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (m *module) mustTofu(args ...string) string {
	m.t.Helper()
	out, err := m.tofu(args...)
	if err != nil {
		m.t.Fatalf("tofu %v: %v\n%s", args, err, out)
	}
	return out
}

// mustFail applies, and gives what tofu said, on one line, without the
// frame it draws around an error.
func (m *module) mustFail() string {
	m.t.Helper()
	out, err := m.tofu("apply", "-auto-approve")
	if err == nil {
		m.t.Fatalf("applied:\n%s", out)
	}
	for _, frame := range []string{"│", "╷", "╵"} {
		out = strings.ReplaceAll(out, frame, " ")
	}
	return strings.Join(strings.Fields(out), " ")
}

func providerBlock() string {
	return fmt.Sprintf("provider \"secretbunker\" {\n  addrs = [%q]\n}\n", b.addr)
}

// block is a group block, with a resource that writes what it read to the
// file name.json, past the state.
func block(name, arguments string) string {
	return fmt.Sprintf(`
ephemeral "secretbunker_group" %[1]q {
  %[2]s
}

resource "terraform_data" %[1]q {
  provisioner "local-exec" {
    command     = "printf %%s \"$OUT\" > %[1]s.json"
    environment = {
      OUT = jsonencode({
        values        = ephemeral.secretbunker_group.%[1]s.values
        values_base64 = ephemeral.secretbunker_group.%[1]s.values_base64
      })
    }
  }
}
`, name, arguments)
}

type result struct {
	Values       map[string]string `json:"values"`
	ValuesBase64 map[string]string `json:"values_base64"`
}

func (m *module) result(name string) result {
	m.t.Helper()
	var r result
	if err := json.Unmarshal(m.read(name+".json"), &r); err != nil {
		m.t.Fatal(err)
	}
	return r
}

func b64(value []byte) string { return base64.StdEncoding.EncodeToString(value) }

func wholeGroup() result {
	return result{
		Values:       map[string]string{"text": b.text},
		ValuesBase64: map[string]string{"text": b64([]byte(b.text)), "bin": b64(binary)},
	}
}

func TestReadGroup(t *testing.T) {
	m := newModule(t, providerBlock()+block("x", `group = "g"`))
	m.mustTofu("apply", "-auto-approve")
	if got := m.result("x"); !reflect.DeepEqual(got, wholeGroup()) {
		t.Errorf("got %v", got)
	}
}

func TestKeyFile(t *testing.T) {
	m := newModule(t, strings.Replace(providerBlock(), "{\n", "{\n  key_file = \"reader.key\"\n", 1)+block("x", `group = "g"`))
	m.write("reader.key", b.reader+"\n")
	m.env = append(m.env, "SECRET_BUNKER_KEY=")
	m.mustTofu("apply", "-auto-approve")
	if got := m.result("x"); !reflect.DeepEqual(got, wholeGroup()) {
		t.Errorf("got %v", got)
	}
}

func TestNames(t *testing.T) {
	m := newModule(t, providerBlock()+block("x", `group = "g"
  names = ["text"]`))
	m.mustTofu("apply", "-auto-approve")
	want := result{Values: map[string]string{"text": b.text}, ValuesBase64: map[string]string{"text": b64([]byte(b.text))}}
	if got := m.result("x"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}

	m = newModule(t, providerBlock()+block("x", `group = "g"
  names = ["text", "nope"]`))
	if out := m.mustFail(); !strings.Contains(out, `no secret named "nope"`) {
		t.Error(out)
	}
}

func TestTwoGroupsOneKey(t *testing.T) {
	m := newModule(t, providerBlock()+block("x", `group = "g"`)+block("y", `group = "g"`))
	m.mustTofu("apply", "-auto-approve")
	for _, name := range []string{"x", "y"} {
		if got := m.result(name); !reflect.DeepEqual(got, wholeGroup()) {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestDenied(t *testing.T) {
	refused := func(group string) string {
		out := newModule(t, providerBlock()+block("x", fmt.Sprintf("group = %q", group))).mustFail()
		if !strings.Contains(out, "denied by bunker") {
			t.Error(out)
		}
		_, message, _ := strings.Cut(out, "Error:")
		return strings.ReplaceAll(message, group, "GROUP")
	}
	if forbidden, absent := refused("other"), refused("nosuch"); forbidden != absent {
		t.Errorf("told apart:\n%s\n%s", forbidden, absent)
	}
}

func TestNoKey(t *testing.T) {
	m := newModule(t, providerBlock()+block("x", `group = "g"`))
	m.env = append(m.env, "SECRET_BUNKER_KEY=")
	if out := m.mustFail(); !strings.Contains(out, "No usable key") || !strings.Contains(out, "key_file") {
		t.Error(out)
	}
}

func TestUnreachable(t *testing.T) {
	// A port that was free a moment ago, with nothing behind it.
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := conn.LocalAddr().String()
	conn.Close()

	m := newModule(t, fmt.Sprintf("provider \"secretbunker\" {\n  addrs = [%q]\n}\n", addr)+block("x", `group = "g"`))
	start := time.Now()
	out := m.mustFail()
	if took := time.Since(start); took > 90*time.Second {
		t.Errorf("failed after %s", took)
	}
	if !strings.Contains(out, "Cannot read secrets") || !strings.Contains(out, b.id) {
		t.Error(out)
	}
}

// The installation the README describes, with `tofu init`.
func TestInstalledInMirror(t *testing.T) {
	m := newModule(t, providerBlock()+block("x", `group = "g"`))
	mirror := filepath.Join(m.dir, "mirror")
	dir := filepath.Join(mirror, "registry.opentofu.org/fables-for-robots/secretbunker/0.1.0", runtime.GOOS+"_"+runtime.GOARCH)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(provider, "terraform-provider-secretbunker"), filepath.Join(dir, "terraform-provider-secretbunker_v0.1.0")); err != nil {
		t.Fatal(err)
	}
	m.write("tofu.rc", fmt.Sprintf(`provider_installation {
  filesystem_mirror {
    path    = %q
    include = ["fables-for-robots/secretbunker"]
  }
  direct {
    exclude = ["fables-for-robots/secretbunker"]
  }
}
`, mirror))
	m.mustTofu("init")
	m.mustTofu("apply", "-auto-approve")
	if got := m.result("x"); !reflect.DeepEqual(got, wholeGroup()) {
		t.Errorf("got %v", got)
	}
}

// Neither a value nor the key is in anything tofu writes. The one file that
// holds a value is the one the provisioner was told to write.
func TestNothingLeaks(t *testing.T) {
	m := newModule(t, providerBlock()+block("x", `group = "g"`))
	m.env = append(m.env, "TF_LOG=TRACE", "TF_LOG_PATH="+filepath.Join(m.dir, "trace.log"))
	places := map[string][]byte{}
	places["output of plan"] = []byte(m.mustTofu("plan", "-out=saved.plan"))
	places["output of apply"] = []byte(m.mustTofu("apply", "saved.plan"))
	if got := m.result("x"); !reflect.DeepEqual(got, wholeGroup()) {
		t.Fatalf("got %v", got)
	}
	places["state"] = m.read("terraform.tfstate")
	places["log"] = m.read("trace.log")
	if len(places["log"]) == 0 {
		t.Error("the log is empty")
	}

	saved, err := zip.OpenReader(filepath.Join(m.dir, "saved.plan"))
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	for _, f := range saved.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		contents, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		places["plan: "+f.Name] = contents
	}
	if len(saved.File) == 0 {
		t.Error("the plan is empty")
	}

	for place, contents := range places {
		for what, needle := range map[string]string{
			"a value": b.text, "a value in base64": b64([]byte(b.text)), "the key": b.reader,
		} {
			if bytes.Contains(contents, []byte(needle)) {
				t.Errorf("%s: holds %s", place, what)
			}
		}
	}
}
