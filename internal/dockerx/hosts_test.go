package dockerx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/docker/docker/api/types/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hostTestServer(t *testing.T, pingStatus int, pingCalls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			if pingCalls != nil {
				pingCalls.Add(1)
			}
			w.Header().Set("API-Version", "1.47")
			w.WriteHeader(pingStatus)
			if pingStatus == http.StatusOK {
				_, _ = w.Write([]byte("OK"))
			} else {
				_, _ = w.Write([]byte(`{"message":"unavailable"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newHostTestManager(t *testing.T, cfg config.Config, clientFor func(config.HostConfig) *http.Client) *HostManager {
	t.Helper()
	m, err := NewHostManager(HostManagerOptions{Config: cfg, HTTPClientFor: clientFor})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.Close()) })
	return m
}

func TestHostManagerSwitchSuccessAndOldClientRetained(t *testing.T) {
	var aPings, bPings atomic.Int32
	aSrv := hostTestServer(t, http.StatusOK, &aPings)
	bSrv := hostTestServer(t, http.StatusOK, &bPings)
	cfg := config.Config{DefaultHost: "a", Hosts: []config.HostConfig{
		{Name: "a", URL: aSrv.URL}, {Name: "b", URL: bSrv.URL},
	}}
	m := newHostTestManager(t, cfg, nil)
	ctx := context.Background()

	host, oldClient := m.Current()
	require.NotNil(t, oldClient)
	assert.Equal(t, "a", host.Name)
	assert.Equal(t, aSrv.URL, oldClient.Endpoint())
	assert.Zero(t, aPings.Load(), "Current must not ping")

	host, newClient, err := m.Switch(ctx, "b")
	require.NoError(t, err)
	assert.Equal(t, "b", host.Name)
	assert.Equal(t, bSrv.URL, newClient.Endpoint())
	assert.NotSame(t, oldClient, newClient)
	assert.EqualValues(t, 1, bPings.Load())
	assert.Equal(t, "b", m.CurrentHost().Name)
	require.NoError(t, oldClient.Ping(ctx), "old client must remain usable after switch")

	_, switchedBack, err := m.Switch(ctx, "a")
	require.NoError(t, err)
	assert.Same(t, oldClient, switchedBack, "hosts should reuse cached clients")
	assert.Equal(t, "a", m.CurrentHost().Name)
}

func TestHostManagerFailedSwitchRetainsCurrent(t *testing.T) {
	aSrv := hostTestServer(t, http.StatusOK, nil)
	bSrv := hostTestServer(t, http.StatusInternalServerError, nil)
	cfg := config.Config{DefaultHost: "a", Hosts: []config.HostConfig{
		{Name: "a", URL: aSrv.URL}, {Name: "b", URL: bSrv.URL},
	}}
	m := newHostTestManager(t, cfg, nil)
	_, oldClient := m.Current()

	_, _, err := m.Switch(context.Background(), "b")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "b")
	assert.Contains(t, err.Error(), bSrv.URL)
	assert.Contains(t, err.Error(), "switch")
	assert.Equal(t, "a", m.CurrentHost().Name)
	_, current := m.Current()
	assert.Same(t, oldClient, current)
	require.NoError(t, oldClient.Ping(context.Background()))
}

func TestHostManagerUnknownHostAndInvalidConfig(t *testing.T) {
	srv := hostTestServer(t, http.StatusOK, nil)
	cfg := config.Config{DefaultHost: "a", Hosts: []config.HostConfig{{Name: "a", URL: srv.URL}}}
	m := newHostTestManager(t, cfg, nil)
	_, _, err := m.Switch(context.Background(), "missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
	assert.Equal(t, "a", m.CurrentHost().Name)

	_, err = NewHostManager(HostManagerOptions{Config: config.Config{}})
	require.Error(t, err)
	_, err = NewHostManager(HostManagerOptions{Config: config.Config{DefaultHost: "missing", Hosts: cfg.Hosts}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
	_, err = NewHostManager(HostManagerOptions{Config: config.Config{Hosts: []config.HostConfig{
		{Name: "a", URL: srv.URL}, {Name: "a", URL: srv.URL},
	}}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicated")
}

func TestHostManagerLazyCreationAndCloseIdempotent(t *testing.T) {
	aSrv := hostTestServer(t, http.StatusOK, nil)
	bSrv := hostTestServer(t, http.StatusOK, nil)
	var created atomic.Int32
	cfg := config.Config{DefaultHost: "a", Hosts: []config.HostConfig{
		{Name: "a", URL: aSrv.URL}, {Name: "b", URL: bSrv.URL},
	}}
	m, err := NewHostManager(HostManagerOptions{
		Config: cfg,
		HTTPClientFor: func(host config.HostConfig) *http.Client {
			created.Add(1)
			if host.Name == "a" {
				return aSrv.Client()
			}
			return bSrv.Client()
		},
	})
	require.NoError(t, err)
	assert.Zero(t, created.Load(), "construction must not create clients")
	_ = m.Hosts()
	assert.Zero(t, created.Load(), "Hosts must not create clients")
	_, cli := m.Current()
	require.NotNil(t, cli)
	assert.EqualValues(t, 1, created.Load())
	_, same := m.Current()
	assert.Same(t, cli, same)
	assert.EqualValues(t, 1, created.Load())

	require.NoError(t, m.Close())
	require.NoError(t, m.Close())
	assert.Equal(t, m.closeErr, m.Close())
	_, _, err = m.Switch(context.Background(), "b")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "closed")
}

func TestHostManagerConcurrentCurrentAndSwitch(t *testing.T) {
	aSrv := hostTestServer(t, http.StatusOK, nil)
	bSrv := hostTestServer(t, http.StatusOK, nil)
	cfg := config.Config{DefaultHost: "a", Hosts: []config.HostConfig{
		{Name: "a", URL: aSrv.URL}, {Name: "b", URL: bSrv.URL},
	}}
	m := newHostTestManager(t, cfg, nil)

	const goroutines = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, goroutines)
	for i := range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if i%3 == 0 {
				_, _, err := m.Switch(context.Background(), "b")
				if err != nil {
					errCh <- err
				}
				return
			}
			for range 20 {
				host, cli := m.Current()
				if cli == nil || (host.Name != "a" && host.Name != "b") {
					errCh <- fmt.Errorf("invalid current host/client: %s %v", host.Name, cli)
					return
				}
				_ = m.CurrentHost()
				_ = m.Hosts()
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		require.NoError(t, err)
	}
}

func TestHostManagerEnvironmentResolution(t *testing.T) {
	explicitSrv := hostTestServer(t, http.StatusOK, nil)
	localSrv := hostTestServer(t, http.StatusOK, nil)
	cfg := config.Config{DefaultHost: "local", Hosts: []config.HostConfig{
		{Name: "local"}, {Name: "explicit", URL: explicitSrv.URL},
	}}
	var created atomic.Int32
	newHostTestManager(t, cfg, func(host config.HostConfig) *http.Client {
		created.Add(1)
		switch host.URL {
		case localSrv.URL:
			return localSrv.Client()
		case explicitSrv.URL:
			return explicitSrv.Client()
		default:
			t.Errorf("unexpected resolved endpoint %q", host.URL)
			return http.DefaultClient
		}
	})
	// Construct a separate manager to exercise injected environment detection.
	m2, err := NewHostManager(HostManagerOptions{
		Config: cfg,
		FromEnv: func(key string) string {
			if key == "DOCKER_HOST" {
				return localSrv.URL
			}
			return ""
		},
		HTTPClientFor: func(host config.HostConfig) *http.Client {
			created.Add(1)
			if host.Name == "local" {
				assert.Equal(t, localSrv.URL, host.URL)
				return localSrv.Client()
			}
			assert.Equal(t, explicitSrv.URL, host.URL, "explicit hosts must ignore DOCKER_HOST")
			return explicitSrv.Client()
		},
	})
	require.NoError(t, err)
	defer m2.Close()
	host, cli := m2.Current()
	require.NotNil(t, cli)
	assert.Equal(t, localSrv.URL, host.URL)
	host, _, err = m2.Switch(context.Background(), "explicit")
	require.NoError(t, err)
	assert.Equal(t, explicitSrv.URL, host.URL)
	assert.EqualValues(t, 2, created.Load())
}

func TestEventsMapsMessagesAndClosesChannels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/events") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("API-Version", "1.47")
		_, _ = w.Write([]byte(`{"Type":"container","Action":"start","Actor":{"ID":"abc","Attributes":{"name":"demo"}},"time":1,"timeNano":2000000000}` + "\n"))
	}))
	defer srv.Close()
	cli, err := New(Options{Host: config.HostConfig{Name: "events", URL: srv.URL}, HTTPClient: srv.Client()})
	require.NoError(t, err)
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	eventsCh, errsCh, err := cli.Events(ctx)
	require.NoError(t, err)
	select {
	case event := <-eventsCh:
		assert.Equal(t, "container", event.Type)
		assert.Equal(t, "start", event.Action)
		assert.Equal(t, "abc", event.ActorID)
		assert.Equal(t, map[string]string{"name": "demo"}, event.ActorAttributes)
		assert.True(t, time.Unix(0, 2_000_000_000).Equal(event.Timestamp), "timestamp = %v", event.Timestamp)
	case err := <-errsCh:
		t.Fatalf("events stream failed: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for event")
	}
}

func TestEventsPropagatesSourceErrorWithEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "daemon unavailable", http.StatusInternalServerError)
	}))
	defer srv.Close()
	cli, err := New(Options{Host: config.HostConfig{Name: "events", URL: srv.URL}, HTTPClient: srv.Client()})
	require.NoError(t, err)
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, errs, err := cli.Events(ctx)
	require.NoError(t, err)
	select {
	case err := <-errs:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "docker events")
		assert.Contains(t, err.Error(), srv.URL)
		assert.False(t, errors.Is(err, io.EOF))
	case <-ctx.Done():
		t.Fatal("timed out waiting for events error")
	}
}

func TestEventsCancellationClosesChannels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("API-Version", "1.47")
		// Version negotiation pings first; answer it immediately or the SDK
		// client never gets as far as opening /events.
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
			return
		}
		w.Header().Set("Content-Type", "application/x-json-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		flusher.Flush()
		// Keep the stream open until the client goes away. The no-op write is
		// what makes net/http flush headers and honour request cancellation.
		for {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(50 * time.Millisecond):
				_, _ = w.Write([]byte("\n"))
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()
	cli, err := New(Options{Host: config.HostConfig{Name: "events", URL: srv.URL}, HTTPClient: srv.Client()})
	require.NoError(t, err)
	defer cli.Close()

	ctx, cancel := context.WithCancel(context.Background())
	eventsCh, errsCh, err := cli.Events(ctx)
	require.NoError(t, err)
	cancel()
	require.Eventually(t, func() bool {
		select {
		case _, ok := <-eventsCh:
			return !ok
		case <-time.After(10 * time.Millisecond):
			return false
		}
	}, time.Second, 10*time.Millisecond)
	_, ok := <-errsCh
	assert.False(t, ok, "cancellation should not surface a source error")
}

func TestMapDockerEventJSONRoundTrip(t *testing.T) {
	raw := events.Message{Type: "image", Action: "pull"}
	require.NoError(t, json.Unmarshal([]byte(`{"Type":"image","Action":"pull","Actor":{"ID":"id"},"timeNano":123}`), &raw))
	got := mapDockerEvent(raw)
	assert.Equal(t, "image", got.Type)
	assert.Equal(t, "pull", got.Action)
	assert.Equal(t, "id", got.ActorID)
	assert.True(t, time.Unix(0, 123).Equal(got.Timestamp), "timestamp = %v", got.Timestamp)
}
