package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// createFormKind selects which resource the create form creates.
type createFormKind int

const (
	createNone createFormKind = iota
	createNetwork
	createVolume
)

// createForm is the textinput-backed create form for networks and volumes.
// While open it owns every key; Enter submits, Esc cancels.
type createForm struct {
	open       bool
	kind       createFormKind
	name       textInputState
	driver     textInputState
	internal   bool // network only
	inlineErr  string
	submitting bool

	// Focus routing across name → internal (network only) → driver.
	nameFocused     bool
	internalFocused bool
	driverFocused   bool
}

func (f *createForm) close() {
	f.open = false
	f.kind = createNone
	f.name.reset()
	f.driver.reset()
	f.internal = false
	f.inlineErr = ""
	f.submitting = false
	f.nameFocused = false
	f.internalFocused = false
	f.driverFocused = false
}

// openCreateNetwork opens the network create form with sane defaults.
func (m App) openCreateNetwork() (tea.Model, tea.Cmd) {
	m.createForm.close()
	f := &m.createForm
	f.open = true
	f.kind = createNetwork
	f.name = newTextInputState("网络名称", "名称: ")
	f.driver = newTextInputState("bridge", "驱动: ")
	f.driver.setValue("bridge")
	f.internal = false
	f.name.setWidth(m.width - 8)
	f.driver.setWidth(m.width - 8)
	f.nameFocused = true
	return m, f.name.focus()
}

// openCreateVolume opens the volume create form.
func (m App) openCreateVolume() (tea.Model, tea.Cmd) {
	m.createForm.close()
	f := &m.createForm
	f.open = true
	f.kind = createVolume
	f.name = newTextInputState("数据卷名称", "名称: ")
	f.driver = newTextInputState("local", "驱动: ")
	f.driver.setValue("local")
	f.name.setWidth(m.width - 8)
	f.driver.setWidth(m.width - 8)
	f.nameFocused = true
	return m, f.name.focus()
}

type createResultMsg struct {
	hostGen uint64
	kind    createFormKind
	name    string
	err     error
}

func (m App) handleCreateFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := &m.createForm
	switch msg.String() {
	case "esc":
		f.close()
		return m, nil
	case "tab":
		switch {
		case f.nameFocused:
			f.name.blur()
			f.nameFocused = false
			if f.kind == createNetwork {
				f.internalFocused = true
				f.driverFocused = false
			} else {
				f.internalFocused = false
				f.driverFocused = true
			}
		case f.kind == createNetwork && f.internalFocused:
			f.internalFocused = false
			f.driverFocused = true
		default:
			// driver focused (or fallback): wrap to name.
			f.driver.blur()
			f.driverFocused = false
			f.nameFocused = true
		}
		if f.driverFocused {
			return m, f.driver.focus()
		}
		if f.nameFocused {
			return m, f.name.focus()
		}
		return m, nil
	case "enter":
		if m.createForm.submitting {
			return m, nil
		}
		return m.submitCreateForm()
	}

	// Network internal toggle (space toggles; y/n both flip it for easy testing).
	if f.kind == createNetwork && f.internalFocused && (msg.String() == " " || msg.String() == "y" || msg.String() == "n") {
		f.internal = !f.internal
		return m, nil
	}

	switch {
	case f.nameFocused:
		cmd := f.name.update(msg)
		f.inlineErr = ""
		return m, cmd
	case f.driverFocused:
		cmd := f.driver.update(msg)
		return m, cmd
	}
	// No focus (should not happen); capture all keys.
	return m, nil
}

// submitCreateForm validates and dispatches the create command.
func (m App) submitCreateForm() (tea.Model, tea.Cmd) {
	f := &m.createForm
	name := strings.TrimSpace(f.name.value())
	if name == "" {
		f.inlineErr = "名称不能为空"
		return m, nil
	}
	if f.kind == createNetwork && strings.ContainsAny(name, " \t\r\n") {
		f.inlineErr = "网络名称不允许包含空格"
		return m, nil
	}
	f.inlineErr = ""
	f.submitting = true
	driver := strings.TrimSpace(f.driver.value())
	return m, createCmdHost(m.client, m.hostGen, f.kind, name, driver, f.internal)
}

func createCmdHost(cli interface{}, hostGen uint64, kind createFormKind, name, driver string, internal bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		switch kind {
		case createNetwork:
			c, ok := cli.(networkCreator)
			if !ok {
				return createResultMsg{hostGen: hostGen, kind: kind, name: name, err: fmt.Errorf("backend NetworkCreate not available")}
			}
			_, err := c.NetworkCreate(ctx, name, driver, internal, nil)
			return createResultMsg{hostGen: hostGen, kind: kind, name: name, err: err}
		case createVolume:
			c, ok := cli.(volumeCreator)
			if !ok {
				return createResultMsg{hostGen: hostGen, kind: kind, name: name, err: fmt.Errorf("backend VolumeCreate not available")}
			}
			_, err := c.VolumeCreate(ctx, name, driver, nil)
			return createResultMsg{hostGen: hostGen, kind: kind, name: name, err: err}
		}
		return createResultMsg{hostGen: hostGen, kind: kind, name: name, err: fmt.Errorf("unknown create kind")}
	}
}

func (m App) handleCreateResult(msg createResultMsg) (tea.Model, tea.Cmd) {
	if m.staleHostGen(msg.hostGen) {
		return m, nil
	}
	f := &m.createForm
	if msg.err != nil {
		f.submitting = false
		return m.toastModel(toastError, fmt.Sprintf("创建%s %s 失败: %v", createKindLabel(msg.kind), msg.name, msg.err))
	}

	// Success: toast + refresh that resource + reset form.
	f.close()
	m.refreshing = true
	toastCmd := m.setToast(toastSuccess, fmt.Sprintf("已创建%s %s", createKindLabel(msg.kind), msg.name))
	return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
}

func createKindLabel(k createFormKind) string {
	if k == createNetwork {
		return "网络"
	}
	return "数据卷"
}

// renderCreateFormLine renders the inline create form when open.
func (m App) renderCreateFormLine() string {
	f := &m.createForm
	if !f.open {
		return ""
	}
	var b strings.Builder
	b.WriteString(m.theme.DetailSection.Render(createKindLabel(f.kind) + "创建"))
	b.WriteString("\n")
	b.WriteString(f.name.View())
	b.WriteString("\n")
	if f.kind == createNetwork {
		state := "否"
		if f.internal {
			state = "是"
		}
		line := "  internal: " + state + "  (space 切换)"
		if f.internalFocused {
			b.WriteString(m.theme.SelectedRow.Render("> " + line))
		} else {
			b.WriteString(m.theme.Hint.Render(line))
		}
		b.WriteString("\n")
	}
	b.WriteString(f.driver.View())
	if f.inlineErr != "" {
		b.WriteString("\n")
		b.WriteString(m.theme.StatusError.Render(f.inlineErr))
	}
	b.WriteString("\n")
	b.WriteString(m.theme.Hint.Render("Enter 提交   Esc 取消"))
	return b.String()
}
