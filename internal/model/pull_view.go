package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
)

// pullStartedMsg reports whether ImagePull could be started at all. The stream
// itself is consumed through pullProgressMsg.
type pullStartedMsg struct {
	hostGen uint64
	gen     uint64
	ref     string
	ch      <-chan dockerx.PullProgress
	err     error
	stop    context.CancelFunc
}

// pullProgressMsg carries one decoded pull event tagged with the generation it
// belongs to, so late events from a cancelled pull are ignored.
type pullProgressMsg struct {
	hostGen uint64
	gen     uint64
	ev      dockerx.PullProgress
	done    bool
}

// pullState tracks the interactive image pull.
//
// Generational cancellation: gen is bumped on every start AND every stop. A
// progress message whose gen does not match pullState.gen is stale (the pull was
// cancelled or superseded) and is dropped without touching the model, which is
// the same pattern used by the log and stats streams.
type pullState struct {
	hostGen    uint64
	gen        uint64
	ref        string
	status     string
	id         string
	current    int64
	total      int64
	active     bool
	promptOpen bool
	text       textInputState
	cancel     context.CancelFunc
	ch         <-chan dockerx.PullProgress
}

// startPull cancels any in-flight pull, bumps the generation and begins a new
// one for ref.
func (m App) startPull(ref string) (tea.Model, tea.Cmd) {
	m.pull.stop()
	m.pull.gen++
	gen := m.pull.gen

	m.pull.ref = ref
	m.pull.status = "启动中"
	m.pull.id = ""
	m.pull.current = 0
	m.pull.total = 0
	m.pull.active = true
	m.pull.promptOpen = false
	m.pull.text.blur()

	return m, startPullCmdHost(m.client, m.hostGen, gen, ref)
}

func startPullCmd(cli dockerx.Client, gen uint64, ref string) tea.Cmd {
	return startPullCmdHost(cli, 0, gen, ref)
}

func startPullCmdHost(cli dockerx.Client, hostGen, gen uint64, ref string) tea.Cmd {
	if cli == nil {
		return func() tea.Msg {
			return pullStartedMsg{hostGen: hostGen, gen: gen, ref: ref, err: fmt.Errorf("docker client is nil")}
		}
	}
	return func() tea.Msg {
		ch, cancel, err := cli.ImagePull(context.Background(), ref)
		if err != nil {
			if cancel != nil {
				cancel()
			}
			return pullStartedMsg{hostGen: hostGen, gen: gen, ref: ref, err: err}
		}
		return pullStartedMsg{hostGen: hostGen, gen: gen, ref: ref, ch: ch, stop: cancel}
	}
}

func (m App) handlePullStarted(msg pullStartedMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.pull.gen {
		// A newer pull started (or the pull was cancelled) before this one
		// reported back: release its resources without touching UI state.
		if msg.stop != nil {
			msg.stop()
		}
		return m, nil
	}
	if msg.err != nil {
		m.pull.active = false
		return m.toastModel(toastError, fmt.Sprintf("拉取镜像 %s 失败: %v", msg.ref, msg.err))
	}
	m.pull.hostGen = msg.hostGen
	m.pull.ch = msg.ch
	m.pull.cancel = msg.stop
	return m, waitNextPullCmdHost(msg.hostGen, msg.gen, msg.ch)
}

// handlePullProgress applies one pull event.
func (m App) handlePullProgress(msg pullProgressMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.pull.gen {
		// Stale generation: the user cancelled the pull or switched tabs.
		return m, nil
	}

	if msg.ev.Err != nil {
		m.pull.stop()
		return m.toastModel(toastError, fmt.Sprintf("拉取镜像 %s 失败: %v", m.pull.ref, msg.ev.Err))
	}

	if msg.ev.Status != "" {
		m.pull.status = msg.ev.Status
	}
	if msg.ev.ID != "" {
		m.pull.id = msg.ev.ID
	}
	if msg.ev.Total > 0 {
		m.pull.current = msg.ev.Current
		m.pull.total = msg.ev.Total
	}

	if msg.done || msg.ev.Done {
		ref := m.pull.ref
		m.pull.stop()
		toastCmd := m.setToast(toastSuccess, fmt.Sprintf("已拉取镜像 %s", ref))
		if m.resource == resImages {
			m.refreshing = true
			return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
		}
		return m, toastCmd
	}

	return m, waitNextPullCmdHost(msg.hostGen, msg.gen, m.pull.ch)
}

// stop cancels the pull (idempotent) and bumps the generation so any in-flight
// progress message is treated as stale.
func (p *pullState) stop() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.ch = nil
	p.active = false
	p.gen++
}

// waitNextPullCmd waits for the next pull event on ch. A closed channel resolves
// to a synthetic Done event so the UI always terminates the progress line.
func waitNextPullCmd(gen uint64, ch <-chan dockerx.PullProgress) tea.Cmd {
	return waitNextPullCmdHost(gen, 0, ch)
}

func waitNextPullCmdHost(hostGen, gen uint64, ch <-chan dockerx.PullProgress) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return pullProgressMsg{hostGen: hostGen, gen: gen, done: true}
		}
		return pullProgressMsg{hostGen: hostGen, gen: gen, ev: ev}
	}
}

// requestPull opens the pull prompt (Images tab only).
func (m App) requestPull() (tea.Model, tea.Cmd) {
	if m.resource != resImages {
		return m.toastModel(toastInfo, "仅镜像支持拉取（Tab 切换到 Images）")
	}
	if m.pull.active {
		return m.toastModel(toastInfo, fmt.Sprintf("正在拉取 %s，请稍候", m.pull.ref))
	}
	m.pull.promptOpen = true
	m.pull.text.clear()
	cmd := m.pull.text.focus()
	return m, cmd
}

// handlePullPromptKey isolates all keys for the pull prompt.
func (m App) handlePullPromptKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.pull.promptOpen = false
		m.pull.text.reset()
		return m, nil
	case tea.KeyEnter:
		ref := strings.TrimSpace(m.pull.text.value())
		if ref == "" {
			m.pull.promptOpen = false
			m.pull.text.reset()
			return m, nil
		}
		return m.startPull(ref)
	case tea.KeyCtrlC:
		return m, tea.Quit
	}

	cmd := m.pull.text.update(msg)
	return m, cmd
}
