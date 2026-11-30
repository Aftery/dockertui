package ui

import (
	"testing"

	"github.com/charmbracelet/bubbles/key"
	"github.com/stretchr/testify/assert"
)

// composeOtherBindings returns every binding declared on KeyMap except Compose.
// Listing them all (rather than a hand-picked subset) means the conflict check
// automatically covers future bindings that are added here.
func composeOtherBindings(km KeyMap) []key.Binding {
	return []key.Binding{
		km.Up, km.Down, km.Top, km.Bottom,
		km.Inspect, km.Start, km.Stop, km.Restart,
		km.Remove, km.Logs, km.Stats, km.Exec, km.Follow,
		km.NextTab, km.PrevTab, km.NextResource, km.PrevResource,
		km.Filter, km.Pull, km.Prune, km.Create, km.Build, km.Tag,
		km.DiskUsage, km.PageUp, km.PageDown, km.Refresh,
		km.SwitchHost, km.EventsToggle, km.Retry, km.StartDaemon,
		km.Help, km.Back, km.Quit,
	}
}

// intersectKeys returns the keys present in both slices.
func intersectKeys(a, b []string) []string {
	set := make(map[string]struct{}, len(b))
	for _, k := range b {
		set[k] = struct{}{}
	}
	var out []string
	for _, k := range a {
		if _, ok := set[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// TestKeyMapPhase5ComposeBindingAndOverride pins the default `C` binding, proves
// it collides with none of the existing bindings, and checks the `compose`
// override key.
func TestKeyMapPhase5ComposeBindingAndOverride(t *testing.T) {
	km := DefaultKeyMap(nil)
	assert.Contains(t, km.Compose.Keys(), "C")

	for _, other := range composeOtherBindings(km) {
		assert.Empty(t, intersectKeys(km.Compose.Keys(), other.Keys()),
			"%q must not also bind C", other.Help().Desc)
	}

	assert.Equal(t, []string{"ctrl+p"},
		DefaultKeyMap(map[string]string{"compose": "ctrl+p"}).Compose.Keys())
}
