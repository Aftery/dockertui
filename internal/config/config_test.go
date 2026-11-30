package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultConfigValid(t *testing.T) {
	cfg := Default()
	assert.Equal(t, "local", cfg.DefaultHost)
	assert.Equal(t, 2*time.Second, cfg.RefreshInterval)
	assert.False(t, cfg.AutoStartDocker)
	require.Len(t, cfg.Hosts, 1)
	assert.NoError(t, cfg.Validate())
}

func TestLoadExplicitMissingReturnsError(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	require.Error(t, err)
}

func TestLoadDefaultMissingReturnsDefault(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, Default(), cfg)
}

func TestLoadValidYAMLAndValidation(t *testing.T) {
	tmp := t.TempDir()
	ca, cert, key := writeFakeCerts(t, tmp)
	cfgPath := filepath.Join(tmp, "config.yaml")
	yamlContent := fmt.Sprintf(`
default_host: prod
refresh_interval: 3s
auto_start_docker: true
hosts:
  - name: local
    url: unix:///var/run/docker.sock
  - name: prod
    url: tcp://10.0.0.5:2376
    tls: true
    tls_ca: %s
    tls_cert: %s
    tls_key: %s
`, ca, cert, key)
	require.NoError(t, os.WriteFile(cfgPath, []byte(yamlContent), 0o600))

	cfg, err := Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, "prod", cfg.DefaultHost)
	assert.Equal(t, 3*time.Second, cfg.RefreshInterval)
	assert.True(t, cfg.AutoStartDocker)
	require.Len(t, cfg.Hosts, 2)
}

// TestLoadComposeFile: compose_file is an optional pass-through string. Config
// neither defaults nor validates it; the compose view probes the path on open.
func TestLoadComposeFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("compose_file: /tmp/app/compose.yaml\n"), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, "/tmp/app/compose.yaml", cfg.ComposeFile)
}

// writeFakeCerts creates placeholder TLS file paths so validation can stat them.
func writeFakeCerts(t *testing.T, dir string) (ca, cert, key string) {
	t.Helper()
	ca = filepath.Join(dir, "ca.pem")
	cert = filepath.Join(dir, "cert.pem")
	key = filepath.Join(dir, "key.pem")
	for _, p := range []string{ca, cert, key} {
		require.NoError(t, os.WriteFile(p, []byte("placeholder"), 0o600))
	}
	return ca, cert, key
}

func TestValidateRejectsInvalidConfigs(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Config)
		want string
	}{
		{
			name: "refresh interval too low",
			edit: func(c *Config) { c.RefreshInterval = 100 * time.Millisecond },
			want: "refresh_interval",
		},
		{
			name: "missing default host in hosts",
			edit: func(c *Config) { c.DefaultHost = "nonexistent" },
			want: "default_host",
		},
		{
			name: "duplicate host name",
			edit: func(c *Config) {
				c.Hosts = append(c.Hosts, HostConfig{Name: "local"})
			},
			want: "duplicated",
		},
		{
			name: "remote tcp without tls",
			edit: func(c *Config) {
				c.Hosts = append(c.Hosts, HostConfig{Name: "remote", URL: "tcp://10.0.0.5:2375", TLS: false})
			},
			want: "requires tls: true",
		},
		{
			name: "remote tcp missing tls_ca",
			edit: func(c *Config) {
				c.Hosts = append(c.Hosts, HostConfig{
					Name:    "remote",
					URL:     "tcp://10.0.0.5:2376",
					TLS:     true,
					TLSCert: "/c.pem",
					TLSKey:  "/k.pem",
				})
			},
			want: "tls_ca",
		},
		{
			name: "local unix host must not use tls",
			edit: func(c *Config) {
				c.Hosts[0] = HostConfig{
					Name:    "local",
					URL:     "unix:///var/run/docker.sock",
					TLS:     true,
					TLSCA:   "/path/ca.pem",
					TLSCert: "/path/cert.pem",
					TLSKey:  "/path/key.pem",
				}
			},
			want: "only valid for tcp:// hosts",
		},
		{
			name: "plaintext http rejected",
			edit: func(c *Config) {
				c.Hosts = append(c.Hosts, HostConfig{Name: "remote", URL: "http://10.0.0.5:2375"})
			},
			want: "plaintext http://",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.edit(&cfg)
			err := cfg.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestDetectLocalEndpoint(t *testing.T) {
	noEnv := func(string) string { return "" }

	t.Run("prefers DOCKER_HOST", func(t *testing.T) {
		url, fromEnv := detectLocalEndpoint("linux", func(k string) string {
			if k == "DOCKER_HOST" {
				return "unix:///custom/docker.sock"
			}
			return ""
		}, "/home/u", func(string) bool { return false })
		assert.Equal(t, "unix:///custom/docker.sock", url)
		assert.True(t, fromEnv)
	})

	t.Run("windows npipe", func(t *testing.T) {
		url, fromEnv := detectLocalEndpoint("windows", noEnv, `C:\Users\u`, func(string) bool { return false })
		assert.Equal(t, "npipe:////./pipe/docker_engine", url)
		assert.False(t, fromEnv)
	})

	t.Run("linux rootless fallback", func(t *testing.T) {
		url, fromEnv := detectLocalEndpoint("linux", func(k string) string {
			if k == "XDG_RUNTIME_DIR" {
				return "/run/user/1000"
			}
			return ""
		}, "/home/u", func(p string) bool {
			return p == "/run/user/1000/docker.sock"
		})
		assert.Equal(t, "unix:///run/user/1000/docker.sock", url)
		assert.False(t, fromEnv)
	})

	t.Run("darwin user socket", func(t *testing.T) {
		url, fromEnv := detectLocalEndpoint("darwin", noEnv, "/Users/u", func(p string) bool {
			return p == "/Users/u/.docker/run/docker.sock"
		})
		assert.Equal(t, "unix:///Users/u/.docker/run/docker.sock", url)
		assert.False(t, fromEnv)
	})
}

func TestResolveHost(t *testing.T) {
	cfg := Default()
	cfg.Hosts = append(cfg.Hosts, HostConfig{
		Name:    "prod",
		URL:     "tcp://10.0.0.5:2376",
		TLS:     true,
		TLSCA:   "/ca.pem",
		TLSCert: "/cert.pem",
		TLSKey:  "/key.pem",
	})

	h, fromEnv, err := cfg.ResolveHost("prod")
	require.NoError(t, err)
	assert.False(t, fromEnv)
	assert.Equal(t, "tcp://10.0.0.5:2376", h.URL)

	_, _, err = cfg.ResolveHost("tcp://10.0.0.5:2375")
	require.Error(t, err)

	_, _, err = cfg.ResolveHost("unknown")
	require.Error(t, err)
}
