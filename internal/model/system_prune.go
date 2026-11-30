package model

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// pruneResource identifies one checkbox in the system-prune modal.
type pruneResource int

const (
	prContainers pruneResource = iota
	prImages
	prNetworks
	prBuildCache
	prVolumes
	prCount
)

var pruneResourceLabels = [prCount]string{
	"容器",
	"镜像",
	"网络",
	"构建缓存",
	"数据卷",
}

// pruneModal is the multi-choice confirmation for system prune. It captures all
// keys while open; space toggles the selected resource, y/Enter confirms, Esc
// cancels. Volumes defaults to off, everything else defaults to on.
type pruneModal struct {
	open     bool
	cursor   pruneResource
	selected [prCount]bool
}

func newPruneModal() pruneModal {
	m := pruneModal{}
	m.selected[prContainers] = true
	m.selected[prImages] = true
	m.selected[prNetworks] = true
	m.selected[prBuildCache] = true
	m.selected[prVolumes] = false
	return m
}

func (p *pruneModal) close() { p.open = false }

func (p *pruneModal) move(delta int) {
	p.cursor = pruneResource(clampInt(int(p.cursor)+delta, 0, int(prCount)-1))
}

// toOptions builds the backend options from the checkbox selection.
func (p pruneModal) toOptions() SystemPruneOptions {
	return SystemPruneOptions{
		Containers: p.selected[prContainers],
		Images:     p.selected[prImages],
		Networks:   p.selected[prNetworks],
		BuildCache: p.selected[prBuildCache],
		Volumes:    p.selected[prVolumes],
	}
}

// systemPruneResultMsg reports the outcome of a system prune.
type systemPruneResultMsg struct {
	hostGen uint64
	report  SystemPruneReport
	err     error
}

// handleSystemPruneKey processes all keys while the system-prune modal is open.
func (m App) handleSystemPruneKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.pruneModal.close()
		return m, nil
	case "j", "down":
		m.pruneModal.move(1)
	case "k", "up":
		m.pruneModal.move(-1)
	case "g", "home":
		m.pruneModal.cursor = prContainers
	case "G", "end":
		m.pruneModal.cursor = prVolumes
	case " ":
		// space toggles the selected resource.
		m.pruneModal.selected[m.pruneModal.cursor] = !m.pruneModal.selected[m.pruneModal.cursor]
	case "y", "Y", "enter":
		m.pruneModal.close()
		opts := m.pruneModal.toOptions()
		return m, systemPruneCmdHost(m.client, m.hostGen, opts)
	default:
		// All other keys are captured so no list shortcut fires underneath.
	}
	return m, nil
}

func systemPruneCmdHost(cli interface{}, hostGen uint64, opts SystemPruneOptions) tea.Cmd {
	return func() tea.Msg {
		p, ok := cli.(systemPruner)
		if !ok {
			return systemPruneResultMsg{hostGen: hostGen, err: fmt.Errorf("backend SystemPrune not available")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		report, err := p.SystemPrune(ctx, opts)
		return systemPruneResultMsg{hostGen: hostGen, report: report, err: err}
	}
}

func (m App) handleSystemPruneResult(msg systemPruneResultMsg) (tea.Model, tea.Cmd) {
	if m.staleHostGen(msg.hostGen) {
		return m, nil
	}
	if msg.err != nil {
		m.refreshing = true
		toastCmd := m.setToast(toastError, fmt.Sprintf("系统清理失败: %v", msg.err))
		return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
	}

	r := msg.report
	text := fmt.Sprintf("已清理 %d 容器 / %d 镜像 / %d 网络 / %d 构建缓存 / %d 卷，释放 %s",
		r.ContainersDeleted, r.ImagesDeleted, r.NetworksDeleted, r.BuildCacheDeleted,
		r.VolumesDeleted, ui.FormatBytes(r.SpaceReclaimed),
	)
	level := toastSuccess
	if len(r.Errs) > 0 {
		level = toastError
		text += fmt.Sprintf(" 部分失败: %d 项", len(r.Errs))
		if first := firstPruneError(r.Errs); first != nil {
			text += fmt.Sprintf(" (%v)", first)
		}
	}

	m.refreshing = true
	toastCmd := m.setToast(level, text)
	return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
}

// firstPruneError returns a deterministic "first" failure (sorted key order).
func firstPruneError(errs map[string]error) error {
	keys := make([]string, 0, len(errs))
	for k := range errs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if errs[k] != nil {
			return errs[k]
		}
	}
	return nil
}

// requestPruneForContainers opens the system-prune modal.
func (m App) requestSystemPrune() (tea.Model, tea.Cmd) {
	m.pruneModal = newPruneModal()
	m.pruneModal.open = true
	return m, nil
}

func (p pruneModal) View(width, height int, theme ui.Theme) string {
	var b strings.Builder
	b.WriteString(theme.ConfirmTitle.Render("系统清理（system prune）"))
	b.WriteString("\n\n")
	b.WriteString(theme.ConfirmPrompt.Render("选择要清理的资源："))
	b.WriteString("\n\n")

	for i := pruneResource(0); i < prCount; i++ {
		mark := " "
		if p.selected[i] {
			mark = "x"
		}
		line := fmt.Sprintf("  [%s] %s", mark, pruneResourceLabels[i])
		if i == p.cursor {
			line = theme.SelectedRow.Render(line)
		} else {
			line = theme.ConfirmPrompt.Render(line)
		}
		b.WriteString(line)
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(theme.ConfirmWarn.Render("注意：数据卷默认不清理；被清理的资源无法恢复。"))
	b.WriteString("\n\n")
	b.WriteString(theme.Hint.Render("j/k 或 ↑/↓ 选择   space 勾选/取消   y/Enter 确认   Esc 取消"))

	box := theme.ConfirmBox.Render(b.String())
	if width > 0 && height > 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}

// clampInt bounds v into [lo, hi].
func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
