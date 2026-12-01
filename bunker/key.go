// Package bunker reads the secrets of a group from a secret-bunker-iroh
// bunker.
package bunker

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmc/go-iroh/key"
)

// The environment variables FindKey reads.
const (
	EnvKey     = "SECRET_BUNKER_KEY"
	EnvKeyFile = "SECRET_BUNKER_KEY_FILE"
)

// FindKey finds the iroh key to connect with. It takes the first of: the
// file keyFile, the key in SECRET_BUNKER_KEY, the file named by
// SECRET_BUNKER_KEY_FILE, and the client key of the secret-bunker-iroh CLI.
// An empty keyFile or variable counts as not given.
//
// A key is never generated: a bunker knows no identity made up here.
func FindKey(keyFile string, getenv func(string) string) (key.SecretKey, error) {
	if keyFile != "" {
		return readKey(keyFile, "key_file")
	}
	if text := getenv(EnvKey); text != "" {
		return parseKey(text, "the variable "+EnvKey)
	}
	if path := getenv(EnvKeyFile); path != "" {
		return readKey(path, "the variable "+EnvKeyFile)
	}
	path := defaultKeyPath(getenv)
	if path == "" {
		return key.SecretKey{}, fmt.Errorf("no key: set key_file, %s or %s (neither XDG_DATA_HOME nor HOME is set, so there is no default place for one)", EnvKey, EnvKeyFile)
	}
	k, err := readKey(path, "the default")
	if errors.Is(err, fs.ErrNotExist) {
		return key.SecretKey{}, fmt.Errorf("no key: set key_file, %s or %s, or put one at %s", EnvKey, EnvKeyFile, path)
	}
	return k, err
}

// defaultKeyPath is where the secret-bunker-iroh CLI keeps its client key,
// or "" when the environment names no place for it.
func defaultKeyPath(getenv func(string) string) string {
	data := getenv("XDG_DATA_HOME")
	if data == "" {
		home := getenv("HOME")
		if home == "" {
			return ""
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "secret-bunker-iroh", "client.key")
}

// readKey reads the key in the file that source names. A path that looks
// like a key was probably meant to be one: it is not repeated.
func readKey(path, source string) (key.SecretKey, error) {
	contents, err := os.ReadFile(path)
	if err != nil && looksLikeKey(path) {
		return key.SecretKey{}, fmt.Errorf("%s takes the path of a file, and was given what looks like a key itself", source)
	}
	if err != nil {
		return key.SecretKey{}, fmt.Errorf("reading the key (%s): %w", source, err)
	}
	return parseKey(string(contents), path)
}

// looksLikeKey says whether text is one long word, as a key is in hex (64
// digits) and in base32 (52 letters), or nearly is after a mistake.
func looksLikeKey(text string) bool {
	text = strings.Trim(text, " \t\r\n\"'")
	return len(text) >= 32 && !strings.ContainsAny(text, "/\\.")
}

// parseKey parses the key found at source. What the parser says about a bad
// key stays out of the error, so that no part of the key can be in it.
func parseKey(text, source string) (key.SecretKey, error) {
	k, err := key.ParseSecretKey(strings.TrimSpace(text))
	if err != nil {
		return key.SecretKey{}, fmt.Errorf("%s does not hold an iroh secret key (64 hex digits)", source)
	}
	return k, nil
}
