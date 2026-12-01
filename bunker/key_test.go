package bunker

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/go-iroh/key"
)

func newKey(t *testing.T) (key.SecretKey, string) {
	t.Helper()
	k, err := key.GenerateSecretKey()
	if err != nil {
		t.Fatal(err)
	}
	seed := k.Bytes()
	return k, hex.EncodeToString(seed[:])
}

func writeKey(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sources is a place with a different key in each of the four sources.
type sources struct {
	file string
	env  map[string]string
	want [4]key.SecretKey
}

func (s *sources) getenv(name string) string { return s.env[name] }

func newSources(t *testing.T) *sources {
	t.Helper()
	dir := t.TempDir()
	var hexes [4]string
	s := &sources{file: filepath.Join(dir, "argument.key")}
	for i := range s.want {
		s.want[i], hexes[i] = newKey(t)
	}
	writeKey(t, s.file, hexes[0])
	envFile := filepath.Join(dir, "variable.key")
	writeKey(t, envFile, hexes[2])
	xdg := filepath.Join(dir, "xdg")
	writeKey(t, filepath.Join(xdg, "secret-bunker-iroh", "client.key"), hexes[3])
	s.env = map[string]string{
		"SECRET_BUNKER_KEY":      hexes[1],
		"SECRET_BUNKER_KEY_FILE": envFile,
		"XDG_DATA_HOME":          xdg,
		"HOME":                   filepath.Join(dir, "home"),
	}
	return s
}

func mustFind(t *testing.T, s *sources, want key.SecretKey) {
	t.Helper()
	got, err := FindKey(s.file, s.getenv)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bytes() != want.Bytes() {
		t.Fatal("found another source's key")
	}
}

func TestFindKeyOrder(t *testing.T) {
	s := newSources(t)
	mustFind(t, s, s.want[0])
	s.file = ""
	mustFind(t, s, s.want[1])
	delete(s.env, "SECRET_BUNKER_KEY")
	mustFind(t, s, s.want[2])
	delete(s.env, "SECRET_BUNKER_KEY_FILE")
	mustFind(t, s, s.want[3])

	// Without XDG_DATA_HOME the default is under the home directory.
	k, h := newKey(t)
	writeKey(t, filepath.Join(s.env["HOME"], ".local", "share", "secret-bunker-iroh", "client.key"), h)
	delete(s.env, "XDG_DATA_HOME")
	mustFind(t, s, k)
}

func TestFindKeyEmptyVariableIsUnset(t *testing.T) {
	s := newSources(t)
	s.file = ""
	s.env["SECRET_BUNKER_KEY"] = ""
	mustFind(t, s, s.want[2])
	s.env["SECRET_BUNKER_KEY_FILE"] = ""
	mustFind(t, s, s.want[3])
}

func TestFindKeyTrimsWhitespace(t *testing.T) {
	s := newSources(t)
	k, h := newKey(t)
	writeKey(t, s.file, h+"\n")
	mustFind(t, s, k)
	s.file = ""
	k, h = newKey(t)
	s.env["SECRET_BUNKER_KEY"] = " " + h + "\n"
	mustFind(t, s, k)
}

func TestFindKeyMissing(t *testing.T) {
	home := t.TempDir()
	_, err := FindKey("", func(name string) string {
		if name == "HOME" {
			return home
		}
		return ""
	})
	if err == nil {
		t.Fatal("no error without a key")
	}
	path := filepath.Join(home, ".local", "share", "secret-bunker-iroh", "client.key")
	for _, want := range []string{path, "key_file", "SECRET_BUNKER_KEY", "SECRET_BUNKER_KEY_FILE"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %s: %v", want, err)
		}
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 0 {
		t.Errorf("looking for a key created %v", entries)
	}
}

func TestFindKeyNamedFileMissing(t *testing.T) {
	s := newSources(t)
	missing := filepath.Join(t.TempDir(), "absent.key")
	s.file = missing
	if _, err := FindKey(s.file, s.getenv); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("key_file: %v", err)
	}
	s.file = ""
	delete(s.env, "SECRET_BUNKER_KEY")
	s.env["SECRET_BUNKER_KEY_FILE"] = missing
	if _, err := FindKey(s.file, s.getenv); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("SECRET_BUNKER_KEY_FILE: %v", err)
	}
}

func TestFindKeyMalformedIsNotRepeated(t *testing.T) {
	const bad = "zz-not-a-key-zz"
	s := newSources(t)
	writeKey(t, s.file, bad)
	_, err := FindKey(s.file, s.getenv)
	if err == nil || strings.Contains(err.Error(), bad) || !strings.Contains(err.Error(), s.file) {
		t.Errorf("file: %v", err)
	}
	s.env["SECRET_BUNKER_KEY"] = bad
	_, err = FindKey("", s.getenv)
	if err == nil || strings.Contains(err.Error(), bad) || !strings.Contains(err.Error(), "SECRET_BUNKER_KEY") {
		t.Errorf("variable: %v", err)
	}
}

// A key that stands where the path of one belongs is not repeated, nor is
// one with a typing mistake.
func TestFindKeyGivenAsPathIsNotRepeated(t *testing.T) {
	_, h := newKey(t)
	for _, misplaced := range []string{h, h + "\n", h[:63], h[:62] + "zz", strings.ToUpper(h), "0x" + h} {
		_, err := FindKey(misplaced, func(string) string { return "" })
		checkMisplaced(t, err, "key_file", h)
		_, err = FindKey("", func(name string) string {
			return map[string]string{"SECRET_BUNKER_KEY_FILE": misplaced}[name]
		})
		checkMisplaced(t, err, "SECRET_BUNKER_KEY_FILE", h)
	}
}

func checkMisplaced(t *testing.T, err error, source, h string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(strings.ToLower(err.Error()), h[:20]) {
		t.Errorf("repeats the key: %v", err)
	}
	if !strings.Contains(err.Error(), source) || !strings.Contains(err.Error(), "path") {
		t.Errorf("does not say that %s takes a path: %v", source, err)
	}
}
