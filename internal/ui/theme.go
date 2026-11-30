// Package ui provides Lipgloss themes, keybindings, table formatting, and display helpers.
package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Theme holds all Lipgloss styles used by dockertui views.
type Theme struct {
	Header      lipgloss.Style
	ActiveTab   lipgloss.Style
	InactiveTab lipgloss.Style
	StatusBar   lipgloss.Style
	StatusOK    lipgloss.Style
	StatusError lipgloss.Style
	ErrorBox    lipgloss.Style
	ErrorTitle  lipgloss.Style
	Hint        lipgloss.Style
	TableHeader lipgloss.Style
	SelectedRow lipgloss.Style

	// Toast notifications.
	ToastInfo    lipgloss.Style
	ToastSuccess lipgloss.Style
	ToastError   lipgloss.Style

	// Confirmation modal dialog.
	ConfirmBox    lipgloss.Style
	ConfirmTitle  lipgloss.Style
	ConfirmPrompt lipgloss.Style
	ConfirmWarn   lipgloss.Style

	// Host picker modal dialog.
	HostPickerBox      lipgloss.Style
	HostPickerTitle    lipgloss.Style
	HostPickerCurrent  lipgloss.Style
	HostPickerItem     lipgloss.Style
	HostPickerSelected lipgloss.Style

	// Detail view key-value and sub-tabs.
	DetailTabActive   lipgloss.Style
	DetailTabInactive lipgloss.Style
	DetailLabel       lipgloss.Style
	DetailValue       lipgloss.Style
	DetailSection     lipgloss.Style

	// Log stream prefixes and timestamps.
	LogStdout    lipgloss.Style
	LogStderr    lipgloss.Style
	LogTTY       lipgloss.Style
	LogTimestamp lipgloss.Style

	// Progress/bar rendering.
	ProgressFilled lipgloss.Style
	ProgressEmpty  lipgloss.Style

	// Help overlay.
	HelpBox     lipgloss.Style
	HelpTitle   lipgloss.Style
	HelpSection lipgloss.Style
	HelpKey     lipgloss.Style
	HelpDesc    lipgloss.Style

	stateColors map[string]lipgloss.Color
}

// DefaultTheme builds a Theme with optional state color overrides from config.
func DefaultTheme(overrides map[string]string) Theme {
	colors := map[string]lipgloss.Color{
		"running":    lipgloss.Color("#22C55E"),
		"exited":     lipgloss.Color("#6B7280"),
		"created":    lipgloss.Color("#6B7280"),
		"restarting": lipgloss.Color("#F59E0B"),
		"paused":     lipgloss.Color("#F59E0B"),
		"dead":       lipgloss.Color("#EF4444"),
		"removing":   lipgloss.Color("#EF4444"),
	}
	for k, v := range overrides {
		if v != "" {
			colors[strings.ToLower(k)] = lipgloss.Color(v)
		}
	}

	return Theme{
		Header: lipgloss.NewStyle().
			Bold(true).
			Padding(0, 1),
		ActiveTab: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0F172A")).
			Background(lipgloss.Color("#38BDF8")).
			Padding(0, 1),
		InactiveTab: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#94A3B8")).
			Padding(0, 1),
		StatusBar: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CBD5E1")).
			Background(lipgloss.Color("#1E293B")).
			Padding(0, 1),
		StatusOK: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#22C55E")),
		StatusError: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#EF4444")),
		ErrorBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#EF4444")).
			Padding(1, 2),
		ErrorTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#EF4444")),
		Hint: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#94A3B8")),
		TableHeader: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#E2E8F0")).
			BorderStyle(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color("#334155")).
			BorderBottom(true),
		SelectedRow: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F8FAFC")).
			Background(lipgloss.Color("#334155")),
		ToastInfo: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#38BDF8")).
			Background(lipgloss.Color("#0F172A")).
			Bold(true).
			Padding(0, 1),
		ToastSuccess: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#22C55E")).
			Background(lipgloss.Color("#0F172A")).
			Bold(true).
			Padding(0, 1),
		ToastError: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#EF4444")).
			Background(lipgloss.Color("#0F172A")).
			Bold(true).
			Padding(0, 1),
		ConfirmBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#F59E0B")).
			Padding(1, 2),
		ConfirmTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#F59E0B")),
		ConfirmPrompt: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#E2E8F0")),
		ConfirmWarn: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#EF4444")).
			Bold(true),
		HostPickerBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#38BDF8")).
			Padding(1, 2),
		HostPickerTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#38BDF8")),
		HostPickerCurrent: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#22C55E")),
		HostPickerItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#E2E8F0")),
		HostPickerSelected: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0F172A")).
			Background(lipgloss.Color("#38BDF8")),
		DetailTabActive: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#0F172A")).
			Background(lipgloss.Color("#38BDF8")).
			Padding(0, 1),
		DetailTabInactive: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#94A3B8")).
			Padding(0, 1),
		DetailLabel: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#94A3B8")),
		DetailValue: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#F8FAFC")),
		DetailSection: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#38BDF8")),
		LogStdout: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#38BDF8")).
			Bold(true),
		LogStderr: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#EF4444")).
			Bold(true),
		LogTTY: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#22C55E")).
			Bold(true),
		LogTimestamp: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#64748B")),
		ProgressFilled: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#38BDF8")),
		ProgressEmpty: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#334155")),
		HelpBox: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("#38BDF8")).
			Padding(1, 2),
		HelpTitle: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#38BDF8")),
		HelpSection: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#E2E8F0")),
		HelpKey: lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("#38BDF8")),
		HelpDesc: lipgloss.NewStyle().
			Foreground(lipgloss.Color("#CBD5E1")),
		stateColors: colors,
	}
}

// RenderProgressBar renders a horizontal percentage bar of the given cell width.
func (t Theme) RenderProgressBar(percent float64, width int) string {
	if width <= 0 {
		return ""
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := int((percent / 100.0) * float64(width))
	if filled > width {
		filled = width
	}
	empty := width - filled
	return "[" + t.ProgressFilled.Render(strings.Repeat("█", filled)) + t.ProgressEmpty.Render(strings.Repeat("░", empty)) + "]"
}

// StateStyle returns the Lipgloss style for a Docker container state.
func (t Theme) StateStyle(state string) lipgloss.Style {
	c, ok := t.stateColors[strings.ToLower(state)]
	if !ok {
		c = lipgloss.Color("#94A3B8")
	}
	return lipgloss.NewStyle().Foreground(c).Bold(true)
}

// StateBadge renders a colored state label for table cells.
func (t Theme) StateBadge(state string) string {
	if state == "" {
		state = "unknown"
	}
	return t.StateStyle(state).Render(state)
}
