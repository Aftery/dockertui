package model

import (
	tea "github.com/charmbracelet/bubbletea"
)

// requestCreate opens the create form for the active resource tab (networks and
// volumes only).
func (m App) requestCreate() (tea.Model, tea.Cmd) {
	switch m.resource {
	case resNetworks:
		return m.openCreateNetwork()
	case resVolumes:
		return m.openCreateVolume()
	default:
		return m.toastModel(toastInfo, "仅网络 / 数据卷支持创建（Tab 切换到对应标签）")
	}
}

// requestBuild opens the image build form (Images tab only).
func (m App) requestBuild() (tea.Model, tea.Cmd) {
	if m.resource != resImages {
		return m.toastModel(toastInfo, "仅镜像支持构建（Tab 切换到 Images）")
	}
	return m.openBuildForm()
}

// requestTag opens the image tag form for the selected image (Images tab only).
func (m App) requestTag() (tea.Model, tea.Cmd) {
	if m.resource != resImages {
		return m.toastModel(toastInfo, "仅镜像支持打标签（Tab 切换到 Images）")
	}
	return m.openTagForm()
}
