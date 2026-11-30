package ui

import (
	"testing"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
)

func TestDefaultKeyMapAndOverrides(t *testing.T) {
	km := DefaultKeyMap(nil)

	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyEnter}, km.Inspect))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}}, km.Start))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}}, km.Stop))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}}, km.Stop))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}, km.Restart))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}}, km.Remove))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}}, km.Logs))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}}, km.Stats))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}}, km.Follow))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyTab}, km.NextTab))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyShiftTab}, km.PrevTab))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}}, km.Refresh))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlR}, km.Refresh))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}}, km.Help))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyEsc}, km.Back))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}}, km.Quit))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyCtrlC}, km.Quit))
	// Esc should be Back, not Quit.
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyEsc}, km.Quit))

	overridden := DefaultKeyMap(map[string]string{
		"remove":  "D, delete",
		"refresh": "F5",
		"quit":    "Q",
	})
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}}, overridden.Remove))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyDelete}, overridden.Remove))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}}, overridden.Remove))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyF5}, overridden.Refresh))
	assert.True(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Q'}}, overridden.Quit))
	assert.False(t, key.Matches(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}}, overridden.Quit))
}

func TestThemeProgressBarAndStyles(t *testing.T) {
	th := DefaultTheme(nil)
	barZero := th.RenderProgressBar(0, 10)
	barHalf := th.RenderProgressBar(50, 10)
	barOver := th.RenderProgressBar(250, 10)

	assert.Contains(t, barZero, "░░░░░░░░░░")
	assert.Contains(t, barHalf, "█████")
	assert.Contains(t, barOver, "██████████")
	assert.Equal(t, "", th.RenderProgressBar(50, 0))
}
