package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// runField identifies one input in the run form. Focus cycles in this order.
type runField int

const (
	fieldName runField = iota
	fieldPorts
	fieldEnv
	fieldMounts
	fieldRestart
	fieldNetwork
	fieldEntrypoint
	fieldCount
)

// runForm is the modal form that creates (and starts) a container from the
// selected image. While open it owns every key; Tab cycles fields, Enter
// submits, Esc cancels.
type runForm struct {
	open       bool
	imageRef   string
	name       textInputState
	ports      textInputState
	env        textInputState
	mounts     textInputState
	restart    textInputState
	network    textInputState
	entrypoint textInputState
	focus      runField
	inlineErr  string
	submitting bool
}

func (f *runForm) inputAt(field runField) *textInputState {
	switch field {
	case fieldPorts:
		return &f.ports
	case fieldEnv:
		return &f.env
	case fieldMounts:
		return &f.mounts
	case fieldRestart:
		return &f.restart
	case fieldNetwork:
		return &f.network
	case fieldEntrypoint:
		return &f.entrypoint
	default:
		return &f.name
	}
}

func (f *runForm) focusedInput() *textInputState {
	return f.inputAt(f.focus)
}

// focusField moves focus to field, blurring the previous input.
func (f *runForm) focusField(field runField) tea.Cmd {
	f.focusedInput().blur()
	f.focus = field
	return f.focusedInput().focus()
}

// cycleFocus moves focus forward or backward with wrap-around.
func (f *runForm) cycleFocus(delta int) tea.Cmd {
	next := (int(f.focus) + delta + int(fieldCount)) % int(fieldCount)
	return f.focusField(runField(next))
}

func (f *runForm) close() {
	f.open = false
	f.imageRef = ""
	f.name.reset()
	f.ports.reset()
	f.env.reset()
	f.mounts.reset()
	f.restart.reset()
	f.network.reset()
	f.entrypoint.reset()
	f.focus = fieldName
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
	f.name = newTextInputState("容器名称（留空自动生成）", "")
	f.ports = newTextInputState("8080:80, 53:53/udp", "")
	f.env = newTextInputState("KEY=VALUE, A=B", "")
	f.mounts = newTextInputState("/host:/container:ro, vol:/data", "")
	f.restart = newTextInputState("no / always / unless-stopped / on-failure[:N]", "")
	f.network = newTextInputState("默认网络", "")
	f.entrypoint = newTextInputState("/bin/sh -c", "")
	for field := fieldName; field < fieldCount; field++ {
		// Leave room for the label column, box borders and padding.
		f.inputAt(field).setWidth(m.width - 24)
	}
	f.ports.setCharLimit(2048)
	f.env.setCharLimit(2048)
	f.mounts.setCharLimit(2048)
	f.entrypoint.setCharLimit(2048)
	f.restart.setValue("no")
	f.focus = fieldName

	if len(img.RepoTags) == 0 || strings.TrimSpace(img.RepoTags[0]) == "" {
		// Dangling image: no repo tag, so run it by short ID and say so.
		toastCmd := m.setToast(toastInfo, "镜像无标签，将使用镜像 ID 运行")
		return m, tea.Batch(toastCmd, f.focusField(fieldName))
	}
	return m, f.focusField(fieldName)
}

// handleRunFormKey routes keys while the run form is open: Esc cancels, Enter
// submits, Tab/Shift+Tab cycle fields, everything else belongs to the focused
// input.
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
	case "tab":
		return m, f.cycleFocus(1)
	case "shift+tab":
		return m, f.cycleFocus(-1)
	}

	cmd := f.focusedInput().update(msg)
	f.inlineErr = ""
	return m, cmd
}

// runFormOptions parses every field in order. On failure it returns the field
// that must receive focus so the user can fix it in place.
func (m App) runFormOptions() (dockerx.ContainerCreateOptions, runField, error) {
	f := &m.runForm
	opts := dockerx.ContainerCreateOptions{
		Name:     strings.TrimSpace(f.name.value()),
		ImageRef: f.imageRef,
	}

	ports, err := parsePorts(f.ports.value())
	if err != nil {
		return opts, fieldPorts, err
	}
	opts.Ports = ports

	env, err := parseEnv(f.env.value())
	if err != nil {
		return opts, fieldEnv, err
	}
	opts.Env = env

	mounts, err := parseMounts(f.mounts.value())
	if err != nil {
		return opts, fieldMounts, err
	}
	opts.Mounts = mounts

	restart, err := parseRestart(f.restart.value())
	if err != nil {
		return opts, fieldRestart, err
	}
	opts.RestartPolicy = restart

	opts.Network = strings.TrimSpace(f.network.value())
	opts.Entrypoint = parseEntrypoint(f.entrypoint.value())
	return opts, fieldName, nil
}

// submitRunForm validates the form and dispatches the create command. An empty
// name is valid: the daemon then generates a container name.
func (m App) submitRunForm() (tea.Model, tea.Cmd) {
	f := &m.runForm
	opts, badField, err := m.runFormOptions()
	if err != nil {
		f.inlineErr = err.Error()
		f.submitting = false
		return m, f.focusField(badField)
	}
	f.inlineErr = ""
	f.submitting = true
	return m, runCmdHost(m.client, m.hostGen, opts)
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

// View renders the run form as a centered modal overlay. The list stays
// untouched underneath, so no table rows are lost while the form is open.
func (f runForm) View(width, height int, theme ui.Theme) string {
	rows := []struct {
		label string
		field runField
	}{
		{"名称", fieldName},
		{"端口", fieldPorts},
		{"环境变量", fieldEnv},
		{"挂载", fieldMounts},
		{"restart", fieldRestart},
		{"网络", fieldNetwork},
		{"entrypoint", fieldEntrypoint},
	}

	var b strings.Builder
	b.WriteString(theme.ConfirmTitle.Render("运行镜像 " + f.imageRef))
	b.WriteString("\n\n")
	for _, row := range rows {
		line := fmt.Sprintf("%-10s %s", row.label, f.inputAt(row.field).View())
		if f.focus == row.field {
			b.WriteString(theme.SelectedRow.Render("> " + line))
		} else {
			b.WriteString(theme.ConfirmPrompt.Render("  " + line))
		}
		b.WriteString("\n")
	}
	if f.inlineErr != "" {
		b.WriteString("\n")
		b.WriteString(theme.StatusError.Render(f.inlineErr))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	hint := "Enter 提交   Tab/Shift+Tab 切换   Esc 取消"
	if f.submitting {
		hint = "创建中..."
	}
	b.WriteString(theme.Hint.Render(hint))

	box := theme.ConfirmBox.Render(b.String())
	if width > 0 && height > 0 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}
