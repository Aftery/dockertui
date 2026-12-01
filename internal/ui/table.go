package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
)

// Column describes a table column title and fixed display (cell) width.
type Column struct {
	Title string
	Width int
}

// ContainerColumns computes responsive column widths for the container table.
// Widths are measured in terminal cells, so CJK column titles stay aligned.
func ContainerColumns(totalWidth int) []Column {
	if totalWidth < 60 {
		totalWidth = 60
	}
	// Reserve 2 spaces gap per column separator (4 gaps = 8 chars) plus outer padding.
	usable := totalWidth - 10
	if usable < 48 {
		usable = 48
	}

	stateW := 11
	runtimeW := 20
	nameW := usable * 24 / 100
	imageW := usable * 26 / 100
	portsW := usable - nameW - imageW - stateW - runtimeW

	if nameW < 12 {
		nameW = 12
	}
	if imageW < 14 {
		imageW = 14
	}
	if portsW < 12 {
		portsW = 12
	}

	return []Column{
		{Title: "名称", Width: nameW},
		{Title: "镜像", Width: imageW},
		{Title: "状态", Width: stateW},
		{Title: "端口", Width: portsW},
		{Title: "运行时长", Width: runtimeW},
	}
}

// TruncateDisplay shortens s to at most limit terminal cells, appending "..." when
// truncation occurs. Wide (CJK) runes count as two cells and ANSI escape
// sequences count as zero, so already-styled strings stay intact.
func TruncateDisplay(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if PlainWidth(s) <= limit {
		return s
	}
	if limit <= 3 {
		return cutByCells(s, limit, "")
	}
	return cutByCells(s, limit-3, "...")
}

// cutByCells keeps at most limit display cells of s, preserving ANSI sequences,
// then appends suffix.
func cutByCells(s string, limit int, suffix string) string {
	var b strings.Builder
	used := 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			// Copy a full ANSI escape sequence without counting its width.
			if loc := ansiPattern.FindStringIndex(s[i:]); loc != nil && loc[0] == 0 {
				b.WriteString(s[i : i+loc[1]])
				i += loc[1]
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		w := lipgloss.Width(string(r))
		if used+w > limit {
			break
		}
		b.WriteString(s[i : i+size])
		used += w
		i += size
	}
	return b.String() + suffix
}

// renderCell truncates and pads text to exactly width terminal cells, then applies
// style to the padded result so ANSI sequences can never shift column alignment.
func renderCell(text string, width int, style lipgloss.Style) string {
	return style.Render(PadDisplay(TruncateDisplay(text, width), width))
}

// RenderContainerTable lives in resource_table.go: every resource table shares
// the same generic renderer so truncation, padding and scrolling stay
// consistent across Containers/Images/Networks/Volumes.
