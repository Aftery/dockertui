package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoadExecDetachKeysDefault: a config file that omits exec_detach_keys must
// still get the documented default, not an empty string (which would make the
// session undetachable).
func TestLoadExecDetachKeysDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("refresh_interval: 2s\n"), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, DefaultExecDetachKeys, cfg.ExecDetachKeys)
}

// TestLoadExecDetachKeysOverride.
func TestLoadExecDetachKeysOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("exec_detach_keys: \"ctrl+]\"\n"), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, "ctrl+]", cfg.ExecDetachKeys)
}

// TestLoadExecDetachKeysBlankFallsBack: a blank value is treated as unset.
func TestLoadExecDetachKeysBlankFallsBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte("exec_detach_keys: \"   \"\n"), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, DefaultExecDetachKeys, cfg.ExecDetachKeys)
}

// TestDefaultConfigRefreshesAndDetachKeys stay in sync with the docs.
func TestDefaultConfigHasExecDefaults(t *testing.T) {
	cfg := Default()
	assert.Equal(t, DefaultRefreshInterval, cfg.RefreshInterval)
	assert.Equal(t, DefaultExecDetachKeys, cfg.ExecDetachKeys)
	assert.Equal(t, "ctrl+],esc", DefaultExecDetachKeys)
	assert.Greater(t, int64(MinRefreshInterval), int64(0))
	assert.Equal(t, 2*time.Second, DefaultRefreshInterval)
}
