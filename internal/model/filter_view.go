package model

import (
	tea "github.com/charmbracelet/bubbletea"
)

// openFilter activates the inline filter editor for the current resource list.
func (m App) openFilter() (tea.Model, tea.Cmd) {
	m.filterActive = true
	m.filterInput.setValue(m.filter)
	cmd := m.filterInput.focus()
	return m, cmd
}

// handleFilterKey routes every key to the filter input while it is active.
//
// This is the key-isolation guarantee from the plan: while the filter editor has
// focus, printable keys (q, s, r, d, ?, j, k ...) are consumed by the textinput
// and never reach the global shortcut handling.
func (m App) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		// Esc abandons the filter entirely and returns to normal navigation.
		m.filterActive = false
		m.filter = ""
		m.filterInput.reset()
		m.clampCursor()
		return m, nil
	case tea.KeyEnter:
		// Enter keeps the typed filter applied but gives navigation keys back.
		m.filterActive = false
		m.filterInput.blur()
		m.filter = m.filterInput.value()
		m.clampCursor()
		return m, nil
	}

	cmd := m.filterInput.update(msg)
	m.filter = m.filterInput.value()
	// Re-clamp live so the selection never dangles past the filtered list.
	m.clampCursor()
	return m, cmd
}
