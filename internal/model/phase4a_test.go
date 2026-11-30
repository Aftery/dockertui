package model

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/aftery/dockertui/internal/dockerx"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- A. System prune modal -------------------------------------------------

func TestPhase4ASystemPruneModalDefaultsToggleAndKeyIsolation(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.resource = resContainers

	next, cmd := m.Update(phase2Key('p'))
	require.Nil(t, cmd)
	app := next.(App)
	require.True(t, app.pruneModal.open)

	assert.True(t, app.pruneModal.selected[prContainers])
	assert.True(t, app.pruneModal.selected[prImages])
	assert.True(t, app.pruneModal.selected[prNetworks])
	assert.True(t, app.pruneModal.selected[prBuildCache])
	assert.False(t, app.pruneModal.selected[prVolumes])

	var nm tea.Model
	var _ tea.Cmd
	nm, _ = app.Update(phase2Key('j'))
	app = nm.(App)
	assert.Equal(t, prImages, app.pruneModal.cursor)

	nm, _ = app.Update(phase2Key(' '))
	app = nm.(App)
	assert.False(t, app.pruneModal.selected[prImages])

	for _, r := range []rune{'q', 's', 'd', '?', 'n', 'b', 'T', 'D'} {
		nm, _ = app.Update(phase2Key(r))
		app = nm.(App)
		assert.Nil(t, cmd, "key %q must be captured by the prune modal", string(r))
		assert.True(t, app.pruneModal.open)
	}
	assert.Empty(t, fc.startedIDs)
	assert.Empty(t, fc.removedIDs)

	nm, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = nm.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.pruneModal.open)
	assert.Empty(t, fc.systemPruneOpts)
}

func TestPhase4ASystemPruneConfirmDispatchesAndSummarizes(t *testing.T) {
	fc := &fakeClient{
		containers: sampleContainers(),
		systemPruneReport: SystemPruneReport{
			ContainersDeleted: 2,
			ImagesDeleted:     3,
			NetworksDeleted:   1,
			BuildCacheDeleted: 0,
			VolumesDeleted:    0,
			SpaceReclaimed:    1024,
		},
	}
	m := newPhase2App(t, fc)
	m.resource = resContainers

	next, _ := m.Update(phase2Key('p'))
	app := next.(App)
	require.True(t, app.pruneModal.open)

	var nm2 tea.Model
	nm2, _ = app.Update(phase2Key('G'))
	app = nm2.(App)
	assert.Equal(t, prVolumes, app.pruneModal.cursor)
	nm2, _ = app.Update(phase2Key(' '))
	app = nm2.(App)
	assert.True(t, app.pruneModal.selected[prVolumes])

	next, cmd := app.Update(phase2Key('y'))
	app = next.(App)
	require.NotNil(t, cmd)
	assert.False(t, app.pruneModal.open)

	msg := cmd()
	prMsg, ok := msg.(systemPruneResultMsg)
	require.True(t, ok, "expected systemPruneResultMsg, got %T", msg)

	require.Len(t, fc.systemPruneOpts, 1)
	assert.True(t, fc.systemPruneOpts[0].Volumes)

	next, reloadCmd := app.Update(prMsg)
	app = next.(App)
	view := app.View()
	assert.Contains(t, view, "已清理 2 容器 / 3 镜像 / 1 网络 / 0 构建缓存 / 0 卷，释放 1.0 KiB")
	require.NotNil(t, reloadCmd, "system prune must refresh the current resource")
}

func TestPhase4ASystemPrunePartialFailureSummary(t *testing.T) {
	fc := &fakeClient{
		containers: sampleContainers(),
		systemPruneReport: SystemPruneReport{
			ContainersDeleted: 1,
			SpaceReclaimed:    512,
			Errs:              map[string]error{"volumes": errors.New("volume in use")},
		},
	}
	m := newPhase2App(t, fc)
	m.resource = resContainers

	next, _ := m.Update(phase2Key('p'))
	next, cmd := next.Update(phase2Key('y'))
	require.NotNil(t, cmd)

	app, _ := next.Update(cmd())
	view := app.(App).View()
	assert.Contains(t, view, "部分失败: 1 项")
	assert.Contains(t, view, "volume in use")
}

func TestPhase4ASystemPruneErrorToastsAndRefreshes(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers(), systemPruneErr: errors.New("daemon down")}
	m := newPhase2App(t, fc)
	m.resource = resContainers

	next, _ := m.Update(phase2Key('p'))
	next, cmd := next.Update(phase2Key('y'))
	require.NotNil(t, cmd)

	app, reloadCmd := next.Update(cmd())
	view := app.(App).View()
	assert.Contains(t, view, "系统清理失败")
	require.NotNil(t, reloadCmd)
}

// --- B. Network/volume create ----------------------------------------------

func TestPhase4ACreateNetworkSubmitAndRouting(t *testing.T) {
	fc := &fakeClient{networks: sampleNetworks()}
	m := newPhase2App(t, fc)
	m.resource = resNetworks

	next, _ := m.Update(phase2Key('n'))
	app := next.(App)
	require.True(t, app.createForm.open)
	assert.Equal(t, createNetwork, app.createForm.kind)

	app = typeKeys(t, app, "my-net")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	msg := cmd()
	cr, ok := msg.(createResultMsg)
	require.True(t, ok, "expected createResultMsg, got %T", msg)
	assert.Equal(t, createNetwork, cr.kind)
	assert.Equal(t, "my-net", cr.name)

	require.Len(t, fc.createdNetworks, 1)
	assert.Equal(t, "my-net", fc.createdNetworks[0].Name)
	assert.Equal(t, "bridge", fc.createdNetworks[0].Driver)
	assert.False(t, fc.createdNetworks[0].Internal)

	next, reloadCmd := app.Update(cr)
	app = next.(App)
	assert.False(t, app.createForm.open)
	assert.Contains(t, app.View(), "已创建网络 my-net")
	require.NotNil(t, reloadCmd)
}

func TestPhase4ACreateVolumeSubmitAndEmptyName(t *testing.T) {
	fc := &fakeClient{volumes: sampleVolumes()}
	m := newPhase2App(t, fc)
	m.resource = resVolumes

	next, _ := m.Update(phase2Key('n'))
	app := next.(App)
	require.Equal(t, createVolume, app.createForm.kind)

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	assert.Nil(t, cmd)
	assert.Contains(t, app.View(), "名称不能为空")
	assert.Empty(t, fc.createdVolumes)

	app = typeKeys(t, app, "my-vol")
	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)
	cr := cmd().(createResultMsg)
	require.Equal(t, createVolume, cr.kind)

	require.Len(t, fc.createdVolumes, 1)
	assert.Equal(t, "my-vol", fc.createdVolumes[0].Name)
	assert.Equal(t, "local", fc.createdVolumes[0].Driver)
}

func TestPhase4ACreateNetworkInternalToggleAndEscCancel(t *testing.T) {
	fc := &fakeClient{networks: sampleNetworks()}
	m := newPhase2App(t, fc)
	m.resource = resNetworks

	next, cmd := m.Update(phase2Key('n'))
	app := next.(App)

	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	app = next.(App)
	assert.True(t, app.createForm.internalFocused)

	next, _ = app.Update(phase2Key(' '))
	app = next.(App)
	assert.True(t, app.createForm.internal)

	next, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	app = next.(App)
	assert.Nil(t, cmd)
	assert.False(t, app.createForm.open)
	assert.Empty(t, fc.createdNetworks)
}

func TestPhase4ACreateErrorKeepsFormOpen(t *testing.T) {
	fc := &fakeClient{networks: sampleNetworks(), networkCreateErr: errors.New("already exists")}
	m := newPhase2App(t, fc)
	m.resource = resNetworks

	next, _ := m.Update(phase2Key('n'))
	app := typeKeys(t, next.(App), "dup-net")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)

	next, _ = next.Update(cmd())
	app = next.(App)
	assert.True(t, app.createForm.open, "create error must keep the form open")
	assert.Contains(t, app.View(), "already exists")
}

func TestPhase4ACreateRoutingOnWrongTab(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.resource = resContainers

	next, _ := m.Update(phase2Key('n'))
	app := next.(App)
	assert.False(t, app.createForm.open)
	assert.Contains(t, app.View(), "仅网络 / 数据卷支持创建")
}

// --- C. Image build / tag --------------------------------------------------

func TestPhase4ABuildDoneReloadsAndToasts(t *testing.T) {
	old := tarBuildContext
	defer func() { tarBuildContext = old }()
	tarBuildContext = func(string) (io.ReadCloser, error) { return nopCloser{}, nil }

	fc := &fakeClient{
		images: sampleImages(),
		buildEvents: []BuildProgress{
			{Status: "Step 1/2", ID: "s1"},
			{Status: "Build complete", Done: true},
		},
	}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('b'))
	app := next.(App)
	require.True(t, app.buildForm.open)
	assert.Equal(t, buildFormBuild, app.buildForm.kind)

	app = typeKeys(t, app, "/tmp/ctx")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	app = next.(App)
	app = typeKeys(t, app, "myapp:latest")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)
	assert.False(t, app.buildForm.open)
	assert.True(t, app.build.active)

	startMsg := cmd().(buildStartedMsg)
	require.NoError(t, startMsg.err)

	next, waitCmd := app.Update(startMsg)
	app = next.(App)
	require.NotNil(t, waitCmd)

	var reloadCmd tea.Cmd
	for waitCmd != nil {
		msg := waitCmd()
		next, reloadCmd = app.Update(msg)
		app = next.(App)
		waitCmd = reloadCmd
		if !app.build.active {
			reloadCmd = waitCmd
			break
		}
	}

	assert.False(t, app.build.active, "build should be complete after Done")
	assert.Contains(t, app.View(), "镜像构建完成")
	assert.NotNil(t, reloadCmd)
}

func TestPhase4ABuildErrorToasts(t *testing.T) {
	old := tarBuildContext
	defer func() { tarBuildContext = old }()
	tarBuildContext = func(string) (io.ReadCloser, error) { return nopCloser{}, nil }

	fc := &fakeClient{
		images:      sampleImages(),
		buildEvents: []BuildProgress{{Status: "Step 1/1", Err: errors.New("failed to build")}},
	}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('b'))
	app := next.(App)
	app = typeKeys(t, app, "/tmp/ctx")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	app = next.(App)
	app = typeKeys(t, app, "t:1")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)

	startMsg := cmd().(buildStartedMsg)
	next, waitCmd := app.Update(startMsg)
	app = next.(App)
	require.NotNil(t, waitCmd)

	next, _ = app.Update(waitCmd())
	app = next.(App)
	assert.Contains(t, app.View(), "构建失败")
	assert.Contains(t, app.View(), "failed to build")
	assert.False(t, app.build.active)
}

func TestPhase4ABuildTagReloadsAndToasts(t *testing.T) {
	fc := &fakeClient{images: sampleImages()}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('T'))
	app := next.(App)
	require.True(t, app.buildForm.open)
	assert.Equal(t, buildFormTag, app.buildForm.kind)

	app = typeKeys(t, app, "redis:latest")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	require.NotNil(t, cmd)

	tagMsg := cmd().(tagResultMsg)
	require.Len(t, fc.tagCalls, 1)
	assert.Equal(t, "redis:latest", fc.tagCalls[0].Target)

	next, reloadCmd := app.Update(tagMsg)
	app = next.(App)
	assert.Contains(t, app.View(), "已为镜像添加标签 redis:latest")
	require.NotNil(t, reloadCmd)
}

func TestPhase4ABuildStaleGenerationDropped(t *testing.T) {
	old := tarBuildContext
	defer func() { tarBuildContext = old }()
	tarBuildContext = func(string) (io.ReadCloser, error) { return nopCloser{}, nil }

	fc := &fakeClient{images: sampleImages(), buildEvents: []BuildProgress{{Status: "Step 1/1", Done: true}}}
	m := newPhase2App(t, fc)
	m.resource = resImages

	next, _ := m.Update(phase2Key('b'))
	app := next.(App)
	app = typeKeys(t, app, "/tmp/ctx")
	next, _ = app.Update(tea.KeyMsg{Type: tea.KeyTab})
	app = next.(App)
	app = typeKeys(t, app, "t:1")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	startMsg := cmd().(buildStartedMsg)
	gen := startMsg.gen

	app.build.stop()

	next, _ = app.Update(buildProgressMsg{gen: gen, ev: BuildProgress{Status: "stale"}})
	app = next.(App)
	assert.NotEqual(t, "stale", app.build.status, "stale generation must not update status")
	assert.Equal(t, "打包构建上下文", app.build.status)
}

// --- D. Disk usage backfill -------------------------------------------------

func TestPhase4ADiskUsageBackfillAndToast(t *testing.T) {
	fc := &fakeClient{
		volumes: []dockerx.VolumeSummary{
			{Name: "pgdata", SizeBytes: -1},
			{Name: "cache-vol", SizeBytes: -1},
		},
		images: []dockerx.ImageSummary{
			{ID: "sha256:aaaa1111bbbb2222", ShortID: "aaaa1111bbbb", Size: 1},
		},
		diskUsageReport: DiskUsageReport{
			LayersSize: 2048,
			Volumes: []dockerx.VolumeSummary{
				{Name: "pgdata", SizeBytes: 999},
				{Name: "cache-vol", SizeBytes: 7},
			},
			Images: []dockerx.ImageSummary{
				{ID: "sha256:aaaa1111bbbb2222", ShortID: "aaaa1111bbbb", Size: 4096},
			},
		},
	}
	m := newPhase2App(t, fc)
	m.resource = resVolumes

	next, cmd := m.Update(phase2Key('D'))
	require.NotNil(t, cmd)
	app := next.(App)

	duMsg := cmd().(diskUsageResultMsg)
	require.NoError(t, duMsg.err)

	next, _ = app.Update(duMsg)
	app = next.(App)
	assert.Equal(t, int64(999), app.volumes[0].SizeBytes)
	assert.Equal(t, int64(7), app.volumes[1].SizeBytes)
	assert.Equal(t, int64(4096), app.images[0].Size)
	assert.NotNil(t, app.diskUsage)
	assert.Contains(t, app.View(), "磁盘: 镜像 1 层 / 卷 2，LayersSize 2.0 KiB")
}

// --- E. Pagination ----------------------------------------------------------

func TestPhase4APaginationWindowClampAndIndicator(t *testing.T) {
	fc := &fakeClient{}
	m := newPhase2App(t, fc)
	m.resource = resContainers
	m.containers = make([]dockerx.ContainerSummary, 1200)
	for i := range m.containers {
		m.containers[i] = dockerx.ContainerSummary{ID: "id", Name: "c", State: "exited"}
	}

	assert.True(t, m.paged())
	assert.Equal(t, 3, m.pageCount())
	assert.Contains(t, m.View(), "第 1/3 页")

	m.clampCursor()
	m.setCursor(m.pageEnd() - 1)
	assert.Equal(t, 499, m.cursor())

	m.pageDown()
	assert.Equal(t, 1, m.page[m.resource])
	assert.Equal(t, 500, m.cursor())

	m.pageUp()
	assert.Equal(t, 0, m.page[m.resource])
	assert.Equal(t, 0, m.cursor())

	m.moveCursorWindow(-1)
	assert.Equal(t, 0, m.cursor())
}

func TestPhase4APaginationSinglePageKeepsContinuousBehavior(t *testing.T) {
	fc := &fakeClient{}
	m := newPhase2App(t, fc)
	m.resource = resContainers
	m.containers = make([]dockerx.ContainerSummary, 3)

	assert.False(t, m.paged())
	assert.Equal(t, "", m.pageIndicator())

	m.setCursor(0)
	m.moveCursor(1)
	assert.Equal(t, 1, m.cursor())
	m.setCursor(2)
	assert.Equal(t, 2, m.cursor())
}

// --- F. Mouse ---------------------------------------------------------------

func TestPhase4AMouseWheelMovesCursorAndModalBlocks(t *testing.T) {
	fc := &fakeClient{containers: sampleContainers()}
	m := newPhase2App(t, fc)
	m.resource = resContainers
	m.containers = make([]dockerx.ContainerSummary, 20)
	for i := range m.containers {
		m.containers[i] = dockerx.ContainerSummary{Name: "c", State: "exited"}
	}

	next, cmd := m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	assert.Nil(t, cmd)
	assert.Equal(t, 3, next.(App).cursors[resContainers])

	next, _ = next.Update(phase2Key('p'))
	app := next.(App)
	require.True(t, app.pruneModal.open)

	next, cmd = app.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	assert.Nil(t, cmd)
	assert.Equal(t, 3, next.(App).cursors[resContainers], "mouse must not cross the prune modal")
}

// --- G. Tar helper ----------------------------------------------------------

type nopCloser struct{}

func (nopCloser) Read(p []byte) (int, error) { return 0, io.EOF }
func (nopCloser) Close() error               { return nil }

func TestPhase4ABuildContextTarCreatesSafeArchive(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sub", "a.txt"), []byte("hi"), 0o644))

	rc, err := buildContextTar(dir)
	require.NoError(t, err)
	defer rc.Close()

	data, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Contains(t, string(data), "Dockerfile")
	assert.Contains(t, string(data), "sub/a.txt")
}

func TestPhase4ABuildContextTarRejectsNonDirectory(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "file.txt")
	require.NoError(t, os.WriteFile(f, []byte("x"), 0o644))

	_, err := buildContextTar(f)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not a directory")
}
