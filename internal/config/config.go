// Package config manages dockertui configuration loading, defaults, validation,
// and cross-platform local Docker socket resolution.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// MinRefreshInterval prevents overly aggressive polling against Docker daemons.
	MinRefreshInterval = 500 * time.Millisecond
	// DefaultRefreshInterval is the default container list refresh cadence.
	DefaultRefreshInterval = 2 * time.Second
	// DefaultHostName is the built-in local host entry name.
	DefaultHostName = "local"
)

// Config defines the application configuration loaded from config.yaml.
type Config struct {
	DefaultHost     string            `yaml:"default_host"`
	RefreshInterval time.Duration     `yaml:"refresh_interval"`
	AutoStartDocker bool              `yaml:"auto_start_docker"`
	Hosts           []HostConfig      `yaml:"hosts"`
	Theme           map[string]string `yaml:"theme"`
	Keybindings     map[string]string `yaml:"keybindings"`
	// ExecDetachKeys lists the keys that detach an interactive exec session,
	// comma separated. Defaults to DefaultExecDetachKeys.
	ExecDetachKeys string `yaml:"exec_detach_keys"`
	// ComposeFile optionally points at a Compose file. Empty means the compose
	// view auto-detects one; config does not resolve or validate the path.
	ComposeFile string `yaml:"compose_file"`
}

// DefaultExecDetachKeys detaches with Ctrl+] anywhere, or with a standalone Esc.
// Esc only counts when it arrives alone, so escape sequences (arrows, Alt+key)
// still reach the container; set "ctrl+]" to keep Esc usable inside vim/less.
const DefaultExecDetachKeys = "ctrl+],esc"

// HostConfig defines a single Docker daemon endpoint.
type HostConfig struct {
	Name    string `yaml:"name"`
	URL     string `yaml:"url"`
	TLS     bool   `yaml:"tls"`
	TLSCA   string `yaml:"tls_ca"`
	TLSCert string `yaml:"tls_cert"`
	TLSKey  string `yaml:"tls_key"`
}

// Default returns a Config populated with built-in safe defaults.
func Default() Config {
	return Config{
		DefaultHost:     DefaultHostName,
		RefreshInterval: DefaultRefreshInterval,
		AutoStartDocker: false,
		ExecDetachKeys:  DefaultExecDetachKeys,
		Hosts: []HostConfig{
			{
				Name: DefaultHostName,
				URL:  "",
			},
		},
		Theme:       map[string]string{},
		Keybindings: map[string]string{},
	}
}

// DefaultPath returns the standard user configuration path (~/.config/dockertui/config.yaml).
func DefaultPath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "dockertui", "config.yaml")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "dockertui", "config.yaml")
	}
	return filepath.Join(home, ".config", "dockertui", "config.yaml")
}

// Load reads configuration from path. When path is empty, DefaultPath() is checked
// and missing files gracefully return Default(). If an explicit path is provided and
// missing, an error is returned.
func Load(path string) (Config, error) {
	explicit := path != ""
	if !explicit {
		path = DefaultPath()
	}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			cfg := Default()
			return cfg, cfg.Validate()
		}
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	cfg := Default()
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %q: %w", path, err)
	}

	if cfg.Theme == nil {
		cfg.Theme = map[string]string{}
	}
	if cfg.Keybindings == nil {
		cfg.Keybindings = map[string]string{}
	}
	if len(cfg.Hosts) == 0 {
		cfg.Hosts = Default().Hosts
	}
	if cfg.DefaultHost == "" {
		cfg.DefaultHost = cfg.Hosts[0].Name
	}
	if strings.TrimSpace(cfg.ExecDetachKeys) == "" {
		cfg.ExecDetachKeys = DefaultExecDetachKeys
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("validate config %q: %w", path, err)
	}
	return cfg, nil
}

// Validate verifies configuration invariants and TLS requirements for remote hosts.
func (c Config) Validate() error {
	if c.RefreshInterval < MinRefreshInterval {
		return fmt.Errorf("refresh_interval (%s) must be at least %s", c.RefreshInterval, MinRefreshInterval)
	}
	if len(c.Hosts) == 0 {
		return errors.New("hosts must contain at least one entry")
	}

	seen := make(map[string]struct{}, len(c.Hosts))
	defaultFound := false
	for i, h := range c.Hosts {
		if strings.TrimSpace(h.Name) == "" {
			return fmt.Errorf("hosts[%d].name must not be empty", i)
		}
		if _, dup := seen[h.Name]; dup {
			return fmt.Errorf("hosts[%d].name %q is duplicated", i, h.Name)
		}
		seen[h.Name] = struct{}{}
		if h.Name == c.DefaultHost {
			defaultFound = true
		}
		if err := validateHost(i, h); err != nil {
			return err
		}
	}

	if !defaultFound {
		return fmt.Errorf("default_host %q not found in hosts", c.DefaultHost)
	}
	return nil
}

func validateHost(idx int, h HostConfig) error {
	url := strings.TrimSpace(h.URL)
	if strings.HasPrefix(url, "http://") {
		return fmt.Errorf("hosts[%d] (%s): plaintext http:// is not allowed; use tcp:// with tls: true", idx, h.Name)
	}

	remote := strings.HasPrefix(url, "tcp://") || strings.HasPrefix(url, "https://")
	if remote {
		if !h.TLS {
			return fmt.Errorf("hosts[%d] (%s): remote tcp:// host requires tls: true", idx, h.Name)
		}
		required := []struct {
			field string
			path  string
		}{
			{"tls_ca", h.TLSCA},
			{"tls_cert", h.TLSCert},
			{"tls_key", h.TLSKey},
		}
		for _, req := range required {
			if strings.TrimSpace(req.path) == "" {
				return fmt.Errorf("hosts[%d] (%s): %s is required when tls is enabled", idx, h.Name, req.field)
			}
		}
		for _, req := range required {
			if _, err := os.Stat(req.path); err != nil {
				return fmt.Errorf("hosts[%d] (%s): %s file is not readable (%s): %w", idx, h.Name, req.field, req.path, err)
			}
		}
		return nil
	}

	// Local transports (unix://, npipe://, empty) talk to a local socket or pipe and
	// must never carry TLS material: enabling it would make the client fail to build
	// a TLS config against a path that is irrelevant to the local socket.
	if h.TLS || strings.TrimSpace(h.TLSCA) != "" || strings.TrimSpace(h.TLSCert) != "" || strings.TrimSpace(h.TLSKey) != "" {
		return fmt.Errorf(
			"hosts[%d] (%s): tls settings are only valid for tcp:// hosts; remove tls/tls_ca/tls_cert/tls_key (local %q needs no TLS)",
			idx, h.Name, url,
		)
	}
	return nil
}

// HostByName returns the configured HostConfig matching name.
func (c Config) HostByName(name string) (HostConfig, bool) {
	for _, h := range c.Hosts {
		if h.Name == name {
			return h, true
		}
	}
	return HostConfig{}, false
}

// ResolveHost selects the effective host (with optional CLI override) and resolves
// empty local URLs to a platform-appropriate Docker endpoint.
// The second return value indicates whether the URL came from implicit environment/default probing.
func (c Config) ResolveHost(override string) (HostConfig, bool, error) {
	target := c.DefaultHost
	if strings.TrimSpace(override) != "" {
		target = strings.TrimSpace(override)
	}

	if h, ok := c.HostByName(target); ok {
		if strings.TrimSpace(h.URL) == "" {
			resolved, fromEnv := DetectLocalEndpoint()
			h.URL = resolved
			return h, fromEnv, nil
		}
		return h, false, nil
	}

	// Allow direct local socket/npipe overrides via --host, while rejecting unencrypted remote TCP.
	if strings.Contains(target, "://") {
		if strings.HasPrefix(target, "tcp://") || strings.HasPrefix(target, "http://") {
			return HostConfig{}, false, fmt.Errorf("direct --host %q requires TLS configuration in config.yaml", target)
		}
		return HostConfig{Name: target, URL: target}, false, nil
	}

	return HostConfig{}, false, fmt.Errorf("host %q not found in config", target)
}

// DetectLocalEndpoint probes the local Docker endpoint for the current OS.
// The boolean result reports whether DOCKER_HOST was used.
func DetectLocalEndpoint() (string, bool) {
	home, _ := os.UserHomeDir()
	return DetectLocalEndpointWith(runtime.GOOS, os.Getenv, home, fileExists)
}

// DetectLocalEndpointWith probes a local Docker endpoint using injected platform,
// environment, home-directory, and filesystem dependencies. It is primarily useful
// for deterministic cross-platform tests and host-manager environment isolation.
func DetectLocalEndpointWith(goos string, getenv func(string) string, home string, exists func(string) bool) (string, bool) {
	return detectLocalEndpoint(goos, getenv, home, exists)
}

func detectLocalEndpoint(goos string, getenv func(string) string, home string, exists func(string) bool) (string, bool) {
	if envHost := strings.TrimSpace(getenv("DOCKER_HOST")); envHost != "" {
		return envHost, true
	}

	switch goos {
	case "windows":
		return "npipe:////./pipe/docker_engine", false
	case "darwin":
		candidates := []string{"/var/run/docker.sock"}
		if home != "" {
			candidates = append(candidates, filepath.Join(home, ".docker", "run", "docker.sock"))
		}
		for _, p := range candidates {
			if exists(p) {
				return "unix://" + p, false
			}
		}
		return "unix:///var/run/docker.sock", false
	default:
		candidates := []string{"/var/run/docker.sock"}
		if xdg := strings.TrimSpace(getenv("XDG_RUNTIME_DIR")); xdg != "" {
			candidates = append(candidates, filepath.Join(xdg, "docker.sock"))
		}
		if home != "" {
			candidates = append(candidates, filepath.Join(home, ".docker", "run", "docker.sock"))
		}
		for _, p := range candidates {
			if exists(p) {
				return "unix://" + p, false
			}
		}
		return "unix:///var/run/docker.sock", false
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
