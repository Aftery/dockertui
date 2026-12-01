# 运行容器完整参数表单 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把 Images tab 的 `r` 表单扩成能配置端口、环境变量、挂载、restart、网络、entrypoint 的居中弹层，并用 `docker run -d` 语义创建并启动容器。

**Architecture:** `dockerx` 扩展 `ContainerCreateOptions` 并映射到 Engine API；`model` 用纯函数解析 Docker CLI 风格的逗号分隔字符串；`runForm` 从内联状态行改为居中弹层，`Tab` 切字段、`Enter` 提交、错误聚焦到字段；成功/失败/高亮语义保持不变。

**Tech Stack:** Go 1.27、Bubble Tea v1.3、Bubbles textinput、testify、httptest、`github.com/docker/go-connections/nat`。

**Spec:** `docs/superpowers/specs/2026-12-01-run-container-form-design.md`

## Global Constraints

- 不引入新依赖；`github.com/docker/go-connections/nat` 已是直接依赖。
- 现有 `runResultMsg` / `handleRunResult` 的成功、失败、stale hostGen 语义不变。
- 表单打开期间独占所有按键；鼠标不穿透（`modalOpen()` 已含 `runForm.open`）。
- 解析错误以字段名开头（`端口: ...`），直接进 `runForm.inlineErr`。
- 本计划不含 git 提交步骤（用户未要求提交）。
- 每个任务结束都要 `gofmt -l .` 无输出、`go test ./internal/...` 通过。

## Review Focus

按「最可能伤到用户」排序，每条在本计划对应任务里已有测试：

1. 单值端口 `8080` 是「容器端口 + 随机宿主端口」，不是错误输入（Task 2）。
2. `53:53/udp`、`sctp` 必须以 `53/udp` 为键同时进入 `ExposedPorts` 与 `PortBindings`，否则 daemon 按 tcp 暴露（Task 1、2）。
3. Windows 源路径 `C:\data:/data` 不能被冒号切错；Windows 容器目标 `C:\data:C:\app` 必须明确报错（Task 2）。
4. 超过 256 字符的环境变量/挂载串不能被 `textinput` 静默截断（Task 3）。
5. 表单打开时 `q/s/d/r` 必须进入输入框，不能触发退出/停止/删除/重启（Task 3）。

---

### Task 1: dockerx 结构化创建参数与 Engine 映射

**Files:**
- Modify: `internal/dockerx/client.go`（`ContainerCreateOptions` 附近，约 38–42 行）
- Modify: `internal/dockerx/containers.go`（`ContainerCreate`，约 74–97 行）
- Test: `internal/dockerx/containers_create_test.go`

**Interfaces:**
- Produces:
  ```go
  type ContainerCreateOptions struct {
      Name          string
      ImageRef      string
      Env           []string
      Ports         []PortMapping
      Mounts        []MountSpec
      RestartPolicy string
      Network       string
      Entrypoint    []string
  }
  type PortMapping struct { HostPort, ContainerPort, Protocol string }
  type MountSpec struct { Source, Target string; ReadOnly bool }
  ```
- Produces behavior: 空 `RestartPolicy` 视为 `no`；空 `Protocol` 视为 `tcp`；空 `HostPort` 发送随机映射。
- 既有 `ContainerCreate` 签名与 `runCmdHost` 调用方式不变。

- [x] **Step 1: 写失败测试**

在 `containers_create_test.go` 增加一个捕获请求体的用例（复用文件内 `newTestClient` / `createResponseBody`）：

```go
func TestContainerCreateMapsFullOptions(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.47")
			_, _ = w.Write([]byte("OK"))
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(createResponseBody()))
		case strings.HasSuffix(r.URL.Path, "/json"):
			_ = json.NewEncoder(w).Encode(container.InspectResponse{
				ContainerJSONBase: &container.ContainerJSONBase{ID: createdContainerID, Name: "/web"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := newTestClient(t, srv)
	_, err := cli.ContainerCreate(context.Background(), ContainerCreateOptions{
		Name: "web", ImageRef: "nginx:1.27",
		Env:        []string{"APP_ENV=prod", "EMPTY="},
		Entrypoint: []string{"/bin/sh", "-c"},
		Ports: []PortMapping{
			{HostPort: "8080", ContainerPort: "80", Protocol: "tcp"},
			{HostPort: "", ContainerPort: "53", Protocol: "udp"},
			{HostPort: "3868", ContainerPort: "3868", Protocol: "sctp"},
		},
		Mounts: []MountSpec{
			{Source: "/data", Target: "/data", ReadOnly: true},
			{Source: "appvol", Target: "/var/lib/app"},
		},
		RestartPolicy: "on-failure:3",
		Network:       "appnet",
	})
	require.NoError(t, err)

	assert.Equal(t, []any{"APP_ENV=prod", "EMPTY="}, got["Env"])
	assert.Equal(t, []any{"/bin/sh", "-c"}, got["Entrypoint"])
	assert.Contains(t, got["ExposedPorts"], "80/tcp")
	assert.Contains(t, got["ExposedPorts"], "53/udp")
	assert.Contains(t, got["ExposedPorts"], "3868/sctp")

	hc := got["HostConfig"].(map[string]any)
	pb := hc["PortBindings"].(map[string]any)
	assert.Equal(t, "8080", firstHostPort(pb, "80/tcp"))
	assert.Equal(t, "", firstHostPort(pb, "53/udp"))
	assert.Equal(t, []any{"/data:/data:ro", "appvol:/var/lib/app"}, hc["Binds"])
	assert.Equal(t, map[string]any{"Name": "on-failure", "MaximumRetryCount": float64(3)}, hc["RestartPolicy"])
	assert.Equal(t, "appnet", hc["NetworkMode"])
}

func firstHostPort(pb map[string]any, key string) string {
	list := pb[key].([]any)
	return list[0].(map[string]any)["HostPort"].(string)
}
```

再补一条默认值用例：`ContainerCreateOptions{ImageRef: "alpine:3.20"}` 的请求体里 `HostConfig.RestartPolicy` 为 `{"Name":"no","MaximumRetryCount":0}`，且没有 `PortBindings`/`Binds`/`Env`/`Entrypoint`。

- [x] **Step 2: 运行并确认失败**

Run: `go test ./internal/dockerx/ -run TestContainerCreateMapsFullOptions -v`
Expected: FAIL（新字段不存在，编译错误）。

- [x] **Step 3: 实现 DTO 与映射**

`client.go`：按 Interfaces 增加结构与字段。

`containers.go` 的 `ContainerCreate`：

- `cfg := &container.Config{Image: opts.ImageRef, Env: opts.Env, Entrypoint: opts.Entrypoint}`。
- `hc := &container.HostConfig{}`；`RestartPolicy` 通过 `parseRestartPolicy(opts.RestartPolicy)` 生成（空→`no`，`on-failure:N` 拆 `Name`+`MaximumRetryCount`）；`Network` 非空时 `hc.NetworkMode = container.NetworkMode(opts.Network)`。
- 端口：对每个 `PortMapping` 用 `nat.NewPort(protoOrDefault(p.Protocol), p.ContainerPort)`；失败返回 `fmt.Errorf("create container from image %s (%s): %w", ...)`。成功则写入 `cfg.ExposedPorts` 与 `hc.PortBindings`。
- 挂载：`hc.Binds` 拼 `Source + ":" + Target`，`ReadOnly` 追加 `":ro"`。本地辅助函数 `parseRestartPolicy`、`protoOrDefault` 放在 `containers.go` 的 `ContainerCreate` 附近。

- [x] **Step 4: 运行并确认通过**

Run: `go test ./internal/dockerx/ -v`
Expected: 全部 PASS（既有 create 用例不回归）。

---

### Task 2: 表单字段解析与校验

**Files:**
- Create: `internal/model/run_form_parse.go`
- Test: `internal/model/run_form_parse_test.go`

**Interfaces:**
- Consumes: Task 1 的 `dockerx.PortMapping` / `dockerx.MountSpec`。
- Produces:
  ```go
  func parsePorts(raw string) ([]dockerx.PortMapping, error)
  func parseEnv(raw string) ([]string, error)
  func parseMounts(raw string) ([]dockerx.MountSpec, error)
  func parseRestart(raw string) (string, error)
  func parseEntrypoint(raw string) []string
  ```
- 约定：逗号分隔、`TrimSpace`、丢弃空项；错误前缀分别是 `端口:`、`环境变量:`、`挂载:`、`restart:`。

- [x] **Step 1: 写失败测试**

`run_form_parse_test.go`（表驱动，断言关键值）：

```go
func TestParsePorts(t *testing.T) {
	cases := []struct {
		name, raw string
		want      []dockerx.PortMapping
		errSub    string
	}{
		{"container only", "8080", []dockerx.PortMapping{{ContainerPort: "8080", Protocol: "tcp"}}, ""},
		{"host and container", "8080:80", []dockerx.PortMapping{{HostPort: "8080", ContainerPort: "80", Protocol: "tcp"}}, ""},
		{"random host", ":80", []dockerx.PortMapping{{ContainerPort: "80", Protocol: "tcp"}}, ""},
		{"udp", "53:53/udp", []dockerx.PortMapping{{HostPort: "53", ContainerPort: "53", Protocol: "udp"}}, ""},
		{"sctp", "3868:3868/sctp", []dockerx.PortMapping{{HostPort: "3868", ContainerPort: "3868", Protocol: "sctp"}}, ""},
		{"list with spaces", "8080:80, 443:443", []dockerx.PortMapping{{HostPort: "8080", ContainerPort: "80", Protocol: "tcp"}, {HostPort: "443", ContainerPort: "443", Protocol: "tcp"}}, ""},
		{"non numeric", "abc", nil, "端口:"},
		{"out of range", "70000:80", nil, "端口:"},
		{"bad protocol", "80/icmp", nil, "端口:"},
		{"too many parts", "1:2:3", nil, "端口:"},
	}
	// 循环：got, err := parsePorts(c.raw)；err 用 assert.ErrorContains，正常用 assert.Equal
}

func TestParseMounts(t *testing.T) {
	cases := []struct {
		name, raw string
		want      []dockerx.MountSpec
		errSub    string
	}{
		{"bind ro", "/data:/data:ro", []dockerx.MountSpec{{Source: "/data", Target: "/data", ReadOnly: true}}, ""},
		{"named volume", "appvol:/var/lib/app", []dockerx.MountSpec{{Source: "appvol", Target: "/var/lib/app"}}, ""},
		{"windows source", `C:\data:/data`, []dockerx.MountSpec{{Source: `C:\data`, Target: "/data"}}, ""},
		{"explicit rw", "/a:/b:rw", []dockerx.MountSpec{{Source: "/a", Target: "/b"}}, ""},
		{"missing target", "/data:", nil, "挂载:"},
		{"missing source", ":/data", nil, "挂载:"},
		{"windows target unsupported", `C:\data:C:\app`, nil, "挂载:"},
	}
}

func TestParseEnv(t *testing.T)       // "A=1,B=2"；"EMPTY=" 保留；"A=1, ,B=2" 丢空项；"NOEQUALS"/"=v" 报错
func TestParseRestart(t *testing.T)   // ""→"no"；no/always/unless-stopped/on-failure/on-failure:3；"On-Failure:2" 归一化；"foo"/"on-failure:x"/"on-failure:-1" 报错
func TestParseEntrypoint(t *testing.T) // ""/空白→nil；"/bin/sh -c"→两个元素
func TestParseLongListsAreNotTruncated(t *testing.T) // strings.Repeat("A=1,", 100) 解析出 100 项
```

- [x] **Step 2: 运行并确认失败**

Run: `go test ./internal/model/ -run TestParse -v`
Expected: FAIL（符号不存在）。

- [x] **Step 3: 实现解析器**

要点：

- `splitList(raw)` 内部辅助：Split 逗号 → Trim → 丢空。
- 端口：按 `/` 拆协议（默认 tcp，只接受 tcp/udp/sctp）；剩余按 `:` 拆 1 或 2 段（>2 报错）；每段用 `strconv.Atoi` 并校验 1–65535；1 段即容器端口。
- 挂载：先看最右段是否为 `ro`/`rw`（是则剥掉），再按**最后一个**冒号拆源/目标；要求源、目标非空且目标以 `/` 开头（这条同时拒绝 Windows 容器目标）。
- 环境变量：必须含 `=`，且 `=` 前非空。
- restart：Trim + `strings.ToLower`；空→`no`；`on-failure` 可带 `:N`（N 为 ≥0 整数）；其余只允许 `no`/`always`/`unless-stopped`。
- entrypoint：`strings.Fields`；空返回 nil。

- [x] **Step 4: 运行并确认通过**

Run: `go test ./internal/model/ -run TestParse -v`
Expected: 全部 PASS。

---

### Task 3: 表单状态、焦点、校验与提交

**Files:**
- Modify: `internal/model/run_form.go`
- Modify: `internal/model/resource_items.go`（加 `setCharLimit`）
- Modify: `internal/model/app_test.go`（`containerCreateCall` 记录完整 opts）
- Test: `internal/model/run_form_test.go`

**Interfaces:**
- Consumes: Task 2 的 5 个解析函数；Task 1 的 DTO。
- Produces:
  ```go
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
  func (f *runForm) focusedInput() *textInputState
  func (f *runForm) focusField(field runField) tea.Cmd
  func (m App) runFormOptions() (dockerx.ContainerCreateOptions, runField, error)
  ```
- `runForm` 保留 `name` 字段与「初始焦点在名称」，既有测试中 `app.runForm.name.value()` 的断言不改。

- [x] **Step 1: 写失败测试**

`run_form_test.go` 新增：

```go
func TestRunFormTabCyclesFocus(t *testing.T) {
	app := openRunFormForTest(t, newRunFormApp(t, &fakeClient{}))
	assert.Equal(t, fieldName, app.runForm.focus)

	app = pressKeys(app, "tab") // 依次 tab 7 次回到起点
	assert.Equal(t, fieldPorts, app.runForm.focus)
	for i := 0; i < 6; i++ { app = pressKeys(app, "tab") }
	assert.Equal(t, fieldName, app.runForm.focus, "tab 应循环")
	app = pressKeys(app, "shift+tab")
	assert.Equal(t, fieldEntrypoint, app.runForm.focus, "shift+tab 应反向循环")
}

func TestRunFormInvalidPortBlocksSubmit(t *testing.T) {
	fc := &fakeClient{}
	app := openRunFormForTest(t, newRunFormApp(t, fc))
	app = pressKeys(app, "tab")          // 焦点到端口
	app = typeKeys(t, app, "not-a-port")
	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)

	assert.Nil(t, cmd, "校验失败不应发出命令")
	assert.Contains(t, app.runForm.inlineErr, "端口:")
	assert.Equal(t, fieldPorts, app.runForm.focus, "焦点应跳到出错字段")
	assert.Empty(t, fc.createdContainers, "校验失败不应调用 ContainerCreate")
	assert.False(t, app.runForm.submitting)
}

func TestRunFormSubmitsFullOptions(t *testing.T) {
	fc := &fakeClient{containerCreateSummary: dockerx.ContainerSummary{ID: "new-id", Name: "web"}}
	app := openRunFormForTest(t, newRunFormApp(t, fc))
	app = typeKeys(t, app, "web")
	app = pressKeys(app, "tab"); app = typeKeys(t, app, "8080:80")
	app = pressKeys(app, "tab"); app = typeKeys(t, app, "APP_ENV=prod")
	app = pressKeys(app, "tab"); app = typeKeys(t, app, "/data:/data:ro")
	app = pressKeys(app, "tab"); // restart 默认 no，保持
	app = pressKeys(app, "tab"); app = typeKeys(t, app, "appnet")
	app = pressKeys(app, "tab"); app = typeKeys(t, app, "/bin/sh")

	next, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = next.(App)
	require.NotNil(t, cmd)
	msg := cmd().(runResultMsg)
	require.NoError(t, msg.err)

	require.Len(t, fc.createdContainers, 1)
	got := fc.createdContainers[0].Options
	assert.Equal(t, "web", got.Name)
	assert.Equal(t, []string{"APP_ENV=prod"}, got.Env)
	assert.Equal(t, []dockerx.PortMapping{{HostPort: "8080", ContainerPort: "80", Protocol: "tcp"}}, got.Ports)
	assert.Equal(t, []dockerx.MountSpec{{Source: "/data", Target: "/data", ReadOnly: true}}, got.Mounts)
	assert.Equal(t, "no", got.RestartPolicy)
	assert.Equal(t, "appnet", got.Network)
	assert.Equal(t, []string{"/bin/sh"}, got.Entrypoint)
}

func TestRunFormAcceptsLongEnvList(t *testing.T) {
	app := openRunFormForTest(t, newRunFormApp(t, &fakeClient{}))
	app = pressKeys(app, "tab"); app = pressKeys(app, "tab") // 焦点到环境变量
	for i := 0; i < 300; i++ {
		next, _ := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
		app = next.(App)
	}
	assert.Len(t, app.runForm.env.value(), 300, "长输入不应被 256 字符截断")
}
```

`pressKeys(app, "tab")` 用 `tea.KeyMsg{Type: tea.KeyTab}`；`"shift+tab"` 用 `tea.KeyMsg{Type: tea.KeyShiftTab}`（在测试文件内加小助手）。

- [x] **Step 2: 运行并确认失败**

Run: `go test ./internal/model/ -run TestRunForm -v`
Expected: FAIL（`focus`/字段/`Options` 不存在）。

- [x] **Step 3: 实现**

- `runForm` 增加 6 个 `textInputState` 字段与 `focus runField`；`close()` 重置全部与 `focus = fieldName`。
- `openRunForm` 初始化占位符（端口 `8080:80, 53:53/udp`、环境变量 `KEY=VALUE`、挂载 `/host:/container:ro`、restart 预填 `no`、网络 `默认网络`、entrypoint `/bin/sh`），给端口/环境变量/挂载/entrypoint 调 `setCharLimit(2048)`，聚焦名称。
- `handleRunFormKey`：`esc`/`enter`/`tab`/`shift+tab` 分支；其余交给 `focusedInput().update(msg)` 并清 `inlineErr`。
- `focusField`：blur 当前输入、设置 `focus`、`focus()` 新输入并返回其 `tea.Cmd`；循环取模。
- `runFormOptions`：按名称→端口→环境变量→挂载→restart→网络→entrypoint 组装；解析失败返回 `(opts, 出错字段, err)`。
- `submitRunForm`：校验失败设置 `inlineErr`、`submitting=false`、`return m, f.focusField(badField)`；成功置 `submitting=true` 并调用现有 `runCmdHost`。
- `resource_items.go` 增加 `func (t *textInputState) setCharLimit(n int) { t.input.CharLimit = n }`。
- `app_test.go`：`containerCreateCall` 增加 `Options dockerx.ContainerCreateOptions`，`ContainerCreate` 记录完整 opts（保留 Name/ImageRef 字段给既有断言）。

- [x] **Step 4: 运行并确认通过**

Run: `go test ./internal/model/ -run TestRunForm -v`
Expected: 全部 PASS（含既有 run form 用例）。

---

### Task 4: 居中弹层渲染与接线

**Files:**
- Modify: `internal/model/run_form.go`（用 `View` 替换 `renderRunFormLine`）
- Modify: `internal/model/app.go`（`View()` 分支、`listExtraLines()`）
- Modify: `internal/model/list_view.go`（删除 runForm 分支）
- Test: `internal/model/run_form_test.go`

**Interfaces:**
- Consumes: Task 3 的 `runForm` 字段与 `focus`。
- Produces: `func (f runForm) View(width, height int, theme ui.Theme) string`；`App.View()` 中出现「运行镜像」弹层。

- [x] **Step 1: 写失败测试**

```go
func TestRunFormRendersAsModalOverlay(t *testing.T) {
	app := openRunFormForTest(t, newRunFormApp(t, &fakeClient{}))
	view := app.View()
	assert.Contains(t, view, "运行镜像")
	for _, label := range []string{"名称", "端口", "环境变量", "挂载", "restart", "网络", "entrypoint"} {
		assert.Contains(t, view, label)
	}
	assert.Contains(t, view, "Tab/Shift+Tab")
}

func TestRunFormDoesNotShrinkTable(t *testing.T) {
	base := newPhase2App(t, &fakeClient{containers: sampleContainers(), images: sampleImages()})
	base.resource = resImages
	before := base.listExtraLines()
	app := openRunFormForTest(t, base)
	assert.Equal(t, before, app.listExtraLines(), "弹层不应占用列表行数")
}
```

- [x] **Step 2: 运行并确认失败**

Run: `go test ./internal/model/ -run 'TestRunFormRendersAsModalOverlay|TestRunFormDoesNotShrinkTable' -v`
Expected: FAIL（仍渲染内联、`View` 无弹层）。

- [x] **Step 3: 实现**

- `runForm.View`：`theme.ConfirmBox.Render` 包内容，标题 `运行镜像 <ref>`；每字段一行「标签 + 输入」，焦点行用 `theme.SelectedRow`；错误行 `theme.StatusError`；底部 `theme.Hint` 显示 `Enter 提交   Tab/Shift+Tab 切换   Esc 取消`（提交中显示 `创建中...`）；有宽高时用 `lipgloss.Place` 居中。
- `app.View()`：在 `execOutput` 之后、`pruneModal` 之前加 `case m.runForm.open: body = m.runForm.View(m.width, m.bodyAreaHeight(), m.theme)`。
- `list_view.go`：删除 `if m.runForm.open { return m.renderRunFormLine() }` 分支。
- `app.go listExtraLines()`：删除 `runForm` 计数块。
- 删除 `renderRunFormLine`（避免 unused；lint 会报）。

- [x] **Step 4: 运行并确认通过**

Run: `go test ./internal/model/ -v`
Expected: 全部 PASS。

---

### Task 5: 文档与全量验证

**Files:**
- Modify: `README.md`
- Modify: `DOCKTUI_PLAN.md`

**Interfaces:** 无代码接口。

- [x] **Step 1: 更新 README**

- Features 里「Run a container from an image」改为支持端口/环境变量/挂载/restart/网络/entrypoint。
- 键位表 `r` 行补充表单字段说明。
- 新增小节「Run form」：字段语法表（与设计文档一致）、`Tab`/`Shift+Tab`/`Enter`/`Esc`、校验失败聚焦字段。

- [x] **Step 2: 更新计划**

- `DOCKTUI_PLAN.md` 第 20.2 节 F1 勾选 `[x]`，写实现摘要与测试名。
- 第 19 节「范围外（后续里程碑）」改为已覆盖，并追加本次变更清单（新增/修改文件）。

- [x] **Step 3: 全量验证**

```bash
gofmt -l .
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
golangci-lint run ./...
make build
```

Expected: gofmt 无输出、其余全部通过 / 0 issues、产出 `bin/dockertui`。

- [x] **Step 4: 可选手动冒烟（本机有 daemon 时）**

`./bin/dockertui` → Images tab → `r` → 端口 `18080:80`、环境变量 `DEMO=1` → 选中 `nginx:alpine` 提交 → 容器列表出现新容器且高亮 → `curl localhost:18080` 返回欢迎页。
