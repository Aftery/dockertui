package ui

import (
	"testing"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
)

func TestKeyMapPhase4ABindings(t *testing.T) {
	km := DefaultKeyMap(nil)

	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}}, km.Create))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}}, km.Build))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'T'}}, km.Tag))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}}, km.DiskUsage))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyPgUp}, km.PageUp))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyPgDown}, km.PageDown))

	// Case sensitivity: b != B, T != t, D != d, n != N.
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'B'}}, km.Build))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}}, km.Tag))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}}, km.DiskUsage))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}}, km.Create))
}

func TestKeyMapPhase4AOverrides(t *testing.T) {
	km := DefaultKeyMap(map[string]string{
		"create":     "ctrl+n",
		"build":      "ctrl+b",
		"tag":        "ctrl+t",
		"disk_usage": "ctrl+d",
		"page_up":    "ctrl+u",
		"page_down":  "ctrl+v",
	})

	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlN}, km.Create))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlB}, km.Build))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlT}, km.Tag))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlD}, km.DiskUsage))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlU}, km.PageUp))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlV}, km.PageDown))

	// Defaults no longer fire.
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}}, km.Create))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}}, km.Build))
}
