package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/compose"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type confirmAction int

const (
	confirmNone confirmAction = iota
	confirmRemoveContainer
	confirmRemoveImage
	confirmRemoveNetwork
	confirmRemoveVolume
	confirmPruneImages
	confirmPruneNetworks
	confirmPruneVolumes
	confirmComposeDown
)

// confirmDialog is the modal used for every destructive operation. It captures
// ALL keys while open so no global shortcut can fire underneath.
type confirmDialog struct {
	open       bool
	action     confirmAction
	kind       resourceKind
	targetID   string
	targetName string
	shortID    string
	title      string
	message    string
	warning    string
}

func (c *confirmDialog) openRemoveContainer(id, name, shortID string) {
	if shortID == "" && len(id) > 12 {
		shortID = id[:12]
	} else if shortID == "" {
		shortID = id
	}
	if name == "" {
		name = shortID
	}
	c.set(confirmRemoveContainer, resContainers, id, name, shortID,
		"确认删除容器",
		fmt.Sprintf("确定要删除容器 %s (%s) 吗？", name, shortID),
		"注意：此操作不可撤销（若容器仍在运行，请先停止）。")
}

func (c *confirmDialog) openRemoveImage(id, tag, shortID string) {
	if strings.TrimSpace(tag) == "" || tag == "-" {
		tag = shortID
	}
	c.set(confirmRemoveImage, resImages, id, tag, shortID,
		"确认删除镜像",
		fmt.Sprintf("确定要强制删除镜像 %s (%s) 吗？", tag, shortID),
		"注意：镜像将被强制删除（force + 清理子镜像），此操作不可撤销。")
}

func (c *confirmDialog) openRemoveNetwork(id, name, shortID string) {
	c.set(confirmRemoveNetwork, resNetworks, id, name, shortID,
		"确认删除网络",
		fmt.Sprintf("确定要删除网络 %s (%s) 吗？", name, shortID),
		"注意：仍有容器连接时删除会失败，此操作不可撤销。")
}

func (c *confirmDialog) openRemoveVolume(name string) {
	c.set(confirmRemoveVolume, resVolumes, name, name, name,
		"确认删除数据卷",
		fmt.Sprintf("确定要强制删除数据卷 %s 吗？", name),
		"注意：卷内数据将被永久删除，此操作不可撤销。")
}

func (c *confirmDialog) openPrune(kind resourceKind) {
	switch kind {
	case resImages:
		c.set(confirmPruneImages, resImages, "", "", "",
			"确认清理镜像",
			"确定要清理未使用的（dangling）镜像吗？",
			"注意：被清理的镜像层无法恢复。")
	case resNetworks:
		c.set(confirmPruneNetworks, resNetworks, "", "", "",
			"确认清理网络",
			"确定要清理未使用的网络吗？",
			"注意：未被容器使用的网络会被删除。")
	case resVolumes:
		c.set(confirmPruneVolumes, resVolumes, "", "", "",
			"确认清理数据卷",
			"确定要清理未使用的数据卷吗？",
			"注意：卷内数据将被永久删除，此操作不可撤销。")
	}
}

// openComposeDown asks before tearing down the current compose project.
func (c *confirmDialog) openComposeDown(project compose.Project) {
	c.set(confirmComposeDown, resContainers, "", "", "",
		"确认停止 Compose 项目",
		fmt.Sprintf("确定要在 %s 执行 docker compose down 吗？", project.Dir),
		"注意：该项目的容器与网络会被移除；命名卷默认保留。")
}

func (c *confirmDialog) set(action confirmAction, kind resourceKind, id, name, shortID, title, message, warning string) {
	c.open = true
	c.action = action
	c.kind = kind
	c.targetID = id
	c.targetName = name
	c.shortID = shortID
	c.title = title
	c.message = message
	c.warning = warning
}

func (c *confirmDialog) close() {
	c.open = false
	c.action = confirmNone
	c.kind = resContainers
	c.targetID = ""
	c.targetName = ""
	c.shortID = ""
	c.title = ""
	c.message = ""
	c.warning = ""
}

// handleKey processes all keys while the confirmation modal is open.
// Returning confirmed=true means the user accepted the action.
func (c *confirmDialog) handleKey(msg tea.KeyMsg) (confirmed bool, closed bool) {
	switch msg.String() {
	case "y", "Y", "enter":
		c.open = false
		return true, true
	case "n", "N", "esc":
		c.close()
		return false, true
	default:
		// Capture all other keys so global shortcuts cannot fire underneath.
		return false, false
	}
}

// confirmActionCmd dispatches the command for a confirmed destructive action.
func (m App) confirmActionCmd(kind resourceKind, action confirmAction, id, name string) tea.Cmd {
	switch action {
	case confirmRemoveContainer:
		return containerActionCmdHost(m.client, m.hostGen, "remove", id, name)
	case confirmRemoveImage:
		return imageRemoveCmdHost(m.client, m.hostGen, id, name)
	case confirmRemoveNetwork:
		return networkRemoveCmdHost(m.client, m.hostGen, id, name)
	case confirmRemoveVolume:
		return volumeRemoveCmdHost(m.client, m.hostGen, id)
	case confirmPruneImages, confirmPruneNetworks, confirmPruneVolumes:
		return pruneCmdHost(m.client, m.hostGen, kind)
	case confirmComposeDown:
		return m.composeDispatch(m.composeHost(), m.compose.project, "down")
	}
	return nil
}

// requestRemove opens the delete confirmation for the selected row of the active
// resource tab.
func (m App) requestRemove() (tea.Model, tea.Cmd) {
	switch m.resource {
	case resImages:
		img, ok := m.selectedImage()
		if !ok {
			return m, nil
		}
		m.confirm.openRemoveImage(img.ID, imageDisplayName(img), img.ShortID)
	case resNetworks:
		nw, ok := m.selectedNetwork()
		if !ok {
			return m, nil
		}
		m.confirm.openRemoveNetwork(nw.ID, nw.Name, nw.ShortID)
	case resVolumes:
		vol, ok := m.selectedVolume()
		if !ok {
			return m, nil
		}
		m.confirm.openRemoveVolume(vol.Name)
	default:
		c, ok := m.selectedContainer()
		if !ok {
			return m, nil
		}
		m.confirm.openRemoveContainer(c.ID, c.Name, c.ShortID)
	}
	return m, nil
}

// requestPrune opens the prune confirmation for the active resource tab.
// On the Containers tab it opens the multi-choice system-prune modal.
func (m App) requestPrune() (tea.Model, tea.Cmd) {
	if m.resource == resContainers {
		return m.requestSystemPrune()
	}
	m.confirm.openPrune(m.resource)
	return m, nil
}

// imageDisplayName picks the primary repo tags, falling back to the short ID.
func imageDisplayName(img dockerx.ImageSummary) string {
	if len(img.RepoTags) > 0 {
		tags := make([]string, 0, len(img.RepoTags))
		for _, t := range img.RepoTags {
			if strings.TrimSpace(t) != "" {
				tags = append(tags, t)
			}
		}
		if len(tags) > 0 {
			return strings.Join(tags, ", ")
		}
	}
	if img.ShortID != "" {
		return img.ShortID
	}
	return "-"
}

func imageRemoveCmd(cli dockerx.Client, id, display string) tea.Cmd {
	return imageRemoveCmdHost(cli, 0, id, display)
}

func imageRemoveCmdHost(cli dockerx.Client, hostGen uint64, id, display string) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return resourceActionMsg{hostGen: hostGen, kind: resImages, action: "remove", target: id, display: display, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		refs, err := cli.ImageRemove(ctx, id, true, true)
		return resourceActionMsg{hostGen: hostGen, kind: resImages, action: "remove", target: id, display: display, refs: refs, err: err}
	}
}

func networkRemoveCmd(cli dockerx.Client, id, name string) tea.Cmd {
	return networkRemoveCmdHost(cli, 0, id, name)
}

func networkRemoveCmdHost(cli dockerx.Client, hostGen uint64, id, name string) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return resourceActionMsg{hostGen: hostGen, kind: resNetworks, action: "remove", target: id, display: name, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return resourceActionMsg{hostGen: hostGen, kind: resNetworks, action: "remove", target: id, display: name, err: cli.NetworkRemove(ctx, id)}
	}
}

func volumeRemoveCmd(cli dockerx.Client, name string) tea.Cmd {
	return volumeRemoveCmdHost(cli, 0, name)
}

func volumeRemoveCmdHost(cli dockerx.Client, hostGen uint64, name string) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return resourceActionMsg{hostGen: hostGen, kind: resVolumes, action: "remove", target: name, display: name, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return resourceActionMsg{hostGen: hostGen, kind: resVolumes, action: "remove", target: name, display: name, err: cli.VolumeRemove(ctx, name, true)}
	}
}

// pruneCmd prunes the given resource and reports deleted counts + reclaimed bytes.
func pruneCmd(cli dockerx.Client, kind resourceKind) tea.Cmd {
	return pruneCmdHost(cli, 0, kind)
}

func pruneCmdHost(cli dockerx.Client, hostGen uint64, kind resourceKind) tea.Cmd {
	return func() tea.Msg {
		if cli == nil {
			return pruneResultMsg{hostGen: hostGen, kind: kind, err: fmt.Errorf("docker client is nil")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		var (
			report dockerx.PruneReport
			err    error
		)
		switch kind {
		case resImages:
			report, err = cli.ImagePrune(ctx)
		case resNetworks:
			report, err = cli.NetworkPrune(ctx)
		case resVolumes:
			report, err = cli.VolumePrune(ctx)
		default:
			err = fmt.Errorf("prune is not supported for %s", kind.label())
		}
		return pruneResultMsg{hostGen: hostGen, kind: kind, report: report, err: err}
	}
}

func (c confirmDialog) View(width, height int, theme ui.Theme) string {
	var b strings.Builder
	b.WriteString(theme.ConfirmTitle.Render(c.title))
	b.WriteString("\n\n")
	b.WriteString(theme.ConfirmPrompt.Render(c.message))
	b.WriteString("\n")
	warning := c.warning
	if warning == "" {
		warning = "注意：此操作不可撤销。"
	}
	b.WriteString(theme.ConfirmWarn.Render(warning))
	b.WriteString("\n\n")
	b.WriteString(theme.Hint.Render("[y / Enter] 确认执行    [n / Esc] 取消"))

	box := theme.ConfirmBox.Render(b.String())
	if width > 0 && height > 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}
