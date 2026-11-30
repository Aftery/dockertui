# Compose 视图实现计划

> **For agentic workers:** 按任务顺序执行；每个任务先写失败测试，再写最小实现。步骤使用 `- [ ]` 跟踪。

> **合并状态：** 已合并到 `main`（2026年11月30日）。

**Goal:** 增加一个由 `C` 打开的全屏 Compose 覆盖层，列出当前项目服务并支持 `u`/`d` 执行 `docker compose up -d` / `down`，失败时透出 CLI 输出。

**Architecture:** 新增纯逻辑包 `internal/compose` 负责文件探测、docker 参数构造与输出解析；模型层新增 `composeView` 与 `composeRunner`（`tea.ExecCommand`，tee 输出到终端和有界尾部缓冲）；执行沿用 `tea.Exec` 挂起终端，确认复用 `confirmDialog`，输出复用 `execOutput`。

**Tech Stack:** Go 1.27、Bubble Tea v1.3.10、testify、`docker compose` CLI（v2）。

**Spec:** `docs/superpowers/specs/2026-11-30-compose-view-design.md`

## Global Constraints

- 不引入新依赖。
- 所有子进程参数通过 `exec.Command` 传入，不经过 shell。
- `docker` 全局参数（`--host` / `--tls*`）必须位于 `compose` 子命令之前。
- 输出缓冲每流上限 256 KiB，只保留尾部；命中上限时标记截断。
- 现有容器 exec 行为与测试不得改变。
- 本计划不含 git 提交步骤；用户未要求提交。

## Review Focus

- `compose_file` 为相对路径时按启动目录解析；指向目录或不存在时给出明确错误，而不是启动 CLI。
- 同一服务多副本时状态聚合稳定（running 优先），不因 map 遍历顺序抖动。
- `ps --format json` 在旧版为 NDJSON、新版为数组，两种都必须能读。
- `down` 必须经确认；确认框打开时 `u/d/r/q` 不得穿透。
- TUI 挂起期间输出被 tee 到终端，返回后只读覆盖层仍能看到 stderr 与退出码。

---

### Task 1: `internal/compose` 纯逻辑

**Files:**
- Create: `internal/compose/compose.go`
- Test: `internal/compose/compose_test.go`

**Interfaces:**
- Produces: `Project{Dir, File string}`、`Detect(startDir, override string) (Project, error)`、`Host{Endpoint string; TLS bool; CACert, Cert, Key string}`、`GlobalArgs(Host) []string`、`ServicesArgs/PSArgs/UpArgs/DownArgs(Host, Project) []string`、`ServiceState{State, Image, Ports string}`、`Service{Name, State, Image, Ports string}`、`ParseServices(string) []string`、`ParsePS(string) (map[string]ServiceState, error)`、`MergeServices([]string, map[string]ServiceState) []Service`、`List(ctx, Host, Project) ([]Service, error)`。

- [x] **Step 1: 写失败测试**

在 `compose_test.go` 覆盖：

```go
func TestDetectUsesFirstExistingCandidate(t *testing.T)   // compose.yaml 优先于 compose.yml 等
func TestDetectResolvesRelativeOverride(t *testing.T)     // override="deploy/compose.yaml"
func TestDetectMissingReportsCandidates(t *testing.T)     // 错误信息含 compose.yaml 与 compose_file
func TestGlobalArgsLocalAndTLS(t *testing.T)              // 本地无 --host；TLS 四项齐全
func TestCommandArgsPlaceGlobalFlagsBeforeCompose(t *testing.T)
func TestParseServicesTrimsAndDropsBlank(t *testing.T)
func TestParsePSAcceptsArrayAndNDJSON(t *testing.T)        // 同一组服务的两种输入
func TestMergeServicesPrefersRunningAndFormatsPorts(t *testing.T) // 多容器 + 无端口
```

断言示例：

```go
assert.Equal(t, []string{"--host", "tcp://10.0.0.5:2376", "--tlsverify",
    "--tlscacert", "/ca.pem", "--tlscert", "/cert.pem", "--tlskey", "/key.pem"}, compose.GlobalArgs(h))
assert.Equal(t, "running", got[0].State)
assert.Equal(t, "8080->80/tcp, 443->443/tcp", got[0].Ports)
```

- [x] **Step 2: 运行并确认失败**

Run: `go test ./internal/compose/`
Expected: FAIL（包/符号不存在）。

- [x] **Step 3: 实现**

`Detect`：`override` 为空时按 `compose.yaml`、`compose.yml`、`docker-compose.yaml`、`docker-compose.yml` 顺序；否则相对 `startDir` 取绝对路径，必须存在且为普通文件。`startDir` 为空时用 `os.Getwd()`。

`ParsePS`：先 `json.Unmarshal` 到 `[]psEntry`，失败则用 `json.Decoder` 逐行解码；结构体字段：

```go
type psEntry struct {
    Service string `json:"Service"`
    State   string `json:"State"`
    Image   string `json:"Image"`
    Publishers []struct {
        TargetPort    int    `json:"TargetPort"`
        PublishedPort int    `json:"PublishedPort"`
        Protocol      string `json:"Protocol"`
    } `json:"Publishers"`
}
```

`MergeServices`：按 names 顺序；状态优先级 `running > restarting > paused > created > exited > dead`（未知状态排在最后），镜像/端口取第一个非空。端口：发布端口 >0 用 `published->target/proto`，否则 `target/proto`。

`List`：依次执行 `ServicesArgs`（10s 超时）和 `PSArgs`（15s 超时），使用 `exec.CommandContext`，stderr 非空时并入错误；`config --services` 失败直接返回错误；`ps` 失败返回服务名 + 空状态（未创建）而非整体失败。

- [x] **Step 4: 验证通过**

Run: `go test ./internal/compose/`
Expected: PASS。

---

### Task 2: 配置与键位

**Files:**
- Modify: `internal/config/config.go`（`Config` 增加 `ComposeFile string \`yaml:"compose_file"\``）
- Modify: `internal/ui/keys.go`（`Compose key.Binding`，默认 `"C"`，覆盖键 `compose`）
- Test: `internal/config/config_test.go`、`internal/ui/keys_phase5_test.go`

**Interfaces:**
- Produces: `config.Config.ComposeFile`、`ui.KeyMap.Compose`。

- [x] **Step 1: 写失败测试**

```go
// config_test.go
func TestLoadComposeFile(t *testing.T) // yaml 含 compose_file: /tmp/app/compose.yaml，Load 后值一致

// keys_phase5_test.go
func TestKeyMapPhase5ComposeBindingAndOverride(t *testing.T) {
    km := ui.DefaultKeyMap(nil)
    assert.Contains(t, km.Compose.Keys(), "C")
    for _, other := range []key.Binding{km.Remove, km.Restart, km.Prune, km.Create /* 其余既有绑定 */} {
        assert.Empty(t, intersection(km.Compose.Keys(), other.Keys()))
    }
    assert.Equal(t, []string{"ctrl+p"}, ui.DefaultKeyMap(map[string]string{"compose": "ctrl+p"}).Compose.Keys())
}
```

- [x] **Step 2: 确认失败**

Run: `go test ./internal/config/ ./internal/ui/`
Expected: FAIL（字段/绑定不存在）。

- [x] **Step 3: 实现**

配置只加字段，不做默认值或校验（文件在打开视图时才探测）。键位在 `DefaultKeyMap` 初始化，并在覆盖区加 `applyOverride(&km.Compose, overrides["compose"])`。

- [x] **Step 4: 验证**

Run: `go test ./internal/config/ ./internal/ui/`
Expected: PASS。

---

### Task 3: `composeRunner` 输出捕获

**Files:**
- Create: `internal/model/compose_runner.go`
- Test: `internal/model/compose_runner_test.go`（`//go:build !windows`）

**Interfaces:**
- Produces: `type composeRunner struct { args, env []string; stdout, stderr *tailBuffer; outW, errW io.Writer; code int }`、`func (r *composeRunner) Run() error`、`SetStdin/SetStdout/SetStderr`、`type tailBuffer struct{ limit int; data []byte; truncated bool }`、`func (t *tailBuffer) Write(p []byte) (int, error) { ... }`、`func (t *tailBuffer) String() string`、`Truncated() bool`。

- [x] **Step 1: 写失败测试**

```go
func TestComposeRunnerTeesOutputAndReportsExitCode(t *testing.T) {
    r := newComposeRunner([]string{"sh", "-c", "printf out; printf err >&2; exit 7"}, nil)
    var termOut, termErr bytes.Buffer
    r.SetStdout(&termOut); r.SetStderr(&termErr); r.SetStdin(strings.NewReader(""))
    err := r.Run()
    require.Error(t, err)
    assert.Equal(t, 7, r.exitCode())
    assert.Equal(t, "out", termOut.String())
    assert.Contains(t, r.stdout.String(), "out")
    assert.Contains(t, r.stderr.String(), "err")
}

func TestTailBufferKeepsTailAndMarksTruncated(t *testing.T) {
    tb := &tailBuffer{limit: 4}
    tb.Write([]byte("abcdef"))
    assert.Equal(t, "cdef", tb.String())
    assert.True(t, tb.Truncated())
}
```

- [x] **Step 2: 确认失败**

Run: `go test ./internal/model/ -run ComposeRunner`
Expected: FAIL（符号不存在）。

- [x] **Step 3: 实现**

`Run`：`exec.Command(args[0], args[1:]...)`，`Stdin` 为注入 reader（nil 用 `os.Stdin`），stdout/stderr 用 `io.MultiWriter(terminal writer, tailBuffer)`；`ExitError` 时记录 `ExitCode()` 并原样返回。`SetStdout(w)` 为 nil 时忽略。

- [x] **Step 4: 验证**

Run: `go test ./internal/model/ -run 'ComposeRunner|TailBuffer'`
Expected: PASS。

---

### Task 4: Compose 覆盖层与模型接线

**Files:**
- Create: `internal/model/compose.go`
- Modify: `internal/model/app.go`（`compose composeView`、`composeList composeLister`、`composeExec` 注入点；`extract` 路由与 `View`）
- Modify: `internal/model/confirm.go`（`confirmComposeDown`、`openComposeDown`、`confirmActionCmd`）
- Modify: `internal/model/exec_output.go`（`heading` 字段；`View` 优先使用）
- Modify: `internal/model/mouse.go`（`modalOpen()` 含 `compose.open`）
- Modify: `internal/model/list_view.go`（提示加入 `C:Compose`）
- Modify: `internal/model/help.go`
- Test: `internal/model/compose_test.go`

**Interfaces:**
- Consumes: Task 1 全部符号、Task 3 的 `composeRunner`、`confirmDialog`、`execOutput`。
- Produces: `composeView`；`App.compose`；消息 `composeListMsg{hostGen, gen uint64; project compose.Project; services []compose.Service; err error}`、`composeDoneMsg{gen uint64; action string; project compose.Project; stdout, stderr string; exitCode int; truncated bool; err error}`。

- [x] **Step 1: 写失败测试**

```go
func TestComposeOpenMissingFileShowsCandidates(t *testing.T)   // cfg.ComposeFile 指向空目录，按 C，compose.open 且 err 含 compose.yaml
func TestComposeOpenLoadsServicesAndIsolatesKeys(t *testing.T) // stub lister；按 C 后按 d/s/n/q 不触发删除/启动/创建/退出
func TestComposeUpDispatchesWithoutConfirm(t *testing.T)       // u 调用注入的 exec 并返回 composeDoneMsg
func TestComposeDownRequiresConfirm(t *testing.T)              // d 打开 confirm；n 取消不调用 exec；y 才调用
func TestComposeFailureOpensOutputOverlay(t *testing.T)        // exitCode=2 + stderr → execOutput.open 且 heading 为 Compose
func TestComposeSuccessRefreshesAndToasts(t *testing.T)        // lister 再次被调用，toast 成功
func TestComposeStaleListIsDropped(t *testing.T)               // gen 不匹配的消息被忽略
func TestComposeMouseDoesNotLeak(t *testing.T)                 // modalOpen() true
```

测试通过 `m.composeList = func(...)` 与 `m.composeExec = func(...) tea.Cmd` 注入，不启动真实 docker。

- [x] **Step 2: 确认失败**

Run: `go test ./internal/model/ -run Compose`
Expected: FAIL。

- [x] **Step 3: 实现**

- `openComposeView`：`compose.Detect(startDir(), cfg.ComposeFile)`；startDir 用 `os.Getwd()`（测试可注入 App 字段 `composeStartDir func() (string, error)`）。失败设置 `err`；成功 `loading=true` 并返回 `composeListCmd`。
- `composeListCmd`：`m.composeList(ctx, host, project)`；结果 `composeListMsg` 带 `hostGen/composeGen`。
- `handleComposeKey`：`u` → `composeActionCmd("up")`；`d` → `confirm.openComposeDown(project)`；`r` → 刷新；`Esc/q` → 关闭；`j/k/g/G/PgUp/PgDn` → 移动。
- `composeActionCmd`：通过 `tea.Exec(runner, callback)`；callback 返回 `composeDoneMsg`，携带 runner 的 stdout/stderr/exitCode/truncated 与 action。
- `composeDoneMsg` 处理：先刷新列表；`err != nil` → toast 错误 + `execOutput.openCompose(...)`（`heading` = "Compose 命令输出"）；成功 → toast 成功。
- `confirmActionCmd` 增加 `confirmComposeDown` → `composeActionCmd("down")`。确认框消息含项目目录，warn 注明「卷默认保留」。
- `View()`：在 `hostPicker` 之后、`viewLoading` 之前插入 `case m.compose.open: body = m.compose.View(...)`；`handleKey` 在 `help` 之后、`SwitchHost` 之前分流。
- `execOutput.View`：`heading` 非空则用它，否则保持 `容器 <title> 命令输出`。
- 渲染：标题 + 项目路径；表格列 `状态/服务/镜像/端口`；空列表提示；错误红字；底部键位提示。

- [x] **Step 4: 验证**

Run: `go test ./internal/model/`
Expected: PASS，且既有 exec/prune/create 测试不回归。

---

### Task 5: 文档与全量验证

**Files:**
- Modify: `README.md`（Features、键位表加 `C`、配置示例加 `compose_file`、新增 Compose 章节）
- Modify: `DOCKTUI_PLAN.md`（4B 验收勾选 Compose；第 18 节补 Compose 变更清单；剩余开放问题移除 Compose）
- Modify: `DOCKTUI_PLAN.md` 第 16 节视情况（Compose 不在总验收项）

- [x] **Step 1: 更新文档**

说明：`C` 打开、`u`/`d` 行为、确认、host 透传、无 compose 文件的提示、`compose_file` 示例。

- [x] **Step 2: 全量验证**

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...
CGO_ENABLED=0 go build ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /dev/null .
```

Expected: 全部通过 / 无输出。

- [x] **Step 3: 手动冒烟（有 daemon 时）**

在含 `compose.yaml` 的目录启动，按 `C` 查看服务，`u` 启动，`d` 确认 down；无 daemon 时至少验证「未找到 compose 文件」与「CLI 连接失败」提示不 panic。

> 已执行（2026年11月30日，Docker 20.10.21 + Compose v2.13.0）：PTY 驱动 dockertui，`C` 显示两个服务为「未启动」，`u` 后显示 `running` 并出现「compose up 完成」，`d` 弹出确认框，`y` 后出现「compose down 完成」，容器与网络均已移除。冒烟发现并修复了 up/down 缺少 `docker` 可执行名的集成缺陷（commit `0f1dbb7`），并补了回归测试。

## Self-Review

- 规格覆盖：入口（C）、来源（启动目录 + compose_file）、列表、up/down、确认、输出捕获、host 透传、错误提示均有任务。
- 类型一致性：`compose.Host`/`Service`/`ServiceState` 在各任务中签名一致；模型消息字段统一使用 `hostGen`/`gen`。
- 未覆盖项：Compose v1、单服务操作、实时轮询为明确非目标。
