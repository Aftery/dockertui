package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
)

// buildFormKind selects the image form (build context vs tag).
type buildFormKind int

const (
	buildFormNone buildFormKind = iota
	buildFormBuild
	buildFormTag
)

// buildForm is the textinput-backed form for image build (context dir + tags)
// and image tag (target tag). While open it owns every key.
type buildForm struct {
	open      bool
	kind      buildFormKind
	field1    textInputState // build: context dir; tag: target tag
	field2    textInputState // build only: comma-separated tags
	inlineErr string

	// Focus routing across field1 → field2.
	field1Focused bool
	field2Focused bool
}

func (f *buildForm) close() {
	f.open = false
	f.kind = buildFormNone
	f.field1.reset()
	f.field2.reset()
	f.inlineErr = ""
	f.field1Focused = false
	f.field2Focused = false
}

// openBuild opens the image build form.
func (m App) openBuildForm() (tea.Model, tea.Cmd) {
	m.buildForm.close()
	f := &m.buildForm
	f.open = true
	f.kind = buildFormBuild
	f.field1 = newTextInputState("/path/to/context", "上下文目录: ")
	f.field2 = newTextInputState("myapp:latest", "标签(逗号分隔): ")
	f.field1.setWidth(m.width - 8)
	f.field2.setWidth(m.width - 8)
	f.field1Focused = true
	return m, f.field1.focus()
}

// openTagForm opens the image tag form for the selected image.
func (m App) openTagForm() (tea.Model, tea.Cmd) {
	m.buildForm.close()
	f := &m.buildForm
	f.open = true
	f.kind = buildFormTag
	f.field1 = newTextInputState("newrepo:newtag", "目标标签: ")
	f.field1.setWidth(m.width - 8)
	f.field1Focused = true
	return m, f.field1.focus()
}

type tagResultMsg struct {
	hostGen uint64
	source  string
	target  string
	err     error
}

func (m App) handleBuildFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := &m.buildForm
	switch msg.String() {
	case "esc":
		f.close()
		return m, nil
	case "tab":
		if f.kind != buildFormBuild {
			return m, nil
		}
		if f.field1Focused {
			f.field1.blur()
			f.field1Focused = false
			f.field2Focused = true
			return m, f.field2.focus()
		}
		f.field2.blur()
		f.field2Focused = false
		f.field1Focused = true
		return m, f.field1.focus()
	case "enter":
		return m.submitBuildForm()
	}

	switch {
	case f.field1Focused:
		cmd := f.field1.update(msg)
		f.inlineErr = ""
		return m, cmd
	case f.field2Focused:
		cmd := f.field2.update(msg)
		return m, cmd
	}
	return m, nil
}

func (m App) submitBuildForm() (tea.Model, tea.Cmd) {
	f := &m.buildForm
	switch f.kind {
	case buildFormTag:
		target := strings.TrimSpace(f.field1.value())
		if target == "" {
			f.inlineErr = "目标标签不能为空"
			return m, nil
		}
		img, ok := m.selectedImage()
		if !ok {
			f.close()
			return m, nil
		}
		f.close()
		return m, imageTagCmdHost(m.client, m.hostGen, imageTagSource(img), target)
	case buildFormBuild:
		dir := strings.TrimSpace(f.field1.value())
		if dir == "" {
			f.inlineErr = "上下文目录不能为空"
			return m, nil
		}
		tags := parseBuildTags(f.field2.value())
		f.close()
		return m.startBuild(dir, tags)
	}
	return m, nil
}

// imageTagSource picks the source reference for ImageTag: the first repo tag,
// else the short ID.
func imageTagSource(img dockerx.ImageSummary) string {
	if len(img.RepoTags) > 0 && strings.TrimSpace(img.RepoTags[0]) != "" {
		return img.RepoTags[0]
	}
	if img.ShortID != "" {
		return img.ShortID
	}
	return img.ID
}

func parseBuildTags(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if tag := strings.TrimSpace(part); tag != "" {
			out = append(out, tag)
		}
	}
	return out
}

// buildStartedMsg reports whether ImageBuild could be started at all.
type buildStartedMsg struct {
	hostGen uint64
	gen     uint64
	dir     string
	ch      <-chan BuildProgress
	err     error
	stop    context.CancelFunc
}

// buildProgressMsg carries one decoded build event tagged with its generation.
type buildProgressMsg struct {
	hostGen uint64
	gen     uint64
	ev      BuildProgress
	done    bool
}

// buildState tracks the interactive image build. Generational cancellation
// mirrors pullState: gen bumps on start AND stop so late events are dropped.
type buildState struct {
	gen    uint64
	dir    string
	status string
	id     string
	active bool
	cancel context.CancelFunc
	ch     <-chan BuildProgress
}

func (b *buildState) stop() {
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	b.ch = nil
	b.active = false
	b.gen++
}

// startBuild resolves the tar context, bumps the generation, and kicks off ImageBuild.
func (m App) startBuild(dir string, tags []string) (tea.Model, tea.Cmd) {
	m.build.stop()
	m.build.gen++
	gen := m.build.gen

	m.build.dir = dir
	m.build.status = "打包构建上下文"
	m.build.id = ""
	m.build.active = true

	return m, startBuildCmdHost(m.client, m.hostGen, gen, dir, tags)
}

func startBuildCmdHost(cli interface{}, hostGen, gen uint64, dir string, tags []string) tea.Cmd {
	if cli == nil {
		return func() tea.Msg {
			return buildStartedMsg{hostGen: hostGen, gen: gen, dir: dir, err: fmt.Errorf("docker client is nil")}
		}
	}
	return func() tea.Msg {
		b, ok := cli.(imageBuilder)
		if !ok {
			return buildStartedMsg{hostGen: hostGen, gen: gen, dir: dir, err: fmt.Errorf("backend ImageBuild not available")}
		}

		// Frontend does NOT create the tar: it delegates to the tarBuildContext
		// seam. The backend may later replace this with dockerx.BuildContextTar.
		rc, err := tarBuildContext(dir)
		if err != nil {
			return buildStartedMsg{hostGen: hostGen, gen: gen, dir: dir, err: err}
		}

		opts := ImageBuildOptions{Tags: tags}
		ch, cancel, err := b.ImageBuild(context.Background(), rc, opts)
		if err != nil {
			// The backend never started consuming the reader; close it to
			// unblock the tar writer goroutine.
			_ = rc.Close()
			if cancel != nil {
				cancel()
			}
			return buildStartedMsg{hostGen: hostGen, gen: gen, dir: dir, err: err}
		}
		// On success the backend owns the reader; the tar writer closes the
		// pipe when it finishes walking the directory.
		return buildStartedMsg{hostGen: hostGen, gen: gen, dir: dir, ch: ch, stop: cancel}
	}
}

func (m App) handleBuildStarted(msg buildStartedMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.build.gen {
		if msg.stop != nil {
			msg.stop()
		}
		return m, nil
	}
	if msg.err != nil {
		m.build.active = false
		return m.toastModel(toastError, fmt.Sprintf("构建失败: %v", msg.err))
	}
	m.build.ch = msg.ch
	m.build.cancel = msg.stop
	m.build.status = "构建中"
	return m, waitNextBuildCmdHost(msg.hostGen, msg.gen, msg.ch)
}

func (m App) handleBuildProgress(msg buildProgressMsg) (tea.Model, tea.Cmd) {
	if msg.gen != m.build.gen {
		return m, nil
	}
	if msg.ev.Err != nil {
		m.build.stop()
		return m.toastModel(toastError, fmt.Sprintf("构建失败: %v", msg.ev.Err))
	}
	if msg.ev.Status != "" {
		m.build.status = msg.ev.Status
	}
	if msg.ev.ID != "" {
		m.build.id = msg.ev.ID
	}

	if msg.done || msg.ev.Done {
		m.build.stop()
		toastCmd := m.setToast(toastSuccess, "镜像构建完成")
		if m.resource == resImages {
			m.refreshing = true
			return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
		}
		return m, toastCmd
	}
	return m, waitNextBuildCmdHost(msg.hostGen, msg.gen, m.build.ch)
}

func waitNextBuildCmd(gen uint64, ch <-chan BuildProgress) tea.Cmd {
	return waitNextBuildCmdHost(0, gen, ch)
}

func waitNextBuildCmdHost(hostGen, gen uint64, ch <-chan BuildProgress) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return buildProgressMsg{hostGen: hostGen, gen: gen, done: true}
		}
		return buildProgressMsg{hostGen: hostGen, gen: gen, ev: ev}
	}
}

func imageTagCmdHost(cli interface{}, hostGen uint64, source, target string) tea.Cmd {
	return func() tea.Msg {
		t, ok := cli.(imageTagger)
		if !ok {
			return tagResultMsg{hostGen: hostGen, source: source, target: target, err: fmt.Errorf("backend ImageTag not available")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := t.ImageTag(ctx, source, target)
		return tagResultMsg{hostGen: hostGen, source: source, target: target, err: err}
	}
}

func (m App) handleTagResult(msg tagResultMsg) (tea.Model, tea.Cmd) {
	if m.staleHostGen(msg.hostGen) {
		return m, nil
	}
	if msg.err != nil {
		return m.toastModel(toastError, fmt.Sprintf("打标签失败 (%s → %s): %v", msg.source, msg.target, msg.err))
	}
	m.refreshing = true
	toastCmd := m.setToast(toastSuccess, fmt.Sprintf("已为镜像添加标签 %s", msg.target))
	return m, tea.Batch(toastCmd, m.fetchCurrentCmd())
}

// renderBuildFormLine renders the inline build/tag form when open.
func (m App) renderBuildFormLine() string {
	f := &m.buildForm
	if !f.open {
		return ""
	}
	var b strings.Builder
	title := "镜像构建"
	if f.kind == buildFormTag {
		title = "镜像打标签"
	}
	b.WriteString(m.theme.DetailSection.Render(title))
	b.WriteString("\n")
	b.WriteString(f.field1.View())
	if f.kind == buildFormBuild {
		b.WriteString("\n")
		b.WriteString(f.field2.View())
	}
	if f.inlineErr != "" {
		b.WriteString("\n")
		b.WriteString(m.theme.StatusError.Render(f.inlineErr))
	}
	b.WriteString("\n")
	b.WriteString(m.theme.Hint.Render("Enter 提交   Esc 取消"))
	return b.String()
}

// renderBuildStatusLine renders the in-flight build status line.
func (m App) renderBuildStatusLine() string {
	text := fmt.Sprintf("构建 %s", m.build.dir)
	if m.build.id != "" {
		text += " " + m.build.id
	}
	if m.build.status != "" {
		text += "  " + m.build.status
	}
	return m.theme.ToastInfo.Render(text)
}
