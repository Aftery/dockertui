package ui

import (
	"strconv"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/charmbracelet/lipgloss"
)

// Resource kind identifiers. They mirror the model's resourceKind constants so
// the ui package can stay free of model types.
const (
	ResourceContainers = iota
	ResourceImages
	ResourceNetworks
	ResourceVolumes
)

// ResourceRow is one pre-formatted table row shared by every resource table.
//
// StateCell selects the cell rendered with the theme's container-state coloring
// (-1 when the row has no state badge). RelativeCol/RelativeAt optionally mark a
// cell that must be re-rendered as a relative timestamp against the caller's
// `now`, so "3分钟前" stays accurate on every repaint instead of freezing at the
// value captured when the list was fetched.
type ResourceRow struct {
	Cells       []string
	StateCell   int
	State       string
	RelativeCol int
	RelativeAt  time.Time
}

// ResourceRows is a list of generic table rows.
type ResourceRows []ResourceRow

// Column index constants for the image table, exported so callers and tests can
// refer to the relative-timestamp column without magic numbers.
const (
	ImageColTag       = 0
	ImageColID        = 1
	ImageColSize      = 2
	ImageColCreated   = 3
	ImageColContainer = 4
)

// ResourceColumns computes display-width-aware column widths for a resource
// table. kind is one of ResourceContainers/ResourceImages/ResourceNetworks/
// ResourceVolumes.
func ResourceColumns(kind int, totalWidth int) []Column {
	switch kind {
	case ResourceImages:
		return proportionalColumns(totalWidth,
			[]string{"仓库:标签", "镜像ID", "大小", "创建时间", "容器数"},
			[]int{14, 12, 9, 12, 7},
			[]int{40, 18, 12, 20, 10},
		)
	case ResourceNetworks:
		return proportionalColumns(totalWidth,
			[]string{"名称", "驱动", "作用域", "容器数", "标记"},
			[]int{12, 9, 9, 7, 15},
			[]int{36, 16, 14, 9, 25},
		)
	case ResourceVolumes:
		return proportionalColumns(totalWidth,
			[]string{"名称", "驱动", "挂载点", "大小"},
			[]int{14, 9, 20, 10},
			[]int{30, 14, 42, 16},
		)
	default:
		return ContainerColumns(totalWidth)
	}
}

// proportionalColumns sizes columns by weight while honouring per-column
// minimums and keeping the total row width equal to the terminal width minus
// the two-space separators between columns.
func proportionalColumns(totalWidth int, titles []string, minWidths, weights []int) []Column {
	n := len(titles)
	if n == 0 || len(minWidths) != n || len(weights) != n {
		return nil
	}

	gaps := 2 * (n - 1)
	usable := totalWidth - gaps

	minTotal := 0
	for _, m := range minWidths {
		minTotal += m
	}
	if usable < minTotal {
		usable = minTotal
	}

	weightTotal := 0
	for _, w := range weights {
		weightTotal += w
	}
	if weightTotal <= 0 {
		weightTotal = n
	}

	widths := make([]int, n)
	for i := range widths {
		widths[i] = usable * weights[i] / weightTotal
		if widths[i] < minWidths[i] {
			widths[i] = minWidths[i]
		}
	}

	// Reconcile integer rounding so the row is exactly `usable` cells wide.
	// Every branch changes diff by one, so the loop always terminates.
	diff := usable - sumInts(widths)
	for diff != 0 {
		if diff > 0 {
			widths[widestIndex(weights)]++
			diff--
			continue
		}
		idx := -1
		for i := range widths {
			if widths[i] > minWidths[i] && (idx == -1 || widths[i] > widths[idx]) {
				idx = i
			}
		}
		if idx == -1 {
			// Everything is already at its minimum width; a slightly wider row
			// is preferable to invisible columns.
			break
		}
		widths[idx]--
		diff++
	}

	cols := make([]Column, n)
	for i := range cols {
		cols[i] = Column{Title: titles[i], Width: widths[i]}
	}
	return cols
}

// ImageRows maps image summaries into generic table rows.
func ImageRows(images []dockerx.ImageSummary, now time.Time) ResourceRows {
	rows := make(ResourceRows, 0, len(images))
	for _, img := range images {
		tag := "-"
		if len(img.RepoTags) > 0 && strings.TrimSpace(img.RepoTags[0]) != "" {
			tag = strings.Join(img.RepoTags, ", ")
		}
		size := "-"
		if img.Size > 0 {
			size = FormatBytes(uint64(img.Size))
		}
		containers := "-"
		if img.Containers >= 0 {
			containers = strconv.FormatInt(img.Containers, 10)
		}
		rows = append(rows, ResourceRow{
			Cells:       []string{tag, img.ShortID, size, "", containers},
			StateCell:   -1,
			RelativeCol: ImageColCreated,
			RelativeAt:  img.Created,
		})
	}
	return rows
}

// NetworkRows maps network summaries into generic table rows.
func NetworkRows(networks []dockerx.NetworkSummary) ResourceRows {
	rows := make(ResourceRows, 0, len(networks))
	for _, nw := range networks {
		flags := make([]string, 0, 2)
		if nw.Internal {
			flags = append(flags, "internal")
		}
		if nw.Attachable {
			flags = append(flags, "attachable")
		}
		flagText := "-"
		if len(flags) > 0 {
			flagText = strings.Join(flags, ",")
		}
		containerCount := "-"
		if nw.Containers >= 0 {
			containerCount = strconv.Itoa(nw.Containers)
		}
		rows = append(rows, ResourceRow{
			Cells: []string{
				nw.Name,
				dashIfEmpty(nw.Driver),
				dashIfEmpty(nw.Scope),
				containerCount,
				flagText,
			},
			StateCell:   -1,
			RelativeCol: -1,
		})
	}
	return rows
}

// VolumeRows maps volume summaries into generic table rows.
func VolumeRows(volumes []dockerx.VolumeSummary) ResourceRows {
	rows := make(ResourceRows, 0, len(volumes))
	for _, vol := range volumes {
		size := "-"
		if vol.SizeBytes > 0 {
			size = FormatBytes(uint64(vol.SizeBytes))
		}
		rows = append(rows, ResourceRow{
			Cells: []string{
				vol.Name,
				dashIfEmpty(vol.Driver),
				dashIfEmpty(vol.Mountpoint),
				size,
			},
			StateCell:   -1,
			RelativeCol: -1,
		})
	}
	return rows
}

// RenderResourceTable renders a scrollable resource table with display-width
// safe truncation. now is used to refresh cells flagged via RelativeCol so
// relative timestamps never go stale.
func RenderResourceTable(
	rows ResourceRows,
	cols []Column,
	cursor int,
	offset int,
	bodyHeight int,
	theme Theme,
	now time.Time,
) string {
	return renderResourceTable(rows, cols, cursor, offset, bodyHeight, theme, now,
		"当前列表为空（Tab 切换资源，R 刷新）")
}

// ContainerRows maps container summaries into generic table rows. Rows carry a
// state badge (column 2) so the renderer colourises them.
func ContainerRows(containers []dockerx.ContainerSummary, now time.Time) ResourceRows {
	if now.IsZero() {
		now = time.Now()
	}
	rows := make(ResourceRows, 0, len(containers))
	for _, c := range containers {
		runtimeText := c.Status
		if runtimeText == "" && !c.Created.IsZero() {
			runtimeText = FormatDuration(now.Sub(c.Created))
		}
		rows = append(rows, ResourceRow{
			Cells: []string{
				c.Name,
				c.Image,
				c.State,
				FormatPorts(c.Ports),
				runtimeText,
			},
			StateCell:   2,
			State:       c.State,
			RelativeCol: -1,
		})
	}
	return rows
}

// RenderContainerTable renders the Phase 1 container list. It is implemented on
// top of the generic renderer so every resource table shares one code path.
func RenderContainerTable(
	containers []dockerx.ContainerSummary,
	cols []Column,
	cursor int,
	offset int,
	bodyHeight int,
	theme Theme,
	now time.Time,
) string {
	if len(cols) < 5 {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	return renderResourceTable(ContainerRows(containers, now), cols, cursor, offset,
		bodyHeight, theme, now, "当前没有容器（运行中或已停止）")
}

func renderResourceTable(
	rows ResourceRows,
	cols []Column,
	cursor int,
	offset int,
	bodyHeight int,
	theme Theme,
	now time.Time,
	emptyHint string,
) string {
	if len(cols) == 0 {
		return ""
	}
	if bodyHeight < 1 {
		bodyHeight = 1
	}
	if now.IsZero() {
		now = time.Now()
	}

	headerCells := make([]string, len(cols))
	for i, c := range cols {
		headerCells[i] = renderCell(c.Title, c.Width, lipgloss.NewStyle())
	}
	header := theme.TableHeader.Render(strings.Join(headerCells, "  "))

	if len(rows) == 0 {
		empty := theme.Hint.Padding(1, 1).Render(emptyHint)
		return header + "\n" + empty
	}

	if offset < 0 {
		offset = 0
	}
	if offset > len(rows)-1 {
		offset = len(rows) - 1
	}
	if cursor < 0 {
		cursor = 0
	}
	end := offset + bodyHeight
	if end > len(rows) {
		end = len(rows)
	}

	lines := make([]string, 0, end-offset+1)
	lines = append(lines, header)

	for idx := offset; idx < end; idx++ {
		row := rows[idx]
		cells := normalizeCells(row, len(cols), now)

		if idx == cursor {
			// Render the selected row from plain padded cells so nested ANSI
			// resets inside a state badge cannot break the row highlight.
			plain := make([]string, len(cols))
			for i, text := range cells {
				plain[i] = renderCell(text, cols[i].Width, lipgloss.NewStyle())
			}
			lines = append(lines, theme.SelectedRow.Render(strings.Join(plain, "  ")))
			continue
		}

		styled := make([]string, len(cols))
		for i, text := range cells {
			style := lipgloss.NewStyle()
			if i == row.StateCell {
				style = theme.StateStyle(row.State)
			}
			styled[i] = renderCell(text, cols[i].Width, style)
		}
		lines = append(lines, strings.Join(styled, "  "))
	}

	return strings.Join(lines, "\n")
}

// normalizeCells copies a row's cells to the column count, refreshing the
// relative-time column against now.
func normalizeCells(row ResourceRow, colCount int, now time.Time) []string {
	cells := make([]string, colCount)
	for i := 0; i < colCount; i++ {
		if i < len(row.Cells) {
			cells[i] = row.Cells[i]
		}
	}
	if row.RelativeCol >= 0 && row.RelativeCol < colCount {
		cells[row.RelativeCol] = FormatRelativeTime(row.RelativeAt, now)
	}
	return cells
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func sumInts(v []int) int {
	total := 0
	for _, x := range v {
		total += x
	}
	return total
}

func widestIndex(weights []int) int {
	idx := 0
	for i := 1; i < len(weights); i++ {
		if weights[i] > weights[idx] {
			idx = i
		}
	}
	return idx
}
