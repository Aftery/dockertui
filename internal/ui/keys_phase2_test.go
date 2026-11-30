package ui

import (
	"testing"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
)

func TestKeyMapPhase2ResourceBindings(t *testing.T) {
	km := DefaultKeyMap(nil)

	// Resource tabs reuse the physical Tab keys but are separate bindings from
	// the detail sub-tabs.
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyTab}, km.NextResource))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyShiftTab}, km.PrevResource))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyTab}, km.NextTab))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyShiftTab}, km.PrevTab))

	// Enter must not cycle resources (it opens details).
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyEnter}, km.NextResource))

	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}}, km.Filter))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}}, km.Pull))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}}, km.Prune))

	// Shift+p must not be confused with the lowercase prune binding.
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}}, km.Prune))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}}, km.Pull))
}

func TestKeyMapPhase2Overrides(t *testing.T) {
	km := DefaultKeyMap(map[string]string{
		"next_resource": "ctrl+n",
		"prev_resource": "ctrl+p",
		"filter":        "ctrl+f",
		"pull":          "ctrl+p_pull",
		"prune":         "ctrl+x",
	})

	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlN}, km.NextResource))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlP}, km.PrevResource))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlF}, km.Filter))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlX}, km.Prune))

	// Defaults no longer fire once overridden.
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyTab}, km.NextResource))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}}, km.Filter))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}}, km.Prune))

	// The detail sub-tabs keep Tab, because overrides are independent.
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyTab}, km.NextTab))
}

func TestKeyMapResourceOverridesFallBackToTabOverrides(t *testing.T) {
	// A user who only overrides next_tab still gets consistent resource tabs,
	// unless they explicitly provide next_resource.
	km := DefaultKeyMap(map[string]string{"next_tab": "ctrl+n", "prev_tab": "ctrl+p"})
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlN}, km.NextResource))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlP}, km.PrevResource))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyTab}, km.NextResource))

	km2 := DefaultKeyMap(map[string]string{
		"next_tab":      "ctrl+n",
		"next_resource": "ctrl+t",
	})
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlT}, km2.NextResource))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlN}, km2.NextTab))
}
