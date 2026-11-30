package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/charmbracelet/lipgloss"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTruncateDisplayWideRunes(t *testing.T) {
	// Wide CJK runes count as two cells.
	assert.Equal(t, "中文", TruncateDisplay("中文", 4))
	assert.Equal(t, "中...", TruncateDisplay("中文中文", 5)) // limit=2 cells -> "中"
	assert.Equal(t, "", TruncateDisplay("abc", 0))
	assert.Equal(t, "ab", TruncateDisplay("abcdef", 2)) // max<=3 branch
	// ASCII still appends ellipsis.
	assert.Equal(t, "abc...", TruncateDisplay("abcdefgh", 6))
	// Mixed: exactly at limit not truncated.
	assert.Equal(t, "a中", TruncateDisplay("a中", 3))
}

func TestPadDisplayWideRunes(t *testing.T) {
	padded := PadDisplay("中", 6)
	assert.Equal(t, 6, lipgloss.Width(padded))
	assert.True(t, strings.HasSuffix(padded, "    ")) // 4 trailing spaces
	assert.Equal(t, "x", PadDisplay("x", 0))
	assert.Equal(t, "toolong", PadDisplay("toolong", 3))
}

func TestRenderContainerTableColumnAlignmentWithWideContent(t *testing.T) {
	cols := ContainerColumns(100)
	require.Len(t, cols, 5)

	containers := []dockerx.ContainerSummary{
		{ShortID: "abc123", Name: "很长的中文容器名称测试用例", Image: "registry.example.com/very/long/image:tag99", State: "running", Status: "Up 2 hours"},
		{ShortID: "def456", Name: "plain-name", Image: "alpine", State: "exited", Status: "Exited (0)"},
	}

	theme := DefaultTheme(nil)
	out := RenderContainerTable(containers, cols, 0, 0, 10, theme, time.Now())
	lines := strings.Split(out, "\n")
	require.GreaterOrEqual(t, len(lines), 3)

	// Each rendered row must have identical terminal-cell width.
	headerW := lipgloss.Width(lines[0])
	for _, l := range lines[1:] {
		if strings.TrimSpace(l) == "" {
			continue
		}
		assert.Equal(t, headerW, lipgloss.Width(l), "row width must match header width for alignment: %q", l)
	}

	// Long wide content must be truncated, never overflow its column.
	// The rendered name cell (first column) is exactly cols[0].Width cells wide
	// because renderCell pads to width; verify the full source name is absent.
	assert.NotContains(t, out, "很长的中文容器名称测试用例")
}

func TestRenderContainerTableEmptyList(t *testing.T) {
	theme := DefaultTheme(nil)
	out := RenderContainerTable(nil, ContainerColumns(100), 0, 0, 10, theme, time.Now())
	assert.Contains(t, out, "当前没有容器")
	// Still renders the header row first.
	first := strings.Split(out, "\n")[0]
	assert.Contains(t, first, "名称")
}

func TestRenderContainerTableTooFewColumns(t *testing.T) {
	theme := DefaultTheme(nil)
	assert.Equal(t, "", RenderContainerTable(nil, nil, 0, 0, 10, theme, time.Now()))
}

func TestRenderProgressBarClamping(t *testing.T) {
	th := DefaultTheme(nil)
	neg := th.RenderProgressBar(-10, 8)
	assert.Equal(t, 10, lipgloss.Width(neg)) // "[" + 8 + "]"
	assert.NotContains(t, neg, "█")

	// Width 1: zero or full.
	assert.Equal(t, 3, lipgloss.Width(th.RenderProgressBar(0, 1)))
	full := th.RenderProgressBar(100, 1)
	assert.Contains(t, full, "█")
	// 99.9% at width 1 floors to 0 filled cells.
	assert.NotContains(t, th.RenderProgressBar(99.9, 1), "█")
}

func TestContainerColumnsMinimalWidth(t *testing.T) {
	cols := ContainerColumns(20) // below 60 floor clamps to 60
	total := 0
	for _, c := range cols {
		if c.Width < 11 {
			t.Fatalf("column %q width %d below minimum", c.Title, c.Width)
		}
		total += c.Width
	}
	assert.GreaterOrEqual(t, total, 60)
}
