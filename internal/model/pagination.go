package model

import (
	"fmt"

	"github.com/aftery/dockertui/internal/ui"
)

// paginationLimit is the number of filtered rows shown per page. Above it the
// list switches from continuous scrolling to paged windows.
const paginationLimit = 500

// paged reports whether the active resource's filtered list exceeds one page.
func (m App) paged() bool {
	return m.itemCount() > paginationLimit
}

func (m App) pageStart() int {
	return m.page[m.resource] * paginationLimit
}

func (m App) pageEnd() int {
	end := m.pageStart() + paginationLimit
	if n := m.itemCount(); end > n {
		end = n
	}
	return end
}

func (m App) pageCount() int {
	n := m.itemCount()
	if n == 0 {
		return 1
	}
	return (n + paginationLimit - 1) / paginationLimit
}

// clampPage keeps the per-resource page index within [0, pageCount-1].
func (m *App) clampPage() {
	if m.page[m.resource] < 0 {
		m.page[m.resource] = 0
	}
	if last := m.pageCount() - 1; m.page[m.resource] > last {
		m.page[m.resource] = last
	}
}

// pageUp moves to the previous page (clamped) and anchors the cursor at its start.
func (m *App) pageUp() {
	if m.page[m.resource] > 0 {
		m.page[m.resource]--
	}
	m.clampPage()
	m.setCursor(m.pageStart())
}

// pageDown moves to the next page (clamped) and anchors the cursor at its start.
func (m *App) pageDown() {
	if m.page[m.resource] < m.pageCount()-1 {
		m.page[m.resource]++
	}
	m.clampPage()
	m.setCursor(m.pageStart())
}

// moveCursorWindow moves the cursor by delta within the current page window.
func (m *App) moveCursorWindow(delta int) {
	if m.itemCount() == 0 {
		m.cursors[m.resource] = 0
		m.offsets[m.resource] = 0
		m.page[m.resource] = 0
		return
	}
	m.clampPage()
	start := m.pageStart()
	end := m.pageEnd()
	m.cursors[m.resource] += delta
	if m.cursors[m.resource] < start {
		m.cursors[m.resource] = start
	}
	if m.cursors[m.resource] >= end {
		m.cursors[m.resource] = end - 1
	}
	m.adjustOffset()
}

// pageIndicator returns "第 x/y 页" when paged, or "" otherwise.
func (m App) pageIndicator() string {
	if !m.paged() {
		return ""
	}
	return fmt.Sprintf("第 %d/%d 页", m.page[m.resource]+1, m.pageCount())
}

// renderWindowedTable renders the active table, applying the pagination window.
func (m App) renderWindowedTable(rows ui.ResourceRows, cols []ui.Column) string {
	if !m.paged() {
		return ui.RenderResourceTable(rows, cols, m.cursor(), m.offset(),
			m.tableBodyHeight(), m.theme, m.now())
	}

	start := m.pageStart()
	end := m.pageEnd()
	if end > len(rows) {
		end = len(rows)
	}
	if start > end {
		start = end
	}
	window := rows[start:end]

	// Window-relative cursor/offset so the generic renderer scrolls within the page.
	localCursor := m.cursor() - start
	if localCursor < 0 {
		localCursor = 0
	}
	if localCursor >= len(window) {
		localCursor = len(window) - 1
	}
	bodyH := m.tableBodyHeight()
	localOffset := localCursor - bodyH + 1
	if localOffset < 0 {
		localOffset = 0
	}

	return ui.RenderResourceTable(window, cols, localCursor, localOffset,
		bodyH, m.theme, m.now())
}
