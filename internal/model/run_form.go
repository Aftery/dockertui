package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
)

// runForm is the textinput-backed form that creates (and starts) a container
// from the selected image. It asks for the container name only; an empty name
// lets the daemon generate one. While open it owns every key.
type runForm struct {
	open       bool
	imageRef   string
	name       textInputState
	inlineErr  string
	submitting bool
}

func (f *runForm) close() {
	f.open = false
	f.imageRef = ""
	f.name.reset()
	f.inlineErr = ""
	f.submitting = false
}

// runResultMsg reports the outcome of a container create from an image.
// started is false when create succeeded but the follow-up start failed; the
// container then exists in the created state and the UI says so explicitly.
type runResultMsg struct {
	hostGen  uint64
	imageRef string
	name     string
	summary  dockerx.ContainerSummary
	started  bool
	startErr error
	err      error
}

// openRunForm opens the run form for the selected image. The image reference is
// its first repo tag, falling back to the short ID for dangling images.
func (m App) openRunForm() (tea.Model, tea.Cmd) {
	img, ok := m.selectedImage()
	if !ok {
		return m.toastModel(toastInfo, "请先选择一个镜像")
	}
	ref := imageTagSource(img)

	m.runForm.close()
	f := &m.runForm
	f.open = true
	f.imageRef = ref
	f.name = newTextInputState("容器名称（留空自动生成）", "名称: ")
	f.name.setWidth(m.width - 8)

	if len(img.RepoTags) == 0 || strings.TrimSpace(img.RepoTags[0]) == "" {
		// Dangling image: no repo tag, so run it by short ID and say so.
		toastCmd := m.setToast(toastInfo, "镜像无标签，将使用镜像 ID 运行")
		return m, tea.Batch(toastCmd, f.name.focus())
	}
	return m, f.name.focus()
}

// handleRunFormKey routes keys while the run form is open: Esc cancels, Enter
// submits, everything else belongs to the name input.
func (m App) handleRunFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := &m.runForm
	switch msg.String() {
	case "esc":
		f.close()
		return m, nil
	case "enter":
		if f.submitting {
			return m, nil
		}
		return m.submitRunForm()
	}

	cmd := f.name.update(msg)
	f.inlineErr = ""
	return m, cmd
}

// submitRunForm dispatches the create command. An empty name is valid: the
// daemon then generates a container name.
func (m App) submitRunForm() (tea.Model, tea.Cmd) {
	f := &m.runForm
	name := strings.TrimSpace(f.name.value())
	f.inlineErr = ""
	f.submitting = true
	return m, runCmdHost(m.client, m.hostGen, dockerx.ContainerCreateOptions{
		Name:     name,
		ImageRef: f.imageRef,
	})
}

// runCmdHost creates a container from an image through the containerCreator
// capability interface so a client without ContainerCreate degrades to an error
// instead of failing to compile.
func runCmdHost(cli interface{}, hostGen uint64, opts dockerx.ContainerCreateOptions) tea.Cmd {
	return func() tea.Msg {
		c, ok := cli.(containerCreator)
		if !ok {
			return runResultMsg{hostGen: hostGen, imageRef: opts.ImageRef, name: opts.Name,
				err: fmt.Errorf("backend ContainerCreate not available")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		summary, err := c.ContainerCreate(ctx, opts)
		if err != nil {
			return runResultMsg{hostGen: hostGen, imageRef: opts.ImageRef, name: opts.Name,
				summary: summary, err: err}
		}
		// "docker run -d" semantics: the container must actually run, not sit in
		// the created state. A start failure is reported separately so the user
		// knows the container exists but is not running.
		if startErr := c.ContainerStart(ctx, summary.ID); startErr != nil {
			return runResultMsg{hostGen: hostGen, imageRef: opts.ImageRef, name: opts.Name,
				summary: summary, started: false, startErr: startErr}
		}
		return runResultMsg{hostGen: hostGen, imageRef: opts.ImageRef, name: opts.Name,
			summary: summary, started: true}
	}
}

// handleRunResult keeps the form open on failure so the user can rename and
// retry, and jumps to the container list with the new container highlighted on
// success.
func (m App) handleRunResult(msg runResultMsg) (tea.Model, tea.Cmd) {
	if m.staleHostGen(msg.hostGen) {
		return m, nil
	}
	f := &m.runForm
	if msg.err != nil {
		f.submitting = false
		f.inlineErr = fmt.Sprintf("创建容器失败: %v", msg.err)
		return m, nil
	}

	f.close()

	name := msg.summary.Name
	if name == "" {
		name = msg.summary.ShortID
	}
	if name == "" {
		name = msg.summary.ID
	}
	if name == "" {
		name = msg.name
	}

	if m.resource != resContainers {
		// switchResource clears the image filter and loads the tab on first
		// visit; the explicit fetch below covers the already-loaded case.
		model, _ := m.switchResource(resContainers)
		m = model.(App)
	}
	m.highlightContainerID = msg.summary.ID
	m.refreshing = true
	toastCmd := m.setToast(toastSuccess, fmt.Sprintf("已创建并启动容器 %s", name))
	if !msg.started {
		toastCmd = m.setToast(toastError,
			fmt.Sprintf("容器 %s 已创建但启动失败: %v", name, msg.startErr))
	}
	return m, tea.Batch(toastCmd, m.fetchContainersCmd())
}

// renderRunFormLine renders the inline run form when open.
func (m App) renderRunFormLine() string {
	f := &m.runForm
	if !f.open {
		return ""
	}
	var b strings.Builder
	b.WriteString(m.theme.DetailSection.Render("运行镜像 " + f.imageRef))
	b.WriteString("\n")
	b.WriteString(f.name.View())
	if f.inlineErr != "" {
		b.WriteString("\n")
		b.WriteString(m.theme.StatusError.Render(f.inlineErr))
	}
	b.WriteString("\n")
	hint := "Enter 提交   Esc 取消  名称留空自动生成"
	if f.submitting {
		hint = "创建中..."
	}
	b.WriteString(m.theme.Hint.Render(hint))
	return b.String()
}
