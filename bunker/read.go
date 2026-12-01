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
	turn chan struct{} // holds a token while a read is going on

	mu       sync.Mutex
	failures int   // how many reads found no bunker that answers
	failure  error // what the last one of them ended with
}

func NewReader(cfg Config) *Reader {
	return &Reader{cfg: cfg, dial: dial, turn: make(chan struct{}, 1)}
}

func dial(ctx context.Context, cfg Config) (client, error) {
	c, err := secretbunker.Dial(ctx, cfg.Key, cfg.Server, cfg.Addrs...)
	if err != nil {
		return nil, err // not c: a nil *Client is no nil client
	}
	return c, nil
}

// Read is [ReadGroup] from the configured bunker, within a minute from when
// its turn comes. When the bunker cannot be reached, or does not answer in
// time, the reads that wait behind this one fail with it, instead of each
// waiting for the same again.
func (r *Reader) Read(ctx context.Context, group string, names []string) (map[string][]byte, error) {
	before, _ := r.lastFailure()
	select {
	case r.turn <- struct{}{}:
		defer func() { <-r.turn }()
	case <-ctx.Done():
		return nil, r.interrupted(ctx)
	}
	if ctx.Err() != nil {
		return nil, r.interrupted(ctx)
	}
	if now, err := r.lastFailure(); now != before {
		return nil, err
	}

	limited, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	c, err := r.dial(limited, r.cfg)
	if err != nil {
		if ctx.Err() != nil {
			return nil, r.interrupted(ctx)
		}
		return nil, r.fail(fmt.Errorf("bunker %s: %w", r.cfg.Server, err))
	}
	closeClient := sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()
		_ = c.Close(ctx)
	})
	defer closeClient()
	// The client looks at a context only when it opens a stream. What ends
	// a request that waits for an answer is the end of the connection.
	defer context.AfterFunc(limited, closeClient)()

	values, err := ReadGroup(limited, c, group, names)
	switch {
	case err == nil:
		return values, nil
	case ctx.Err() != nil:
		return nil, r.interrupted(ctx)
	case limited.Err() != nil:
		return nil, r.fail(fmt.Errorf("bunker %s: the read was not done after %s", r.cfg.Server, readTimeout))
	default:
		return nil, err
	}
}

func (r *Reader) interrupted(ctx context.Context) error {
	return fmt.Errorf("bunker %s: interrupted: %w", r.cfg.Server, context.Cause(ctx))
}

func (r *Reader) lastFailure() (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failures, r.failure
}

// fail records err for the reads that wait, and returns it.
func (r *Reader) fail(err error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures++
	r.failure = err
	return err
}
