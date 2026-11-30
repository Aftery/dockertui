package ui

import (
	"testing"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
)

// TestKeyMapPhase4BExecBinding pins the default and the override for the exec
// key. `e` must not collide with anything that already acts on the container
// list (Enter/l/t/s/S/r/d/p/n/b/T/D/E/R/h/q).
func TestKeyMapPhase4BExecBinding(t *testing.T) {
	km := DefaultKeyMap(nil)

	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}}, km.Exec))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'E'}}, km.Exec), "case sensitive")
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}}, km.Quit))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}}, km.Inspect))

	others := []key.Binding{
		km.Up, km.Down, km.Top, km.Bottom, km.Inspect, km.Start, km.Stop, km.Restart,
		km.Remove, km.Logs, km.Stats, km.Follow, km.Filter, km.Pull, km.Prune,
		km.Create, km.Build, km.Tag, km.DiskUsage, km.Refresh, km.SwitchHost,
		km.EventsToggle, km.Help, km.Back, km.Quit,
	}
	for _, b := range others {
		assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}}, b),
			"%v must not also bind e", b.Help().Desc)
	}
}

// TestKeyMapPhase4BExecOverride.
func TestKeyMapPhase4BExecOverride(t *testing.T) {
	km := DefaultKeyMap(map[string]string{"exec": "ctrl+g"})

	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlG}, km.Exec))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}}, km.Exec))
}
