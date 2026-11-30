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

func TestFormatRelativeTime(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{"zero", time.Time{}, "-"},
		{"just-now", now.Add(-20 * time.Second), "刚刚"},
		{"under-one-minute", now.Add(-59 * time.Second), "刚刚"},
		{"one-minute", now.Add(-time.Minute), "1分钟前"},
		{"future", now.Add(2 * time.Hour), "刚刚"},
		{"minutes", now.Add(-3 * time.Minute), "3分钟前"},
		{"minutes-boundary", now.Add(-59 * time.Minute), "59分钟前"},
		{"hours", now.Add(-5 * time.Hour), "5小时前"},
		{"days", now.Add(-3 * 24 * time.Hour), "3天前"},
		{"months", now.Add(-65 * 24 * time.Hour), "2个月前"},
		{"years", now.Add(-800 * 24 * time.Hour), "2年前"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, FormatRelativeTime(tc.at, now))
		})
	}

	// A zero `now` falls back to the wall clock rather than reporting nonsense.
	assert.NotEmpty(t, FormatRelativeTime(now.Add(-time.Hour), time.Time{}))
}

func TestResourceColumnsShapeAndWidths(t *testing.T) {
	cases := []struct {
		kind   int
		titles []string
	}{
		{ResourceImages, []string{"仓库:标签", "镜像ID", "大小", "创建时间", "容器数"}},
		{ResourceNetworks, []string{"名称", "驱动", "作用域", "容器数", "标记"}},
		{ResourceVolumes, []string{"名称", "驱动", "挂载点", "大小"}},
	}
	for _, tc := range cases {
		for _, width := range []int{80, 120, 200} {
			cols := ResourceColumns(tc.kind, width)
			require.Len(t, cols, len(tc.titles), "kind %d width %d", tc.kind, width)
			for i, c := range cols {
				assert.Equal(t, tc.titles[i], c.Title)
				assert.Greater(t, c.Width, 0, "column %q must have positive width", c.Title)
			}
			// Columns + the two-space separators must fit the terminal width.
			total := 0
			for _, c := range cols {
				total += c.Width
			}
			total += 2 * (len(cols) - 1)
			assert.LessOrEqual(t, total, width, "kind %d width %d: row overflows (%d cells)", tc.kind, width, total)
		}

		// 40 columns is a realistic narrow terminal: widths stay positive and
		// the combined layout remains safe even though minimums exceed the view.
		narrow40 := ResourceColumns(tc.kind, 40)
		require.Len(t, narrow40, len(tc.titles))
		for _, c := range narrow40 {
			assert.Greater(t, c.Width, 0)
		}
		assert.NotPanics(t, func() {
			_ = RenderResourceTable(nil, narrow40, 0, 0, 3, DefaultTheme(nil), time.Now())
		})

		// Below the summed minimum widths the layout degrades to the minimums
		// rather than dropping columns entirely.
		// rather than dropping columns entirely.
		narrow := ResourceColumns(tc.kind, 30)
		require.Len(t, narrow, len(tc.titles))
		for _, c := range narrow {
			assert.GreaterOrEqual(t, c.Width, 7)
		}
	}
}

func TestResourceColumnsContainersDelegatesToPhase1(t *testing.T) {
	assert.Equal(t, ContainerColumns(120), ResourceColumns(ResourceContainers, 120))
}

func TestImageRowsFormatting(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	images := []dockerx.ImageSummary{
		{
			ID: "sha256:deadbeef", ShortID: "deadbeef0000",
			RepoTags: []string{"redis:7", "redis:latest"},
			Size:     116 * 1024 * 1024, Created: now.Add(-3 * time.Hour), Containers: 2,
		},
		{
			ID: "sha256:cafebabe", ShortID: "cafebabe0000",
			RepoTags: nil, Size: 0, Created: now.Add(-48 * time.Hour), Containers: -1, Dangling: true,
		},
	}
	rows := ImageRows(images, now)
	require.Len(t, rows, 2)

	assert.Equal(t, "redis:7, redis:latest", rows[0].Cells[ImageColTag])
	assert.Equal(t, "deadbeef0000", rows[0].Cells[ImageColID])
	assert.Equal(t, "116.0 MiB", rows[0].Cells[ImageColSize])
	assert.Equal(t, "2", rows[0].Cells[ImageColContainer])
	assert.Equal(t, ImageColCreated, rows[0].RelativeCol, "created column must be recomputed per render")

	// Dangling/unknown values degrade to dashes rather than "0 B"/"-1".
	assert.Equal(t, "-", rows[1].Cells[ImageColTag])
	assert.Equal(t, "-", rows[1].Cells[ImageColSize])
	assert.Equal(t, "-", rows[1].Cells[ImageColContainer])
	assert.True(t, rows[1].RelativeAt.Equal(now.Add(-48*time.Hour)))
}

func TestNetworkRowsFormatting(t *testing.T) {
	rows := NetworkRows([]dockerx.NetworkSummary{
		{Name: "app-net", Driver: "bridge", Scope: "local", Internal: true, Attachable: true, Containers: 2},
		{Name: "host", Driver: "", Scope: "", Containers: 0},
	})
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"app-net", "bridge", "local", "2", "internal,attachable"}, rows[0].Cells)
	assert.Equal(t, []string{"host", "-", "-", "0", "-"}, rows[1].Cells)
	assert.Equal(t, -1, rows[0].StateCell, "networks have no state badge")
}

func TestVolumeRowsFormatting(t *testing.T) {
	rows := VolumeRows([]dockerx.VolumeSummary{
		{Name: "pgdata", Driver: "local", Mountpoint: "/var/lib/docker/volumes/pgdata/_data", SizeBytes: 64 * 1024 * 1024},
		{Name: "cache", Driver: "local", Mountpoint: "/mnt/cache", SizeBytes: -1},
	})
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"pgdata", "local", "/var/lib/docker/volumes/pgdata/_data", "64.0 MiB"}, rows[0].Cells)
	assert.Equal(t, "-", rows[1].Cells[3], "unavailable UsageData must render as a dash")
}

func TestContainerRowsPreserveStateBadge(t *testing.T) {
	now := time.Now()
	rows := ContainerRows([]dockerx.ContainerSummary{
		{Name: "web", Image: "nginx", State: "running", Status: "Up 2 hours"},
	}, now)
	require.Len(t, rows, 1)
	assert.Equal(t, 2, rows[0].StateCell)
	assert.Equal(t, "running", rows[0].State)
	assert.Equal(t, "Up 2 hours", rows[0].Cells[4])
}

func TestRenderResourceTableAlignmentWithWideContent(t *testing.T) {
	now := time.Now()
	theme := DefaultTheme(nil)

	cases := []struct {
		kind int
		rows ResourceRows
	}{
		{ResourceImages, ImageRows([]dockerx.ImageSummary{
			{ShortID: "aaaabbbbcccc", RepoTags: []string{"registry.example.com/团队/超长镜像名称:v1.2.3"},
				Size: 900 * 1024 * 1024, Created: now.Add(-30 * time.Hour), Containers: 12},
			{ShortID: "dddd00001111", Size: 1024, Created: now.Add(-time.Minute), Containers: 0},
		}, now)},
		{ResourceNetworks, NetworkRows([]dockerx.NetworkSummary{
			{Name: "很长的中文网络名称用于测试截断行为", Driver: "bridge", Scope: "local", Internal: true, Containers: 9},
			{Name: "host", Driver: "host", Scope: "local"},
		})},
		{ResourceVolumes, VolumeRows([]dockerx.VolumeSummary{
			{Name: "很长的中文卷名称用于测试", Driver: "local", Mountpoint: "/var/lib/docker/volumes/很长的路径/_data", SizeBytes: 2048},
			{Name: "short", Driver: "local", Mountpoint: "/mnt/short", SizeBytes: -1},
		})},
	}

	for _, tc := range cases {
		// A narrow terminal forces truncation of the long CJK values.
		cols := ResourceColumns(tc.kind, 80)
		out := RenderResourceTable(tc.rows, cols, 0, 0, 10, theme, now)
		lines := strings.Split(out, "\n")
		require.GreaterOrEqual(t, len(lines), 3, "kind %d must render header + rows", tc.kind)

		headerW := lipgloss.Width(lines[0])
		for _, l := range lines[1:] {
			if strings.TrimSpace(l) == "" {
				continue
			}
			assert.Equal(t, headerW, lipgloss.Width(l),
				"kind %d: every row must match the header width for alignment: %q", tc.kind, l)
		}
		// Long CJK content must be truncated, not overflow the column.
		assert.NotContains(t, out, "registry.example.com/团队/超长镜像名称:v1.2.3")
		assert.NotContains(t, out, "很长的中文网络名称用于测试截断行为")
		assert.NotContains(t, out, "很长的中文卷名称用于测试")
	}
}

func TestRenderResourceTableRelativeTimeRefreshesWithNow(t *testing.T) {
	theme := DefaultTheme(nil)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	created := now.Add(-30 * time.Minute)
	images := []dockerx.ImageSummary{{ShortID: "abc", RepoTags: []string{"redis:7"}, Size: 1024, Created: created, Containers: 1}}

	cols := ResourceColumns(ResourceImages, 120)
	rows := ImageRows(images, now)

	out1 := RenderResourceTable(rows, cols, -1, 0, 5, theme, now)
	assert.Contains(t, out1, "30分钟前")

	// Same rows re-rendered later show an updated age without re-fetching:
	// the relative column is recomputed from the render-time clock.
	out2 := RenderResourceTable(rows, cols, -1, 0, 5, theme, now.Add(60*time.Minute))
	assert.Contains(t, out2, "1小时前")
}

func TestRenderResourceTableScrollingAndEmpty(t *testing.T) {
	theme := DefaultTheme(nil)
	now := time.Now()
	cols := ResourceColumns(ResourceVolumes, 120)

	// Empty list keeps the header and shows a hint.
	out := RenderResourceTable(nil, cols, 0, 0, 10, theme, now)
	assert.Contains(t, strings.Split(out, "\n")[0], "名称")
	assert.Contains(t, out, "当前列表为空")

	// Offset past the end is clamped instead of producing a blank body.
	var rows ResourceRows
	for i := 0; i < 5; i++ {
		rows = append(rows, ResourceRow{Cells: []string{"vol", "local", "/mnt", "-"}, StateCell: -1, RelativeCol: -1})
	}
	out = RenderResourceTable(rows, cols, 0, 99, 3, theme, now)
	assert.Contains(t, out, "vol")

	// Cursor beyond the slice and a negative offset are both clamped safely;
	// the selected row is never highlighted outside the rendered range.
	out = RenderResourceTable(rows, cols, 99, -10, 3, theme, now)
	assert.Contains(t, out, "vol")
	assert.NotPanics(t, func() { _ = RenderResourceTable(nil, cols, 99, -10, 3, theme, now) })

	// bodyHeight with a selected row still renders inside the window.
	out = RenderResourceTable(rows, cols, 4, 3, 2, theme, now)
	assert.Contains(t, out, "vol")
	assert.Equal(t, "", RenderResourceTable(rows, nil, 0, 0, 5, theme, now))
}

func TestRenderResourceTableStateColoring(t *testing.T) {
	theme := DefaultTheme(nil)
	cols := ContainerColumns(120)
	rows := ContainerRows([]dockerx.ContainerSummary{
		{Name: "web", Image: "nginx", State: "running", Status: "Up 1 hour"},
	}, time.Now())
	out := RenderResourceTable(rows, cols, -1, 0, 5, theme, time.Now())
	assert.Contains(t, out, "running")
	// The selected row is rendered as plain padded cells so nested resets can
	// never break the row highlight; both variants keep identical widths.
	selected := RenderResourceTable(rows, cols, 0, 0, 5, theme, time.Now())
	assert.Contains(t, selected, "running")
	assert.Equal(t, lipgloss.Width(strings.Split(out, "\n")[1]), lipgloss.Width(strings.Split(selected, "\n")[1]))
}

func TestResourceRowNormalizeCellsPadsMissingColumns(t *testing.T) {
	// A row with fewer cells than columns must not panic or misalign.
	theme := DefaultTheme(nil)
	cols := ResourceColumns(ResourceVolumes, 120)
	rows := ResourceRows{{Cells: []string{"only-name"}, StateCell: -1, RelativeCol: -1}}
	out := RenderResourceTable(rows, cols, 0, 0, 5, theme, time.Now())
	assert.Contains(t, out, "only-name")
	lines := strings.Split(out, "\n")
	require.GreaterOrEqual(t, len(lines), 2)
	assert.Equal(t, lipgloss.Width(lines[0]), lipgloss.Width(lines[1]))
}
