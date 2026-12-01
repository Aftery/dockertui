package model

import (
	tea "github.com/charmbracelet/bubbletea"
)

// handleMouseMsg routes raw mouse events. Mouse is only meaningful on the list
// view; when any modal/input owns the screen we swallow the event so a click can
// never cross a modal boundary.
func (m App) handleMouseMsg(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.modalOpen() || m.view != viewContainers {
		return m, nil
	}

	ev := tea.MouseEvent(msg)
	switch {
	case ev.IsWheel():
		switch ev.Button {
		case tea.MouseButtonWheelUp:
			m.moveCursor(-3)
		case tea.MouseButtonWheelDown:
			m.moveCursor(3)
		}
		return m, nil

	case ev.Button == tea.MouseButtonLeft && ev.Action == tea.MouseActionPress:
		// Row y == 0 is the table header; the tab bar is at the top of the body.
		if y, ok := m.mouseToRow(ev.Y); ok {
			m.setCursor(m.offset() + y)
			return m, nil
		}
		if tab, ok := m.mouseToTab(ev.X); ok && tab != m.resource {
			return m.switchResource(tab)
		}
	}

	return m, nil
}

// modalOpen reports whether any overlay that must not receive mouse events is
// open. It deliberately excludes nothing: every full-screen/key-capturing state
// is listed here.
func (m App) modalOpen() bool {
	return m.confirm.open ||
		m.pruneModal.open ||
		m.help.open ||
		m.resDetail.open ||
		m.hostPicker.open ||
		m.filterActive ||
		m.pull.promptOpen ||
		m.buildForm.open ||
		m.createForm.open ||
		m.runForm.open ||
		m.execForm.open ||
		m.execOutput.open ||
		m.compose.open
}

// mouseToRow converts a screen Y coordinate into a table row index (0-based,
// relative to the current scroll offset). The header line is the first line of
// the table area; the tab bar and status line are excluded by the caller's
// layout knowledge.
func (m App) mouseToRow(y int) (int, bool) {
	// Body layout: line 0 = tab bar, line 1 = blank, then optional status lines,
	// then the table header + rows.
	headerY := 2 + m.listExtraLines()
	if y < headerY+1 {
		return -1, false
	}
	row := y - headerY - 1
	if row < 0 || row >= m.tableBodyHeight() {
		return -1, false
	}
	if m.offset()+row >= m.itemCount() {
		return -1, false
	}
	return row, true
}

// mouseToTab maps an X coordinate to a resource tab, if the click lands on one.
// Tab labels are "Containers", "Images", "Networks", "Volumes", separated by a
// single space and preceded by the "dockertui" title. This is a best-effort
// coordinate mapping; the cursor select path remains fully keyboard-driven.
func (m App) mouseToTab(x int) (resourceKind, bool) {
	title := "dockertui  "
	x -= len(title)
	if x < 0 {
		return resContainers, false
	}
	pos := 0
	for i := resourceKind(0); i < resCount; i++ {
		w := len(resourceTabs[i])
		if x >= pos && x < pos+w {
			return i, true
		}
		pos += w + 1 // label + single space separator
	}
	return resContainers, false
}
