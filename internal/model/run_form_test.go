package model

import (
	"errors"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newRunFormApp builds an App parked on the Images tab with the sample images
// loaded, ready for `r`-driven run-form tests.
func newRunFormApp(t *testing.T, fc *fakeClient) App {
	t.Helper()
	if fc.images == nil {
		fc.images = sampleImages()
	}
	m := newPhase2App(t, fc)
	m.resource = resImages
	m.cursors[resImages] = 0
	return m
}

// openRunFormForTest presses `r` on the Images tab and returns the app with the
// form open. It fails the test if the form did not open.
func openRunFormForTest(t *testing.T, app App) App {
	t.Helper()
	next, _ := app.Update(phase2Key('r'))
	app = next.(App)
	require.True(t, app.runForm.open, "按 r 后 run 表单应打开")
	return app
}

// --- A. Opening the form ---------------------------------------------------

func TestRunFormOpensFromSelectedImage(t *testing.T) {
	fc := &fakeClient{}
	m := newRunFormApp(t, fc)

	app := openRunFormForTest(t, m)
	assert.Equal(t, "redis:7", app.runForm.imageRef,
		"imageRef 应取镜像的 RepoTags[0]")
	assert.Equal(t, "", app.runForm.name.value())
	assert.Empty(t, app.runForm.inlineErr)
	assert.False(t, app.runForm.submitting)
}

func TestRunFormDanglingImageUsesShortID(t *testing.T) {
	fc := &fakeClient{}
	m := newRunFormApp(t, fc)
	// sampleImages()[1] is the dangling image (RepoTags == nil).
	m.cursors[resImages] = 1

	app := openRunFormForTest(t, m)
	assert.Equal(t, "cccc3333dddd", app.runForm.imageRef,
		"dangling 镜像应回退到 ShortID")
	assert.Equal(t, toastInfo, app.toast.level)
	assert.Contains(t, app.toast.message, "镜像无标签")
}

func TestRunFormNoSelectedImageToasts(t *testing.T) {
	fc := &fakeClient{images: []dockerx.ImageSummary{}}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('r'))
	app := next.(App)
	assert.False(t, app.runForm.open, "无选中镜像时不应打开表单")
	assert.True(t, app.toast.visible)
	assert.Contains(t, app.toast.message, "请先选择一个镜像")
}

func TestRunFormOnlyOpensOnImagesTab(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)

	// Container tab: `r` is Restart, never the run form.
	m.resource = resContainers
	next, cmd := m.Update(phase2Key('r'))
	app := next.(App)
	assert.False(t, app.runForm.open, "容器 tab 按 r 不应打开 run 表单")
	require.NotNil(t, cmd, "容器 tab 的 r 应触发 restart")
	_ = cmd()
	assert.Equal(t, []string{"111111111111abcdef"}, fc.restartedIDs,
		"容器 tab 按 r 应重启选中容器")

	// Network / volume tabs: `r` does nothing for run.
	for _, kind := range []resourceKind{resNetworks, resVolumes} {
		m.resource = kind
		next, _ := m.Update(phase2Key('r'))
		app := next.(App)
		assert.False(t, app.runForm.open, "%s tab 按 r 不应打开 run 表单", kind.label())
	}
}

// --- B. Cancel / submit ----------------------------------------------------

func TestRunFormEscCancelsWithoutCommand(t *testing.T) {
	fc := &fakeClient{}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = next.(App)
	assert.Nil(t, cmd, "esc 取消不应发出命令")
	assert.False(t, app.runForm.open)
	assert.Empty(t, app.runForm.imageRef)
	assert.Empty(t, fc.createdContainers, "取消后不应创建容器")
}

func TestRunFormEmptyNameSubmitsEmptyName(t *testing.T) {
	fc := &fakeClient{}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)
	assert.True(t, app.runForm.submitting, "提交后应进入 submitting 状态")

	_ = cmd()
	require.Len(t, fc.createdContainers, 1)
	assert.Equal(t, "", fc.createdContainers[0].Name, "空名应原样传给 daemon")
	assert.Equal(t, "redis:7", fc.createdContainers[0].ImageRef)
}

func TestRunFormNamedSubmitPassesName(t *testing.T) {
	fc := &fakeClient{}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)
	app = typeKeys(t, app, "web1")
	assert.Equal(t, "web1", app.runForm.name.value())

	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	_ = cmd()
	require.Len(t, fc.createdContainers, 1)
	assert.Equal(t, "web1", fc.createdContainers[0].Name)
}

// --- C. Result handling ----------------------------------------------------

func TestRunFormCreateAndStartSuccessHighlightsContainer(t *testing.T) {
	fc := &fakeClient{
		containerCreateSummary: dockerx.ContainerSummary{
			ID: "new-container-id", ShortID: "new-containe", Name: "web1", State: "created",
		},
	}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)
	app = typeKeys(t, app, "web1")

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	msg := cmd()
	res, ok := msg.(runResultMsg)
	require.True(t, ok, "expected runResultMsg, got %T", msg)
	require.NoError(t, res.err)
	require.True(t, res.started, "create + start 成功时 started 应为 true")
	require.Equal(t, []string{"new-container-id"}, fc.startedIDs,
		"创建后应调用 ContainerStart")

	next, reloadCmd := app.Update(res)
	app = next.(App)
	assert.False(t, app.runForm.open, "成功后表单应关闭")
	assert.Equal(t, resContainers, app.resource, "成功后应切到容器列表")
	assert.Equal(t, "new-container-id", app.highlightContainerID,
		"成功后应设置高亮容器 ID")
	assert.Equal(t, toastSuccess, app.toast.level)
	assert.Contains(t, app.toast.message, "已创建并启动")
	assert.Contains(t, app.toast.message, "web1")
	assert.NotNil(t, reloadCmd, "成功后应刷新容器列表")
}

func TestRunFormCreateOKStartFailStillHighlights(t *testing.T) {
	fc := &fakeClient{
		containerCreateSummary: dockerx.ContainerSummary{
			ID: "new-container-id", ShortID: "new-containe", Name: "web1", State: "created",
		},
		startErr: errors.New("port already allocated"),
	}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)
	app = typeKeys(t, app, "web1")

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	res := cmd().(runResultMsg)
	require.NoError(t, res.err, "create 成功时 err 应为空")
	require.False(t, res.started, "start 失败时 started 应为 false")
	require.Error(t, res.startErr)

	next, _ = app.Update(res)
	app = next.(App)
	assert.False(t, app.runForm.open, "容器已创建，表单应关闭")
	assert.Equal(t, resContainers, app.resource, "容器确实存在，应切到容器列表")
	assert.Equal(t, "new-container-id", app.highlightContainerID,
		"start 失败也应高亮已创建的容器")
	assert.Equal(t, toastError, app.toast.level, "start 失败应使用 error toast")
	assert.Contains(t, app.toast.message, "启动失败")
	assert.Contains(t, app.toast.message, "port already allocated")
}

func TestRunFormCreateFailureKeepsFormOpen(t *testing.T) {
	fc := &fakeClient{containerCreateErr: errors.New("no such image")}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)
	app = typeKeys(t, app, "web1")

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	res := cmd().(runResultMsg)
	require.Error(t, res.err)

	next, _ = app.Update(res)
	app = next.(App)
	assert.True(t, app.runForm.open, "create 失败时表单应保持打开以便重试")
	assert.NotEmpty(t, app.runForm.inlineErr, "失败应在表单内回显错误")
	assert.Contains(t, app.runForm.inlineErr, "no such image")
	assert.False(t, app.runForm.submitting, "失败后应解除 submitting")
	assert.Equal(t, resImages, app.resource, "失败不应切换 tab")
	assert.Empty(t, app.highlightContainerID)
	assert.Empty(t, fc.startedIDs, "create 失败不应尝试 start")
}

// --- D. Input ownership ----------------------------------------------------

func TestRunFormOwnsAllKeysWhileOpen(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)

	for _, r := range []rune{'q', 's', 'd', 'r'} {
		next, _ := app.Update(phase2Key(r))
		app = next.(App)
		assert.True(t, app.runForm.open, "key %q 不应关闭表单", string(r))
	}
	assert.Equal(t, "qsdr", app.runForm.name.value(),
		"q/s/d/r 应进入输入框而不是触发全局快捷键")
	assert.Equal(t, resImages, app.resource, "输入不应切换 tab")
	assert.Empty(t, fc.startedIDs, "s 不应触发容器启动")
	assert.Empty(t, fc.removedIDs, "d 不应触发删除")
	assert.Empty(t, fc.restartedIDs, "r 不应触发重启")
}

// --- E. Stale generation ---------------------------------------------------

func TestRunFormStaleResultIsDropped(t *testing.T) {
	fc := &fakeClient{}
	m := newRunFormApp(t, fc)
	app := openRunFormForTest(t, m)
	app = typeKeys(t, app, "web1")

	// A result from a previous host generation must not touch any state.
	stale := runResultMsg{
		hostGen: app.hostGen + 99,
		summary: dockerx.ContainerSummary{ID: "stale-id", Name: "stale"},
		started: true,
	}
	next, cmd := app.Update(stale)
	app = next.(App)
	assert.Nil(t, cmd, "过期结果不应发出命令")
	assert.True(t, app.runForm.open, "过期结果不应关闭表单")
	assert.Equal(t, "web1", app.runForm.name.value(), "过期结果不应清空输入")
	assert.Empty(t, app.highlightContainerID, "过期结果不应设置高亮")
	assert.Equal(t, resImages, app.resource, "过期结果不应切换 tab")
}

// --- F. One-shot highlight -------------------------------------------------

func TestRunFormHighlightConsumedByContainersMsg(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.resource = resContainers
	m.cursors[resContainers] = 0
	m.highlightContainerID = "222222222222abcdef"

	next, _ := m.Update(containersMsg{
		containers: sampleContainers(),
		fetchedAt:  time.Now(),
	})
	app := next.(App)
	assert.Equal(t, 1, app.cursors[resContainers],
		"cursor 应定位到高亮容器")
	assert.Empty(t, app.highlightContainerID, "高亮应被一次性消费并清空")

	// A second refresh must not move the cursor again.
	app.cursors[resContainers] = 0
	next, _ = app.Update(containersMsg{
		containers: sampleContainers(),
		fetchedAt:  time.Now(),
	})
	app = next.(App)
	assert.Equal(t, 0, app.cursors[resContainers],
		"高亮消费后再次刷新不应移动 cursor")
}
