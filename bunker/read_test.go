package bunker

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	secretbunker "github.com/fables-for-robots/go-secret-bunker-iroh"
)

// fakeSource is a bunker with one group, "g".
type fakeSource struct {
	secrets map[string][]byte
	failing map[string]error // by secret name
	listErr error
	delay   time.Duration

	mu      sync.Mutex
	gets    []string
	running int
	most    int
	closed  bool
}

func (f *fakeSource) List(_ context.Context, group string) (secretbunker.Names, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if group != "g" {
		return nil, secretbunker.ErrDenied
	}
	names := secretbunker.Names{}
	for name := range f.secrets {
		names = append(names, secretbunker.NameVersion{Name: name, Version: 1})
	}
	return names, nil
}

func (f *fakeSource) Get(_ context.Context, group, name string) (secretbunker.Secret, error) {
	f.mu.Lock()
	f.gets = append(f.gets, name)
	f.running++
	f.most = max(f.most, f.running)
	f.mu.Unlock()
	time.Sleep(f.delay)
	f.mu.Lock()
	f.running--
	f.mu.Unlock()
	if err := f.failing[name]; err != nil {
		return secretbunker.Secret{}, err
	}
	return secretbunker.Secret{Value: f.secrets[name], Version: 1}, nil
}

func (f *fakeSource) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

func TestReadWholeGroup(t *testing.T) {
	want := map[string][]byte{"a": []byte("one"), "b": {0xff, 0}, "empty": {}}
	got, err := ReadGroup(t.Context(), &fakeSource{secrets: want}, "g", nil)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestReadNamedSecretsOnly(t *testing.T) {
	src := &fakeSource{secrets: map[string][]byte{"a": []byte("one"), "b": []byte("two")}}
	got, err := ReadGroup(t.Context(), src, "g", []string{"b", "b"})
	if err != nil || !reflect.DeepEqual(got, map[string][]byte{"b": []byte("two")}) {
		t.Errorf("got %v, %v", got, err)
	}
	if !reflect.DeepEqual(src.gets, []string{"b"}) {
		t.Errorf("read %v", src.gets)
	}
}

func TestReadEmptyGroup(t *testing.T) {
	got, err := ReadGroup(t.Context(), &fakeSource{}, "g", nil)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestReadMissingNames(t *testing.T) {
	src := &fakeSource{secrets: map[string][]byte{"a": []byte("one")}}
	got, err := ReadGroup(t.Context(), src, "g", []string{"a", "y", "x"})
	if err == nil || !strings.Contains(err.Error(), `"x", "y"`) {
		t.Errorf("error %v", err)
	}
	if got != nil || src.gets != nil {
		t.Errorf("got %v after reading %v", got, src.gets)
	}
}

func TestReadDeniedGroup(t *testing.T) {
	_, err := ReadGroup(t.Context(), &fakeSource{}, "other", nil)
	if !errors.Is(err, secretbunker.ErrDenied) {
		t.Fatalf("error %v", err)
	}
	for _, want := range []string{`"other"`, "may not exist", "read"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not say %s: %v", want, err)
		}
	}
}

func TestReadListFailure(t *testing.T) {
	broken := errors.New("stream reset")
	_, err := ReadGroup(t.Context(), &fakeSource{listErr: broken}, "g", nil)
	if !errors.Is(err, broken) || strings.Contains(err.Error(), "may not exist") {
		t.Errorf("error %v", err)
	}
}

func TestReadIsAllOrNothing(t *testing.T) {
	src := &fakeSource{
		secrets: map[string][]byte{"a": []byte("sentinel-value"), "gone": nil},
		failing: map[string]error{"gone": secretbunker.ErrDenied},
	}
	got, err := ReadGroup(t.Context(), src, "g", nil)
	if got != nil || !errors.Is(err, secretbunker.ErrDenied) {
		t.Fatalf("got %v, %v", got, err)
	}
	if !strings.Contains(err.Error(), `"gone"`) || strings.Contains(err.Error(), "sentinel") {
		t.Errorf("error %v", err)
	}
}

func TestReadAtMostEightAtATime(t *testing.T) {
	src := &fakeSource{secrets: map[string][]byte{}, delay: 2 * time.Millisecond}
	for i := range 50 {
		src.secrets[fmt.Sprint(i)] = []byte{byte(i)}
	}
	got, err := ReadGroup(t.Context(), src, "g", nil)
	if err != nil || !reflect.DeepEqual(got, src.secrets) {
		t.Fatalf("got %d secrets, %v", len(got), err)
	}
	if src.most > 8 || src.most < 2 {
		t.Errorf("%d reads at a time", src.most)
	}
}

// One endpoint of a key at a time: each read dials, and closes before the
// next one dials.
func TestReaderConnectsOneAtATime(t *testing.T) {
	var mu sync.Mutex
	open, dials := 0, 0
	var clients []*fakeSource
	r := NewReader(Config{})
	r.dial = func(ctx context.Context, _ Config) (client, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("no deadline on the dial")
		}
		mu.Lock()
		defer mu.Unlock()
		for _, c := range clients {
			if !c.closed {
				open++
			}
		}
		dials++
		c := &fakeSource{secrets: map[string][]byte{"a": []byte("one")}, delay: time.Millisecond}
		clients = append(clients, c)
		return c, nil
	}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := r.Read(t.Context(), "g", nil); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if dials != 5 || open != 0 {
		t.Errorf("%d dials, %d of them with another connection open", dials, open)
	}
}

func TestReaderDialFailure(t *testing.T) {
	broken := errors.New("no route")
	r := NewReader(Config{Server: "abcd"})
	r.dial = func(context.Context, Config) (client, error) { return nil, broken }
	if _, err := r.Read(t.Context(), "g", nil); !errors.Is(err, broken) || !strings.Contains(err.Error(), "abcd") {
		t.Errorf("error %v", err)
	}
}

// stalledClient is a bunker that accepts, and never answers: as with the
// real client, a request ends only when the connection is closed.
type stalledClient struct {
	fakeSource
	reading chan struct{} // closed once a request waits
	gone    chan struct{} // closed by Close
}

func newStalled() *stalledClient {
	return &stalledClient{reading: make(chan struct{}), gone: make(chan struct{})}
}

func (c *stalledClient) List(context.Context, string) (secretbunker.Names, error) {
	close(c.reading)
	<-c.gone
	return nil, errors.New("Application error 0x0 (local)")
}

func (c *stalledClient) Close(context.Context) error {
	close(c.gone) // panics when closed twice
	return nil
}

func TestReaderIsInterrupted(t *testing.T) {
	c := newStalled()
	r := NewReader(Config{Server: "abcd"})
	r.dial = func(context.Context, Config) (client, error) { return c, nil }
	ctx, cancel := context.WithCancel(t.Context())
	errs := make(chan error, 2)
	go func() { _, err := r.Read(ctx, "g", nil); errs <- err }()
	<-c.reading
	// The second one waits for its turn.
	go func() { _, err := r.Read(ctx, "g", nil); errs <- err }()
	cancel()
	for range 2 {
		select {
		case err := <-errs:
			if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "0x0") {
				t.Errorf("error %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("not interrupted")
		}
	}
}

func TestReaderTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewReader(Config{Server: "abcd"})
		dials := 0
		r.dial = func(context.Context, Config) (client, error) { dials++; return newStalled(), nil }
		start := time.Now()
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() {
				_, err := r.Read(t.Context(), "g", nil)
				if err == nil || !strings.Contains(err.Error(), "abcd") || !strings.Contains(err.Error(), "1m0s") {
					t.Errorf("error %v", err)
				}
			})
		}
		wg.Wait()
		if took := time.Since(start); took != time.Minute || dials != 1 {
			t.Errorf("five reads took %s and %d dials", took, dials)
		}
	})
}

// Those that wait behind a dial that fails fail with it. A read that starts
// afterwards dials again.
func TestReaderFailsTheQueueTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		broken := errors.New("no route")
		r := NewReader(Config{Server: "abcd"})
		dials := 0
		r.dial = func(context.Context, Config) (client, error) {
			dials++
			if dials > 1 {
				return &fakeSource{}, nil
			}
			time.Sleep(10 * time.Second)
			return nil, broken
		}
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() {
				if _, err := r.Read(t.Context(), "g", nil); !errors.Is(err, broken) {
					t.Errorf("error %v", err)
				}
			})
		}
		wg.Wait()
		if dials != 1 {
			t.Errorf("%d dials", dials)
		}
		if _, err := r.Read(t.Context(), "g", nil); err != nil {
			t.Errorf("a later read: %v", err)
		}
	})
}

// A refused group is no failure of the bunker: the others are still read.
func TestReaderDenialIsNotShared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewReader(Config{})
		r.dial = func(context.Context, Config) (client, error) {
			time.Sleep(time.Second)
			return &fakeSource{}, nil
		}
		var wg sync.WaitGroup
		for _, group := range []string{"other", "other", "g", "g"} {
			wg.Go(func() {
				if _, err := r.Read(t.Context(), group, nil); (err != nil) != (group == "other") {
					t.Errorf("%s: %v", group, err)
				}
			})
		}
		wg.Wait()
	})
}
