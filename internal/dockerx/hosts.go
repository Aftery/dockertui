package dockerx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/aftery/dockertui/internal/config"
)

// HostManagerOptions configures a HostManager.
type HostManagerOptions struct {
	Config config.Config
	// FromEnv supplies environment variables for local endpoint detection. Nil uses os.Getenv.
	FromEnv func(string) string
	// HTTPClientFor optionally supplies a transport for a host (for tests).
	// Nil uses the Docker SDK's normal client construction.
	HTTPClientFor func(config.HostConfig) *http.Client
}

// HostManager owns independently configured Docker clients. Clients are created
// lazily and retained after switching so in-flight operations are not interrupted;
// only Close closes them. All methods are safe for concurrent use.
type HostManager struct {
	mu            sync.RWMutex
	hosts         []config.HostConfig
	hostsByName   map[string]config.HostConfig
	hostNames     []string
	currentName   string
	clients       map[string]Client
	creating      map[string]chan struct{}
	fromEnv       func(string) string
	httpClientFor func(config.HostConfig) *http.Client
	closed        bool
	closeErr      error
}

// NewHostManager validates host identities/defaults without connecting to any daemon.
// Empty URLs are resolved lazily from the injected environment.
func NewHostManager(opts HostManagerOptions) (*HostManager, error) {
	cfg := opts.Config
	if len(cfg.Hosts) == 0 {
		return nil, errors.New("docker hosts must contain at least one entry")
	}
	if cfg.DefaultHost == "" {
		cfg.DefaultHost = cfg.Hosts[0].Name
	}

	fromEnv := opts.FromEnv
	if fromEnv == nil {
		fromEnv = os.Getenv
	}
	m := &HostManager{
		hosts:         append([]config.HostConfig(nil), cfg.Hosts...),
		hostsByName:   make(map[string]config.HostConfig, len(cfg.Hosts)),
		hostNames:     make([]string, 0, len(cfg.Hosts)),
		currentName:   cfg.DefaultHost,
		clients:       make(map[string]Client),
		creating:      make(map[string]chan struct{}),
		fromEnv:       fromEnv,
		httpClientFor: opts.HTTPClientFor,
	}
	for _, host := range cfg.Hosts {
		name := host.Name
		if strings.TrimSpace(name) == "" {
			return nil, errors.New("docker host name must not be empty")
		}
		if _, exists := m.hostsByName[name]; exists {
			return nil, fmt.Errorf("docker host %q is duplicated", name)
		}
		m.hostsByName[name] = host
		m.hostNames = append(m.hostNames, name)
	}
	if _, ok := m.hostsByName[cfg.DefaultHost]; !ok {
		return nil, fmt.Errorf("default docker host %q not found in hosts", cfg.DefaultHost)
	}
	return m, nil
}

// Current returns the lazily-created current client. It never pings the daemon.
// If client construction fails, the resolved host and a nil client are returned.
func (m *HostManager) Current() (config.HostConfig, Client) {
	return m.currentClient()
}

func (m *HostManager) currentClient() (config.HostConfig, Client) {
	m.mu.RLock()
	name := m.currentName
	host, ok := m.hostsByName[name]
	cli := m.clients[name]
	closed := m.closed
	m.mu.RUnlock()
	if !ok {
		return config.HostConfig{Name: name}, nil
	}
	host = m.resolveHost(host)
	if cli != nil || closed {
		return host, cli
	}
	host, cli, err := m.client(context.Background(), name)
	if err != nil {
		return host, nil
	}
	return host, cli
}

// CurrentHost returns the resolved configuration of the current host.
func (m *HostManager) CurrentHost() config.HostConfig {
	host, _ := m.currentClient()
	return host
}

// Switch makes name current only after its client responds to Ping. The old client
// remains cached and usable by in-flight operations until HostManager.Close.
func (m *HostManager) Switch(ctx context.Context, name string) (config.HostConfig, Client, error) {
	host, cli, err := m.client(ctx, name)
	if err != nil {
		return config.HostConfig{}, nil, m.hostError(name, "create client", err)
	}
	if err := cli.Ping(ctx); err != nil {
		return config.HostConfig{}, nil, m.hostError(name, "switch", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return config.HostConfig{}, nil, m.hostError(name, "switch", errors.New("host manager is closed"))
	}
	m.currentName = name
	return host, cli, nil
}

// Hosts returns a copy of the configured host configurations in config order.
func (m *HostManager) Hosts() []config.HostConfig {
	m.mu.RLock()
	hosts := append([]config.HostConfig(nil), m.hosts...)
	m.mu.RUnlock()
	for i := range hosts {
		hosts[i] = m.resolveHost(hosts[i])
	}
	return hosts
}

// Close closes every cached client exactly once and is safe to call repeatedly.
// Client.Close calls run outside the manager lock; a client whose construction
// finishes after Close is closed by the construction path instead of published.
func (m *HostManager) Close() error {
	m.mu.Lock()
	if m.closed {
		err := m.closeErr
		m.mu.Unlock()
		return err
	}
	m.closed = true
	clients := make(map[string]Client, len(m.clients))
	for name, cli := range m.clients {
		clients[name] = cli
	}
	m.clients = make(map[string]Client)
	m.mu.Unlock()

	var errs []error
	for name, cli := range clients {
		if err := cli.Close(); err != nil {
			errs = append(errs, m.hostError(name, "close client", err))
		}
	}
	err := errors.Join(errs...)
	m.mu.Lock()
	m.closeErr = err
	m.mu.Unlock()
	return err
}

// client serializes lazy client creation per host without holding the manager
// mutex during SDK construction or environment detection. Waiters share the
// in-flight construction and honor their own context.
func (m *HostManager) client(ctx context.Context, name string) (config.HostConfig, Client, error) {
	// A full Lock is required here, not RLock: the miss path writes m.creating,
	// and writing a map under RLock is a fatal runtime error in Go.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return config.HostConfig{}, nil, errors.New("host manager is closed")
	}
	host, ok := m.hostsByName[name]
	if !ok {
		m.mu.Unlock()
		return config.HostConfig{}, nil, fmt.Errorf("docker host %q not found in config", name)
	}
	if cli, exists := m.clients[name]; exists {
		m.mu.Unlock()
		return m.resolveHost(host), cli, nil
	}
	if done, creating := m.creating[name]; creating {
		m.mu.Unlock()
		select {
		case <-done:
			return m.client(ctx, name)
		case <-ctx.Done():
			return m.resolveHost(host), nil, ctx.Err()
		}
	}
	done := make(chan struct{})
	m.creating[name] = done
	m.mu.Unlock()

	// Environment detection and SDK construction run outside the lock so a slow
	// resolver or dialer cannot stall Current/Switch on other hosts.
	host = m.resolveHost(host)
	cli, err := m.createClient(name, host)

	m.mu.Lock()
	delete(m.creating, name)
	if err == nil && m.closed {
		err = errors.New("host manager closed while creating client")
		_ = cli.Close()
	} else if err == nil {
		m.clients[name] = cli
	}
	m.mu.Unlock()
	close(done)
	// hostError re-locks the manager, so it must run outside m.mu: calling it
	// while the write lock above is held would self-deadlock the RWMutex.
	if err != nil {
		return host, nil, m.hostError(name, "create client", err)
	}
	return host, cli, nil
}

func (m *HostManager) createClient(name string, host config.HostConfig) (Client, error) {
	opts := Options{Host: host, UseEnv: false}
	if m.httpClientFor != nil {
		opts.HTTPClient = m.httpClientFor(host)
	}
	cli, err := New(opts)
	if err != nil {
		return nil, fmt.Errorf("docker host %q (%s): %w", name, host.URL, err)
	}
	return cli, nil
}

// resolveHost applies local environment detection only to hosts with an empty URL.
func (m *HostManager) resolveHost(host config.HostConfig) config.HostConfig {
	if strings.TrimSpace(host.URL) != "" {
		return host
	}
	home, _ := os.UserHomeDir()
	url, _ := config.DetectLocalEndpointWith(runtime.GOOS, m.fromEnv, home, func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	})
	host.URL = url
	return host
}

func (m *HostManager) hostError(name, operation string, err error) error {
	m.mu.RLock()
	host, ok := m.hostsByName[name]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("docker host %q (%s): %w", name, operation, err)
	}
	return fmt.Errorf("docker host %q (%s, %s): %w", name, operation, m.resolveHost(host).URL, err)
}
