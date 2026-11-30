package model

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// resourceDetail is a read-only key-value overlay for Images, Networks and
// Volumes. It captures all keys while open; Esc/q closes it.
type resourceDetail struct {
	open   bool
	kind   resourceKind
	title  string
	lines  []kvPair
	scroll int
}

type kvPair struct {
	label string
	value string
}

// labelWidth keeps every value column aligned regardless of the (CJK) label.
const labelWidth = 18

func (r *resourceDetail) close() {
	r.open = false
	r.kind = resContainers
	r.title = ""
	r.lines = nil
	r.scroll = 0
}

func (r *resourceDetail) openImage(img dockerx.ImageSummary) {
	tags := img.RepoTags
	if len(tags) == 0 {
		tags = []string{"<none>:<none>"}
	}
	pairs := []kvPair{
		{"镜像ID", dashIfBlank(img.ID)},
		{"短ID", dashIfBlank(img.ShortID)},
		{"仓库:标签", strings.Join(tags, ", ")},
		{"大小", formatImageSize(img.Size)},
		{"创建时间", formatImageCreated(img.Created)},
		{"容器数", formatOptionalCount(img.Containers)},
		{"悬空镜像", boolLabel(img.Dangling)},
	}
	r.show(resImages, "镜像详情: "+tags[0], pairs)
}

func (r *resourceDetail) openNetwork(nw dockerx.NetworkSummary) {
	pairs := []kvPair{
		{"网络ID", dashIfBlank(nw.ID)},
		{"短ID", dashIfBlank(nw.ShortID)},
		{"名称", dashIfBlank(nw.Name)},
		{"驱动", dashIfBlank(nw.Driver)},
		{"作用域", dashIfBlank(nw.Scope)},
		{"容器数", fmt.Sprintf("%d", nw.Containers)},
		{"内部网络", boolLabel(nw.Internal)},
		{"可附加", boolLabel(nw.Attachable)},
	}
	r.show(resNetworks, "网络详情: "+nw.Name, pairs)
}

func (r *resourceDetail) openVolume(vol dockerx.VolumeSummary) {
	pairs := []kvPair{
		{"名称", dashIfBlank(vol.Name)},
		{"驱动", dashIfBlank(vol.Driver)},
		{"挂载点", dashIfBlank(vol.Mountpoint)},
		{"作用域", dashIfBlank(vol.Scope)},
		{"创建时间", dashIfBlank(vol.CreatedAt)},
		{"大小", formatImageSize(vol.SizeBytes)},
		{"引用数", formatOptionalCount(vol.RefCount)},
	}

	if len(vol.Labels) > 0 {
		keys := make([]string, 0, len(vol.Labels))
		for k := range vol.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pairs = append(pairs, kvPair{"label: " + k, vol.Labels[k]})
		}
	} else {
		pairs = append(pairs, kvPair{"labels", "-"})
	}
	r.show(resVolumes, "数据卷详情: "+vol.Name, pairs)
}

func (r *resourceDetail) show(kind resourceKind, title string, pairs []kvPair) {
	r.open = true
	r.kind = kind
	r.title = title
	r.lines = pairs
	r.scroll = 0
}

// handleKey scrolls the overlay or closes it. Every key is captured here.
func (r *resourceDetail) handleKey(msg tea.KeyMsg) {
	switch msg.String() {
	case "esc", "q", "enter":
		r.close()
	case "j", "down":
		r.scroll++
	case "k", "up":
		if r.scroll > 0 {
			r.scroll--
		}
	case "g", "home":
		r.scroll = 0
	case "G", "end":
		r.scroll = len(r.lines)
	case "pgdown":
		r.scroll += 10
	case "pgup":
		r.scroll -= 10
		if r.scroll < 0 {
			r.scroll = 0
		}
	}
}

// View renders the overlay box.
func (r resourceDetail) View(width, height int, theme ui.Theme) string {
	if !r.open {
		return ""
	}

	var b strings.Builder
	b.WriteString(theme.DetailSection.Render(r.title))
	b.WriteString("\n\n")

	visible := len(r.lines)
	if height > 6 {
		visible = height - 6
	}
	if visible < 1 {
		visible = 1
	}
	start := r.scroll
	if start > len(r.lines) {
		start = len(r.lines)
	}
	end := start + visible
	if end > len(r.lines) {
		end = len(r.lines)
	}

	for _, p := range r.lines[start:end] {
		label := theme.DetailLabel.Render(ui.PadDisplay(p.label+":", labelWidth))
		b.WriteString(label + " " + theme.DetailValue.Render(p.value) + "\n")
	}

	b.WriteString("\n")
	// The panel is strictly read-only: destructive actions live on the list view.
	b.WriteString(theme.Hint.Render("只读面板 — 按 Esc / q 关闭"))

	box := theme.HelpBox.Render(b.String())
	if width > 0 && height > 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}

func dashIfBlank(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func boolLabel(v bool) string {
	if v {
		return "是"
	}
	return "否"
}

func formatImageSize(size int64) string {
	if size <= 0 {
		return "-"
	}
	return ui.FormatBytes(uint64(size))
}

func formatOptionalCount(v int64) string {
	if v < 0 {
		return "-"
	}
	return fmt.Sprintf("%d", v)
}

func formatImageCreated(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return fmt.Sprintf("%s (%s)", t.Format("2006-01-02 15:04:05"), ui.FormatRelativeTime(t, time.Now()))
}
