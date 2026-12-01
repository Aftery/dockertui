package model

import (
	"fmt"
	"strings"

	"github.com/aftery/dockertui/internal/ui"
	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type helpOverlay struct {
	open bool
}

func (h *helpOverlay) toggle() {
	h.open = !h.open
}

func (h *helpOverlay) close() {
	h.open = false
}

// handleKey captures all keys while the help overlay is visible.
// Esc, ?, or q closes the overlay without quitting the application.
func (h *helpOverlay) handleKey(msg tea.KeyMsg, keys ui.KeyMap) bool {
	if key.Matches(msg, keys.Help) || key.Matches(msg, keys.Back) || msg.String() == "q" {
		h.open = false
		return true
	}
	return false
}

func (h helpOverlay) View(width, height int, keys ui.KeyMap, theme ui.Theme) string {
	type item struct {
		key  string
		desc string
	}
	sections := []struct {
		title string
		items []item
	}{
		{
			title: "导航",
			items: []item{
				{keys.Up.Help().Key + " / " + keys.Down.Help().Key, "上下移动 / 滚动"},
				{keys.Top.Help().Key + " / " + keys.Bottom.Help().Key, "跳至顶部 / 底部"},
				{keys.NextResource.Help().Key + " / " + keys.PrevResource.Help().Key, "切换资源标签（容器/镜像/网络/卷）"},
				{"（详情页）" + keys.NextTab.Help().Key, "切换容器详情标签页"},
				{"1 - 5", "直接切换详情标签页"},
			},
		},
		{
			title: "容器操作",
			items: []item{
				{keys.Inspect.Help().Key, "进入容器详情 / 资源详情"},
				{keys.Start.Help().Key, "启动容器（错误页为启动 dockerd）"},
				{keys.Stop.Help().Key, "停止容器"},
				{keys.Restart.Help().Key, "重启选中容器"},
				{keys.Remove.Help().Key, "删除选中项（弹出确认框）"},
				{keys.Logs.Help().Key, "查看实时日志（仅容器）"},
				{keys.Stats.Help().Key, "查看实时资源（仅容器）"},
				{keys.Exec.Help().Key, "进入容器终端 / 执行一次性命令（仅运行中的容器）"},
				{keys.Compose.Help().Key, "打开 Compose 视图"},
				{keys.Refresh.Help().Key, "立即刷新当前列表 / 详情"},
			},
		},
		{
			title: "镜像 / 网络 / 卷",
			items: []item{
				{keys.Pull.Help().Key, "拉取镜像（仅 Images）"},
				{keys.Prune.Help().Key, "清理未使用资源（容器 tab 为 system prune）"},
				{keys.Create.Help().Key, "创建网络 / 数据卷（仅对应 tab）"},
				{keys.Build.Help().Key, "构建镜像（仅 Images）"},
				{keys.Run.Help().Key, "用选中镜像运行容器（仅 Images）"},
				{keys.Tag.Help().Key, "给选中镜像打标签（仅 Images）"},
				{keys.DiskUsage.Help().Key, "拉取 /system/df 真实用量并回填大小"},
				{keys.Filter.Help().Key, "过滤当前列表（Esc 清除，Enter 保留）"},
			},
		},
		{
			title: "上下文相关按键（同键不同义）",
			items: []item{
				{keys.Restart.Help().Key, "容器列表：重启选中容器"},
				{keys.Run.Help().Key, "镜像列表：运行选中镜像"},
				{keys.Retry.Help().Key, "错误页：重试连接探测"},
			},
		},
		{
			title: "主机 & 事件",
			items: []item{
				{keys.SwitchHost.Help().Key, "切换 Docker host（Ping 成功才生效）"},
				{keys.EventsToggle.Help().Key, "连接 / 停止 Docker 事件通知"},
			},
		},
		{
			title: "日志 & 通用",
			items: []item{
				{keys.Follow.Help().Key, "切换日志自动跟随（Follow）"},
				{keys.Help.Help().Key, "打开 / 关闭帮助"},
				{keys.Back.Help().Key, "返回容器列表 / 关闭弹窗 / 取消输入"},
				{keys.Quit.Help().Key, "返回列表或退出（Ctrl+C 强制退出）"},
			},
		},
	}

	var b strings.Builder
	b.WriteString(theme.HelpTitle.Render("快捷键帮助"))
	b.WriteString("\n")

	for _, sec := range sections {
		b.WriteString("\n")
		b.WriteString(theme.HelpSection.Render(sec.title))
		b.WriteString("\n")
		for _, it := range sec.items {
			k := theme.HelpKey.Render(fmt.Sprintf("%-20s", it.key))
			d := theme.HelpDesc.Render(it.desc)
			b.WriteString("  " + k + d + "\n")
		}
	}

	b.WriteString("\n")
	b.WriteString(theme.Hint.Render("按 Esc / ? / q 关闭帮助"))

	box := theme.HelpBox.Render(b.String())
	if width > 0 && height > 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}
