# Compose 视图 · 设计文档

日期：2026年11月30日
状态：已实现（2026年11月30日合并到 `main`）
关联计划：`DOCKTUI_PLAN.md` 第 12 节 Phase 4B 子项 5（Compose 视图）

## 意图

补齐 Phase 4B 唯一剩余的可选子项：在 TUI 里查看当前 Compose 项目的服务与状态，并用 `u` / `d` 触发 `docker compose up -d` / `down`。Docker SDK 没有 Compose API，因此走 `docker compose` CLI。

## 已确认决策

- **入口形态**：独立全屏覆盖层，列表页按 `C` 打开；`Esc` 返回。不新增第 5 个资源标签页。
- **项目来源**：默认在 dockertui 启动时的当前目录探测 `compose.yaml` / `compose.yml` / `docker-compose.yaml` / `docker-compose.yml`；新增可选配置 `compose_file` 覆盖。
- **执行方式**：`tea.Exec` + 自定义 `ExecCommand`（不是 `tea.ExecProcess`）。原因：`tea.ExecProcess` 只接受 `*exec.Cmd`，其 `SetStdout` 会覆盖自定义 writer，无法在把输出交给终端的同时捕获。自定义 runner 用 `io.MultiWriter(terminal, tailBuffer)` 实现「挂起执行 + 捕获输出」，与 4B exec 的结论一致。

## 目标 / 非目标

**目标**

1. 打开覆盖层时显示项目路径、服务名、状态、镜像、端口。
2. `u` 执行 `up -d`，`d` 经确认后执行 `down`；两者都挂起 TUI、把 CLI 输出交给终端，同时保留尾部输出。
3. 命令失败时恢复 TUI 后弹出只读输出覆盖层，展示 stdout / stderr / 退出码；成功时 toast 并刷新服务列表。
4. 命令作用于当前选中的 Docker host（`--host` 与 TLS 全局参数），不会误操作默认本地 daemon。
5. 无 compose 文件、无 docker CLI、无 compose 插件时给出可操作的错误提示，不 panic。

**非目标**

- 不实现单服务 up/down、logs、restart、scale、`--profile`。
- 不解析 compose YAML 本身（交给 `docker compose config`）。
- 不支持 Compose v1 独立二进制 `docker-compose` 回退。
- 不做 Compose 服务的实时轮询；进入/刷新时读取一次。

## 备选方案

| 方案 | 取舍 | 结论 |
|---|---|---|
| A. `docker compose` CLI + `tea.Exec` 自定义 runner | 与计划一致；语义完整；需要处理输出 tee 与 host 透传 | **采用** |
| B. 后台 goroutine 执行 + TUI 内流式进度 | 不挂起终端，视觉统一；但 compose 的交互式输出/进度条在管道下体验差，且偏离计划 | 不采用 |
| C. 自行解析 compose YAML 再调 SDK | 无需 CLI；但 compose 的插值、profiles、依赖顺序无法可靠复刻 | 不采用 |

## 架构

### 新包 `internal/compose`

纯逻辑，可单测：

```go
type Project struct {
    Dir  string // compose 文件所在目录的绝对路径
    File string // compose 文件绝对路径
}

func Detect(startDir, override string) (Project, error)

type Host struct {
    Endpoint string // 空表示沿用 docker CLI 默认解析
    TLS      bool
    CACert   string
    Cert     string
    Key      string
}

func GlobalArgs(h Host) []string                 // --host / --tls*，位于 compose 之前
func ServicesArgs(h Host, p Project) []string    // docker <global> compose -f <file> config --services
func PSArgs(h Host, p Project) []string          // docker <global> compose -f <file> ps --all --format json
func UpArgs(h Host, p Project) []string          // docker <global> compose -f <file> up -d
func DownArgs(h Host, p Project) []string        // docker <global> compose -f <file> down

type ServiceState struct {
    State string
    Image string
    Ports string
}

type Service struct {
    Name  string
    State string // 空 = 尚未创建容器
    Image string
    Ports string
}

func ParseServices(stdout string) []string
func ParsePS(stdout string) (map[string]ServiceState, error)
func MergeServices(names []string, states map[string]ServiceState) []Service
```

- 探测顺序固定，返回第一个存在的普通文件；`override` 相对路径按 `startDir` 解析。
- `ps --format json` 在不同 compose 版本下可能是 JSON 数组或 NDJSON：先按数组解析，失败再逐行解码。
- 同一服务有多个容器时，状态优先级 running > restarting > paused > created > exited > dead；镜像/端口取第一个有值的。
- 端口从 `Publishers` 生成 `宿主端口->容器端口/协议`，无发布端口时显示容器端口。

### 模型层 `internal/model/compose.go`

```go
type composeView struct {
    open    bool
    loading bool
    project compose.Project
    services []compose.Service
    cursor  int
    err     string
    gen     uint64
    hostGen uint64
}
```

- 打开：同步 `compose.Detect`；失败直接展示错误。成功后异步执行 `config --services` 与 `ps --all --format json`，结果带 `hostGen/composeGen`，过期结果丢弃。
- 键位（覆盖层内独占）：`u` up、`d` down（确认）、`r` 刷新、`j/k/g/G/PgUp/PgDn` 移动、`Esc/q` 关闭。
- `d` 复用 `confirmDialog`，新增 `confirmComposeDown`；确认后执行 down。`u` 不二次确认。
- 执行：`composeRunner` 实现 `tea.ExecCommand`：
  - `SetStdin/SetStdout/SetStderr` 保存终端注入的流；
  - `Run()` 设置 `cmd.Stdout = io.MultiWriter(out, tail)`、stderr 同理；返回 `exec.ExitError` 供回调取退出码；
  - `tail` 是每流上限 256 KiB 的尾部缓冲，命中上限标记截断。
- 完成后：成功 → toast + 刷新列表；失败 → toast 错误 + 打开 `execOutput` 覆盖层（新增 `heading` 字段，Compose 显示「Compose 命令输出」，容器 exec 行为不变）。
- 鼠标：`compose.open` 纳入 `modalOpen()`，事件不穿透。

### Host 透传

`Host` 由当前 `m.host` 构造：

- `HostConfig.URL` 非空 → `--host <url>`；
- `TLS` → `--tlsverify --tlscacert ... --tlscert ... --tlskey ...`；
- URL 为空 → 不传 `--host`，交给 docker CLI 的默认解析（与 dockerx 的本地探测一致）。

已验证 `docker --host tcp://127.0.0.1:1 compose ps` 确实按该 host 连接（错误信息指向 `127.0.0.1:1`），说明全局参数能透传给 compose 插件。

### 配置 / 键位

- `Config.ComposeFile string`（yaml `compose_file`），默认空。
- `ui.KeyMap.Compose`，默认 `C`，可用 `keybindings.compose` 覆盖。
- 帮助页、状态栏提示、README 同步。

## UI 草图

```
Compose  /home/me/app  (compose.yaml)
服务 (3)                                    项目: /home/me/app
  ● web        running     nginx:alpine     8080->80/tcp
  ● worker     running     myapp:1.2
  - db         未启动      postgres:16
j/k:移动  u:up  d:down  r:刷新  Esc:返回
```

## 错误处理

| 场景 | 行为 |
|---|---|
| 启动目录无 compose 文件 | 覆盖层显示四个候选文件名 + 「配置 `compose_file` 指定路径」提示 |
| `docker` 不存在 | 显示「未找到 docker CLI，请先安装 Docker」 |
| compose 插件缺失 | 原样透出 CLI stderr（`docker: 'compose' is not a docker command`） |
| `config --services` 失败 | 覆盖层显示错误，可按 `r` 重试 |
| `ps` 失败 | 非致命：仍显示服务名，状态按「未启动」展示，可按 `r` 重试 |
| `up` / `down` 失败 | 恢复 TUI → toast + 输出覆盖层（stdout/stderr/退出码） |
| 执行期间主机切换 | 不可能（TUI 已挂起）；列表异步结果按 generation 丢弃 |
| 输出超长 | 每流保留尾部 256 KiB，覆盖层标注「输出已截断」 |

## 测试策略

- `internal/compose`：探测顺序、相对 override、缺失文件的错误、host 参数（本地/远程 TLS）、服务解析、ps 数组/NDJSON 两种格式、多容器状态优先级、端口格式化。
- `internal/model`：打开成功/失败、键位独占（`u/d/r` 不触发全局删除/重启）、up 成功刷新与 toast、down 取消不执行、down 确认执行、失败打开输出覆盖层、过期 generation 丢弃、鼠标不穿透。
- runner：unix 下用 `sh -c` 验证 stdout/stderr 同时到达终端 writer 与尾部缓冲、退出码与截断。
- `internal/ui`：`C` 绑定与既有绑定无冲突、可覆盖。
- 不新增真机集成测试（会创建/删除容器）；本地无 daemon 时全部单测可跑。

## 风险

| 风险 | 缓解 |
|---|---|
| compose 版本差异导致 `ps --format json` 结构不同 | 数组/NDJSON 双解析；字段缺失按零值处理 |
| 远程 TLS 参数不被 compose 插件识别 | 使用 docker 全局参数（已验证 `--host` 透传）；失败时透出 CLI 原文，便于定位 |
| 输出捕获拖慢交互 | 只做内存 tee，尾部有界；不解析流，不阻塞终端 |
| `down` 误删 | 强制确认，明确「卷默认保留」；作用于当前 host |
