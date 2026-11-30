// Phase 3 QA edge tests for HostManager lifecycle: Close racing in-flight
// client construction, Switch with a cancelled context, Hosts() resolution
// purity, and concurrent Close vs Current.
package dockerx

import (
	"context"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestQAPhase3HostManagerCloseDuringInflightCreationNeverPublishes verifies
// the contract in hosts.go: a client whose construction finishes after Close
// is closed by the construction path and never published to m.clients.
func TestQAPhase3HostManagerCloseDuringInflightCreationNeverPublishes(t *testing.T) {
	srv := hostTestServer(t, http.StatusOK, nil)

	// Gate construction so it is definitively in flight while Close runs.
	release := make(chan struct{})
	m, err := NewHostManager(HostManagerOptions{
		Config: config.Config{DefaultHost: "a", Hosts: []config.HostConfig{{Name: "a", URL: srv.URL}}},
		HTTPClientFor: func(config.HostConfig) *http.Client {
			<-release
			return srv.Client()
		},
	})
	require.NoError(t, err)

	resultCh := make(chan struct {
		host config.HostConfig
		cli  Client
		err  error
	}, 1)
	go func() {
		host, cli, err := m.Switch(context.Background(), "a")
		resultCh <- struct {
			host config.HostConfig
			cli  Client
			err  error
		}{host, cli, err}
	}()

	// Wait until creation is registered, then Close while the constructor is
	// blocked inside the gated HTTPClientFor callback.
	require.Eventually(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		_, inflight := m.creating["a"]
		return inflight
	}, time.Second, 5*time.Millisecond, "Switch must register an in-flight creation")

	require.NoError(t, m.Close())
	close(release)

	res := <-resultCh
	require.Error(t, res.err, "creation finishing after Close must fail, not publish")
	assert.Nil(t, res.cli)
	assert.Contains(t, res.err.Error(), "closed")

	m.mu.Lock()
	_, published := m.clients["a"]
	m.mu.Unlock()
	assert.False(t, published, "closed manager must not retain the late client")

	// The late client was closed by the construction path, so the server saw
	// the client go away; idempotent Close must remain safe.
	require.NoError(t, m.Close())
}

// TestQAPhase3HostManagerSwitchCancelledContext verifies that Switch honours
// an already-cancelled context and does not disturb the current host.
func TestQAPhase3HostManagerSwitchCancelledContext(t *testing.T) {
	aSrv := hostTestServer(t, http.StatusOK, nil)
	bSrv := hostTestServer(t, http.StatusOK, nil)
	cfg := config.Config{DefaultHost: "a", Hosts: []config.HostConfig{
		{Name: "a", URL: aSrv.URL}, {Name: "b", URL: bSrv.URL},
	}}
	m := newHostTestManager(t, cfg, nil)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, _, err := m.Switch(ctx, "b")
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "a", m.CurrentHost().Name, "cancelled switch must not change current host")

	// The client for "b" may already be cached (construction ignores ctx; only
	// Ping is cancellable), but the current host must be untouched.
	m.mu.Lock()
	_, cachedB := m.clients["b"]
	m.mu.Unlock()
	assert.Equal(t, "a", m.CurrentHost().Name)

	// A healthy switch still works afterwards and reuses the cached client.
	_, cli, err := m.Switch(context.Background(), "b")
	require.NoError(t, err)
	require.NotNil(t, cli)
	assert.Equal(t, "b", m.CurrentHost().Name)
	assert.True(t, cachedB, "second switch should reuse the client built during the cancelled attempt")
}

// TestQAPhase3HostManagerHostsResolutionDoesNotMutateStoredConfig verifies
// that environment-based URL resolution in Hosts()/CurrentHost() only affects
// returned copies, never the stored hostsByName entries.
func TestQAPhase3HostManagerHostsResolutionDoesNotMutateStoredConfig(t *testing.T) {
	srv := hostTestServer(t, http.StatusOK, nil)
	cfg := config.Config{DefaultHost: "local", Hosts: []config.HostConfig{
		{Name: "local"}, {Name: "explicit", URL: srv.URL},
	}}
	var resolveCalls atomic.Int32
	m, err := NewHostManager(HostManagerOptions{
		Config: cfg,
		FromEnv: func(key string) string {
			if key == "DOCKER_HOST" {
				resolveCalls.Add(1)
				return srv.URL
			}
			return ""
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })

	for range 3 {
		hosts := m.Hosts()
		require.Len(t, hosts, 2)
		assert.Equal(t, srv.URL, hosts[0].URL, "resolved copy must carry detected URL")
	}

	m.mu.RLock()
	stored := m.hostsByName["local"]
	m.mu.RUnlock()
	assert.Empty(t, stored.URL, "stored config must keep the original empty URL")
	assert.GreaterOrEqual(t, resolveCalls.Load(), int32(3), "each Hosts() call must re-resolve from env")

	// CurrentHost also resolves a copy.
	host := m.CurrentHost()
	assert.Equal(t, srv.URL, host.URL)
	m.mu.RLock()
	stored = m.hostsByName["local"]
	m.mu.RUnlock()
	assert.Empty(t, stored.URL)
}

// TestQAPhase3HostManagerConcurrentCloseAndCurrent exercises Current racing
// Close from many goroutines; under -race any unsynchronized access fails,
// and Current must never hand out a client after Close completed.
func TestQAPhase3HostManagerConcurrentCloseAndCurrent(t *testing.T) {
	srv := hostTestServer(t, http.StatusOK, nil)
	cfg := config.Config{DefaultHost: "a", Hosts: []config.HostConfig{{Name: "a", URL: srv.URL}}}
	m, err := NewHostManager(HostManagerOptions{Config: cfg})
	require.NoError(t, err)

	// Warm the cache so Current has a client to race against.
	_, cli := m.Current()
	require.NotNil(t, cli)

	const goroutines = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	close(start) // release all racers immediately
	for range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for range 50 {
				host, c := m.Current()
				// After Close, currentClient must return a nil client (the
				// cache is emptied) while the host name remains resolvable.
				if c != nil {
					_ = c.Endpoint()
				}
				if host.Name != "a" {
					t.Errorf("unexpected host %q", host.Name)
				}
			}
		}()
	}
	go func() {
		<-start
		_ = m.Close()
	}()
	wg.Wait()

	// After everything settles the manager is closed; Current must not
	// reconstruct a client.
	host, c := m.Current()
	assert.Equal(t, "a", host.Name)
	assert.Nil(t, c, "closed manager must not lazily rebuild clients")
}
