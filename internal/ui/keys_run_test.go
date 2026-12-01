package ui

import (
	"testing"

	"github.com/charmbracelet/bubbles/key"
	"github.com/stretchr/testify/assert"
)

// runOtherBindings returns every binding declared on KeyMap except Run, plus the
// two bindings that intentionally share the physical `r` key with Run:
//
//   - Restart: `r` restarts the selected container on the container tab, while
//     `r` runs the selected image on the Images tab. The active tab decides
//     which one fires (see handleListKey), so sharing the key is by design.
//   - Retry: `r` retries the daemon probe, but only inside the daemon-error
//     view; it is unreachable from any resource list.
//
// Both are excluded from the same-tab conflict check for that reason.
func runOtherBindings(km KeyMap) []key.Binding {
	return []key.Binding{
		km.Up, km.Down, km.Top, km.Bottom,
		km.Inspect, km.Start, km.Stop,
		km.Remove, km.Logs, km.Stats, km.Exec, km.Follow,
		km.Compose, km.NextTab, km.PrevTab, km.NextResource, km.PrevResource,
		km.Filter, km.Pull, km.Prune, km.Create, km.Build, km.Tag,
		km.DiskUsage, km.PageUp, km.PageDown, km.Refresh,
		km.SwitchHost, km.EventsToggle, km.StartDaemon,
		km.Help, km.Back, km.Quit,
	}
}

// TestKeyMapRunBindingAndOverride pins the default `r` binding, proves it
// collides with no other same-tab binding, and checks the `run` override key.
func TestKeyMapRunBindingAndOverride(t *testing.T) {
	km := DefaultKeyMap(nil)
	assert.Equal(t, []string{"r"}, km.Run.Keys(), "Run 默认键应为 r")

	for _, other := range runOtherBindings(km) {
		assert.Empty(t, intersectKeys(km.Run.Keys(), other.Keys()),
			"%q must not also bind r", other.Help().Desc)
	}

	// Restart deliberately shares `r`: Images tab runs, container tab restarts.
	assert.Equal(t, []string{"r"}, km.Restart.Keys(),
		"Restart 与 Run 共用 r 是有意设计，不应被改动")

	assert.Equal(t, []string{"R"},
		DefaultKeyMap(map[string]string{"run": "R"}).Run.Keys(),
		"run 覆盖键应生效")
}
