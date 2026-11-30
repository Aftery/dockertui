package ui

import (
	"strings"
)

// PadDisplay pads s with spaces on the right to reach the given number of
// terminal cells (wide CJK runes count as two, ANSI escapes count as zero).
// Text wider than width is returned unchanged so callers can decide whether to
// truncate it first.
func PadDisplay(s string, width int) string {
	if width <= 0 {
		return s
	}
	if pad := width - PlainWidth(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}
