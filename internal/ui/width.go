package ui

import (
	"regexp"

	"github.com/charmbracelet/lipgloss"
)

var ansiPattern = regexp.MustCompile("\x1b\\[[0-9;]*[a-zA-Z]")

// PlainWidth returns the display width of s with ANSI escape sequences removed.
// Use it when measuring strings that may already carry styling.
func PlainWidth(s string) int {
	if s == "" {
		return 0
	}
	if !ansiPattern.MatchString(s) {
		return lipgloss.Width(s)
	}
	return lipgloss.Width(ansiPattern.ReplaceAllString(s, ""))
}
