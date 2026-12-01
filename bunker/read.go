package bunker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	secretbunker "github.com/fables-for-robots/go-secret-bunker-iroh"
	"github.com/tmc/go-iroh/key"
	"golang.org/x/sync/errgroup"
)

const (
	// readTimeout bounds a whole read of a group, dial included.
	readTimeout = time.Minute
	// closeTimeout bounds taking the connection down after a read.
	closeTimeout = 5 * time.Second
	// maxGets is how many secrets are read at a time.
	maxGets = 8
)

// Source is what ReadGroup needs of a connection to a bunker.
type Source interface {
	List(ctx context.Context, group string) (secretbunker.Names, error)
	Get(ctx context.Context, group, name string) (secretbunker.Secret, error)
}

// ReadGroup reads the named secrets of a group, or all of them when names is
// empty. It is all or nothing: an error comes with no values.
func ReadGroup(ctx context.Context, src Source, group string, names []string) (map[string][]byte, error) {
	listed, err := src.List(ctx, group)
	if errors.Is(err, secretbunker.ErrDenied) {
		return nil, fmt.Errorf("group %q: %w: it may not exist, or this key may lack read permission on it (the bunker does not tell which)", group, err)
	}
	if err != nil {
		return nil, fmt.Errorf("listing group %q: %w", group, err)
	}
	present := make([]string, len(listed))
	for i, s := range listed {
		present[i] = s.Name
	}

	wanted := present
	if len(names) > 0 {
		wanted = slices.Compact(slices.Sorted(slices.Values(names)))
		var missing []string
		for _, name := range wanted {
			if !slices.Contains(present, name) {
				missing = append(missing, fmt.Sprintf("%q", name))
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("group %q has no secret named %s", group, strings.Join(missing, ", "))
		}
	}

	var mu sync.Mutex
	values := make(map[string][]byte, len(wanted))
	gets, ctx := errgroup.WithContext(ctx)
	gets.SetLimit(maxGets)
	for _, name := range wanted {
		gets.Go(func() error {
			secret, err := src.Get(ctx, group, name)
			if err != nil {
				return fmt.Errorf("reading secret %q of group %q: %w", name, group, err)
			}
			mu.Lock()
			defer mu.Unlock()
			values[name] = secret.Value
			return nil
		})
	}
	if err := gets.Wait(); err != nil {
		return nil, err
	}
	return values, nil
}

// Config says which bunker to read from, and as whom.
type Config struct {
	Server string   // EndpointId, in hex
	Addrs  []string // "ip:port" to dial directly; none means discovery
	Key    key.SecretKey
}

type client interface {
	Source
	Close(ctx context.Context) error
}

// Reader reads groups, each over a connection of its own, one at a time: two
// endpoints with the same key at once compete for one relay session.
type Reader struct {
	cfg  Config
	dial func(context.Context, Config) (client, error)
	mu   sync.Mutex
}

func NewReader(cfg Config) *Reader {
	return &Reader{cfg: cfg, dial: dial}
}

func dial(ctx context.Context, cfg Config) (client, error) {
	c, err := secretbunker.Dial(ctx, cfg.Key, cfg.Server, cfg.Addrs...)
	if err != nil {
		return nil, err // not c: a nil *Client is no nil client
	}
	return c, nil
}

// Read is [ReadGroup] from the configured bunker, within a minute.
func (r *Reader) Read(ctx context.Context, group string, names []string) (map[string][]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()

	c, err := r.dial(ctx, r.cfg)
	if err != nil {
		return nil, fmt.Errorf("bunker %s: %w", r.cfg.Server, err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()
		_ = c.Close(ctx)
	}()
	return ReadGroup(ctx, c, group, names)
}
