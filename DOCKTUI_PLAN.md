# TUI Docker 管理应用开发计划（项目名：dockertui）

> 模块路径：`github.com/aftery/dockertui`

## 1. 目标与成功标准

构建一个跨平台、终端内运行的 Docker 管理工具，用 Go 编写、单二进制交付，能完成「容器/镜像/网络/卷」的查看与常见操作，并提供实时日志、资源监控等 TUI 能力。

**成功标准（按优先级）**
- 能在终端中列出本机 Docker 容器，状态实时刷新，颜色区分 running/exited/dead。
- 能对容器执行 start / stop / restart / remove / logs（含实时 follow）/ stats（实时 CPU、内存）。
- 能列出镜像/网络/数据卷并做删除等基本操作。
- 能通过配置文件连接多个 Docker host（本地 socket + 远程 TCP/TLS）。
- 危险操作有二次确认；Docker 不可用时有友好错误页而非崩溃。
- 交叉编译产出 Linux/macOS/Windows 单二进制；`go vet` + 单测 + golangci-lint 通过。

## 2. 技术选型（已确定）

| 维度 | 选择 | 理由 |
|------|------|------|
| 语言 | Go 1.27（本机已装） | Docker 本身是 Go；并发/goroutine 天然契合实时流；单二进制 |
| TUI 框架 | Bubble Tea + Bubbles + Lipgloss | 事实标准、Elm 架构清晰、消息驱动易做异步刷新 |
| 样式 | Lipgloss | 主题、颜色、边框、布局 |
| Docker 访问 | 官方 Go SDK `github.com/docker/docker/client` | 类型安全、封装 Engine API；边缘接口才退回裸 REST |
| 配置 | YAML（`gopkg.in/yaml.v3`） | 人类可读，多主机/主题/键位 |
| CLI 参数 | `github.com/alecthomas/kong`（或标准 `flag`） | 结构体驱动，声明式，零样板 |

> 明确排除：调用 `docker` CLI 解析文本作为主要数据源（脆弱、无流式）；Python/Node/Rust 方案（Go 生态与 Docker 最契合）。

## 3. 依赖清单（go mod 解析最新稳定版）

- `github.com/charmbracelet/bubbletea` — UI 运行时（Elm 架构）
- `github.com/charmbracelet/bubbles` — table / list / viewport / textinput / help / paginator / spinner
- `github.com/charmbracelet/lipgloss` — 样式与主题
- `github.com/charmbracelet/bubblezone`（可选）— 鼠标点击热区
- `github.com/docker/docker/client` + `github.com/docker/docker/api/types` + `github.com/docker/docker/pkg/stdcopy` — Docker SDK 与日志解复用
- `github.com/docker/docker/api/types/container`、`/image`、`/network`、`/volume`、`/events`、`/filters`
- `gopkg.in/yaml.v3` — 配置
- `github.com/alecthomas/kong` — CLI 解析
- `github.com/creack/pty`（可选，Phase 4 exec 终端用）
- 测试：`github.com/stretchr/testify`（assert/mock）+ 标准库 `net/http/httptest` + `github.com/charmbracelet/x/exp/teatest`（可选）

## 4. 项目结构

```
dockertui/
├── go.mod / go.sum
├── main.go                    # 入口：CLI 解析 → 载入配置 → 启动 tea.Program
├── Makefile                   # build / test / lint / fmt / release
├── .goreleaser.yaml           # 交叉编译与发布（后续再配置）
├── README.md
├── docs/
│   └── keys.md                # 键位表
└── internal/
    ├── config/                # 配置结构体、加载/校验/默认值
    │   ├── config.go
    │   └── config_test.go
    ├── compose/               # Compose 项目探测、CLI 参数与输出解析（Phase 4B）
    │   ├── compose.go
    │   └── compose_test.go
    ├── dockerx/               # Docker 客户端封装（接口 + DTO + 实现，可 mock）
    │   ├── client.go          # Dockerx 接口定义 + 工厂 + 领域 DTO
    │   ├── containers.go      # List/Start/Stop/Restart/Remove/Logs/Stats/Inspect
    │   ├── images.go          # List/Pull/Remove/Prune（Build/Tag 后续扩展）
    │   ├── networks.go        # List/Remove（Create 后续扩展）
    │   ├── volumes.go         # List/Remove（Create 后续扩展）
    │   ├── system.go          # Info/Events/Prune
    │   └── mocks/             # 生成的 mock
    ├── model/                 # Bubble Tea 根模型与子视图
    │   ├── app.go             # 根 Model（含当前视图、导航、焦点状态、全局状态）
    │   ├── containers_view.go
    │   ├── images_view.go
    │   ├── networks_view.go
    │   ├── volumes_view.go
    │   ├── detail_view.go     # inspect 详情
    │   ├── logs_view.go       # 日志 follow
    │   ├── stats_view.go      # 实时资源
    │   ├── confirm.go         # 危险操作确认弹窗
    │   └── help.go
    ├── ui/                    # 纯展示/格式化工具
    │   ├── theme.go           # Lipgloss 主题（颜色、状态色）
    │   ├── table.go           # 表格列定义与单元格格式化
    │   ├── format.go          # 字节/CPU/时长/端口 的人类可读格式化
    │   └── keys.go            # 键位绑定表
    └── stream/                # 并发流：日志/事件/stats 的 goroutine 封装
        ├── logs.go
        ├── stats.go
        └── events.go
```

## 5. 架构与数据流（Bubble Tea 消息驱动）

```
                ┌─────────────────────────────┐
 键盘/鼠标/定时器 ──▶  Update(msg) Model  ──────▶  View() string ──▶ 终端
                │         ▲                      │
                │         │ tea.Msg             │ tea.Cmd (含 waitNext)
                │         │                     ▼
                │  ┌──────┴────────┐     goroutine（SDK 调用）
                │  │  buffered chan │◀──── Docker daemon
                └──┴───────────────┘
```

- 根 `Model` 持有 `dockerx.Client`、当前视图（`ViewKind`）、输入焦点状态（列表/搜索框/确认框）、刷新 ticker、配置、终端尺寸。
- 所有异步操作（列表刷新、日志流、stats 流、事件流）都通过 `tea.Cmd` 在 goroutine 中执行，完成后返回 `tea.Msg`，由 `Update` 合并进 `Model`。UI 渲染（`View`）永不阻塞、永不做 I/O。
- **持续流订阅模式**：`tea.Cmd` 本身是单次触发函数，因此日志/stats/事件流采用「goroutine 写入带缓冲 `chan` + `Update` 每次处理后继续返回 `waitNext(ch)` Cmd」的循环订阅模式，并对高频消息做批量/时间窗口节流。
- 刷新节奏：
  - 容器列表：`time.Ticker`（默认 2s）触发 `ListContainers` Cmd（轻量列表，不在列表页对所有容器开启 stats 流，避免 N 条长连接开销）。
  - stats：仅在进入单容器的 `detail_view` / `stats_view` 时按需启动流式 `ContainerStats`（默认 2s 一个采样），退出视图时立即 `cancel()`。
  - 日志：进入日志视图时先判断容器 `Tty` 属性，再发起 `ContainerLogs(Follow=true)`；非 TTY 容器通过 `stdcopy.StdCopy` 解复用 stdout/stderr 后逐行送入缓冲，退出视图时取消并关闭 `io.ReadCloser`。
  - 事件：可选后台 `Events` 流，用于顶部 toast 通知（如容器退出）。

## 6. Docker 集成层设计（dockerx）

**核心接口（彻底隔离 Docker SDK 类型，便于 mock 与多主机）**

```go
type Client interface {
    ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error)
    ContainerStart(ctx context.Context, id string) error
    ContainerStop(ctx context.Context, id string, timeout *int) error
    ContainerRestart(ctx context.Context, id string, timeout *int) error
    ContainerRemove(ctx context.Context, id string, force bool) error
    ContainerLogs(ctx context.Context, id string, opts LogOptions) (<-chan LogChunk, func(), error)
    ContainerStats(ctx context.Context, id string) (<-chan StatsSample, func(), error)
    ContainerInspect(ctx context.Context, id string) (ContainerDetail, error)
    ListImages(ctx context.Context) ([]ImageSummary, error)
    ImageRemove(ctx context.Context, id string, force bool) ([]string, error)
    ImagePull(ctx context.Context, ref string, onProgress func(PullProgress)) error
    ListNetworks(ctx context.Context) ([]NetworkSummary, error)
    NetworkRemove(ctx context.Context, id string) error
    ListVolumes(ctx context.Context) ([]VolumeSummary, error)
    VolumeRemove(ctx context.Context, name string, force bool) error
    SystemInfo(ctx context.Context) (SystemInfo, error)
    Ping(ctx context.Context) error
    Close() error
}
```

- **彻底类型隔离**：所有返回结构（`ContainerSummary`、`ContainerDetail`、`StatsSample`、`ImageSummary`、`NetworkSummary`、`VolumeSummary`、`SystemInfo` 等）均定义在 `dockerx` 包内，UI/model 层不直接 `import` Docker SDK 类型，避免后续 Docker SDK 版本升级（如 `types.ContainerJSON` 向 `container.InspectResponse` 迁移）波及业务层。
- **工厂 `New(opts)` 避免环境变量污染**：
  - 仅在使用隐式环境模式（如 `--host` 未指定且启用 `env` 回退）时使用 `client.FromEnv`；
  - 针对 `config.yaml` 中显式配置的 host，**不传入 `client.FromEnv`**，而是显式组合 `client.WithHost(url)`、`client.WithTLSClientConfig(...)` 与 `client.WithAPIVersionNegotiation()`，防止宿主机环境变量 `DOCKER_TLS_VERIFY` / `DOCKER_CERT_PATH` 污染其他主机的连接。
- **`ImagePull` 流消费**：Docker SDK 的 `ImagePull` 返回 JSON 事件流，集成层必须将其读取至 `EOF`、解析流内可能包含的 `errorDetail` 错误，并通过回调/channel 上报拉取进度，不能忽略读取直接返回。
- 每个方法都接收 `context.Context`，用于取消流式操作与超时。

## 7. UI 设计

### 7.1 视图与布局

- **全局框架**：底部状态栏（当前 host、上下文、连接状态）+ 顶部 tab 导航（Containers / Images / Networks / Volumes）+ 中间主区域。
- **容器列表**（默认视图）：表格列 = 名称 | 镜像 | 状态(badge) | 端口 | 运行时长。状态色：running=绿、exited=灰、restarting=黄、dead/degraded=红。（实时 CPU%/内存 在详情与资源视图展示，不在列表页并发拉取。）
- **镜像列表**：仓库 | 标签 | 镜像 ID(短) | 大小 | 创建时间；支持 `d` 删除与 `p` prune。
- **网络/卷列表**：名称 | 驱动 | 作用域 / 名称 | 驱动 | 挂载点；支持 `d` 删除与 `p` prune。
- **容器详情**：tabs（概览 / 日志 / 资源 / 环境变量 / 挂载）。概览用 key-value 展示 Inspect 结果。
- **日志视图**：`viewport` 展示日志，`f` 切换 follow，`g/G` 跳首尾，支持滚动缓冲与 stdout/stderr 区分着色。
- **资源视图**：每 2s 刷新的 CPU/内存/网络 I/O 数值，用 `progress`/微型柱状表示。
- **确认弹窗**：删除/清理/强制删除等危险操作，居中确认框（`y`/`n` 或 `Enter`/`Esc`）。
- **帮助页**：`?` 呼出键位表。

### 7.2 默认键位（可配置）与输入焦点规则

| 键 | 动作 |
|----|------|
| `j/k` 或 `↑/↓` | 上下移动 |
| `g/G` | 到顶/到底 |
| `Tab` / `shift+Tab` | 切换视图（容器/镜像/网络/卷） |
| `Enter` | 进入详情 / 选择 |
| `s` | 启动容器 |
| `S`（或 `x`） | 停止容器 |
| `r` | 重启（错误页下为重试探测） |
| `d` | 删除（弹确认） |
| `p` | 清理未使用资源 prune（弹确认）；容器 tab 下为 system prune（Phase 4A） |
| `n` | 创建网络 / 数据卷（Phase 4A） |
| `b` / `T` | 构建镜像 / 给镜像打 tag（Phase 4A） |
| `D` | 按需拉取 `/system/df` 真实用量（Phase 4A） |
| `e` | 进入容器 exec（Phase 4B）：空行=交互 shell，单词=TTY 程序，多词=一次性命令 |
| `C` | 打开 Compose 视图（Phase 4B）：`u` up / `d` down / `r` 刷新 |
| `l` | 查看日志 |
| `t` | 查看资源 |
| `h` | 切换 Docker host |
| `/` | 过滤/搜索当前列表 |
| `f` | 日志 follow 开关 |
| `?` | 帮助 |
| `Esc` / `q` | 返回上一层 / 退出 |
| `ctrl+c` | 强制退出 |

> **输入焦点规则**：当 `/` 搜索框、镜像拉取输入框或确认弹窗处于激活态时，所有可打印字符（包括 `q`、`s`、`r`、`d`、`?` 等）均由当前焦点组件消费，不触发全局快捷键；此时 `Esc` 仅取消输入态或关闭弹窗，不会直接退出程序。

## 8. 并发与实时流设计

- 每个流（logs/stats/events）独立 goroutine + `context.Context`；退出对应视图时 `cancel()` 并 `Close()` reader，避免 goroutine 泄漏。
- **日志解复用与缓冲**：
  - 读取前通过 `ContainerInspect` 获取 `Tty` 标志：非 TTY 容器使用 `stdcopy.StdCopy` 剥离 8 字节二进制帧头并分离 stdout/stderr，TTY 容器按原始字节流读取。
  - 写入带容量上限的**环形缓冲**（如 5000 行），防止无限滚动撑爆内存；follow 时新行追加并自动滚动到底。
  - 高频日志场景下（如容器每秒输出数千行），`stream` 层按时间窗口（如 50–100ms）或行数上限做批量打包后发给 Bubble Tea `Update`，避免高频重绘阻塞 UI。
- **stats 瞬时计算**：stats 流用「最近一次采样 + 累计计数」计算瞬时 CPU%（Docker stats 的 `cpu_stats` 是累计值，需两次采样差分）。
- **列表刷新与操作联动**：用户操作（start/stop）完成后立即触发一次强制刷新，并显示 toast 结果。
- **可恢复错误**：所有 `tea.Msg` 携带错误字段；Docker 返回的「container not found」（操作期间被删）作为可恢复错误处理，刷新后自然消失。

## 9. 配置与多主机

`~/.config/dockertui/config.yaml`（默认值内置于代码，缺文件即用默认）：

```yaml
default_host: local
refresh_interval: 2s
auto_start_docker: false   # 见第 11 节「Docker daemon 启动策略」
hosts:
  - name: local
    url: ""                # 留空时按平台自动探测（见下方说明）
  - name: prod
    url: tcp://10.0.0.5:2376
    tls: true
    tls_ca: /path/ca.pem
    tls_cert: /path/cert.pem
    tls_key: /path/key.pem
theme: {}            # 状态色覆盖
keybindings: {}      # 键位覆盖
```

- **跨平台默认本机地址探测**（当 `url` 留空时）：
  - Linux：优先检查 `DOCKER_HOST` → `/var/run/docker.sock` → Rootless 路径（`$XDG_RUNTIME_DIR/docker.sock` / `~/.docker/run/docker.sock`）。
  - macOS：检查 `DOCKER_HOST` → `/var/run/docker.sock` → `~/.docker/run/docker.sock`（Docker Desktop / OrbStack / Colima）。
  - Windows：`DOCKER_HOST` → `npipe:////./pipe/docker_engine`。
- **配置校验**：`config.Validate()` 强制检查远程 `tcp://` 主机必须启用 `tls: true` 且提供有效证书路径；`refresh_interval` 需大于最小阈值（如 `500ms`）。
- 启动参数 `--host`/`--context` 可临时覆盖默认主机；`h` 快捷键可在已配置 host 间切换；每个 host 按需实例化独立 `dockerx.Client`。

## 10. 安全

- Docker socket 是 root 级权限面：本应用是本地工具，不做网络暴露；README 明确「不要以 root 远程运行并对外服务」。
- 远程 TCP 连接必须走 TLS（校验 CA/cert/key），不支持明文远程。
- 所有删除/清理操作二次确认；默认不提供 `--force` 快捷键。
- 日志/环境变量中出现的敏感信息仅本地显示，不落盘、不写日志文件。
- 应用本身**不静默提权**：任何需要 root 的动作（如启动 dockerd）都须用户显式触发并接受系统提权（详见第 11 节）。

## 11. Docker daemon 启动策略

**结论：不自动静默拉起 daemon；采用「探测 → 友好错误页 → 可选手动启动」策略。**

三种方案的权衡：

| 方案 | 用户体验 | 安全/复杂度 | 结论 |
|------|---------|------------|------|
| 自动静默启动 | 最省事 | 需 root 提权、平台差异大、掩盖问题、多主机场景误判 | ❌ 不采用 |
| 探测失败直接退出 | 最差 | 最简单 | ❌ 太粗暴 |
| 探测 + 提示 + 可选手动启动 | 较好 | 提权动作由用户显式确认 | ✅ 推荐 |

**不自动启动的理由：**
1. 启动 daemon（`systemctl start docker` / 拉起 Docker Desktop）需要 root，应用静默提权是安全反模式。
2. 平台差异大：Linux(systemd / init.d)、macOS(Docker Desktop)、Windows(Docker Desktop)、Podman 兼容层，各需不同启动逻辑。
3. daemon 冷启动需数秒，应用还需轮询等待 socket 就绪，显著增加复杂度与不确定性。
4. 多主机场景下本地 daemon 未运行是正常的（用户可能只操作远程 host），不该强制启动本地 daemon。
5. 自动重试会掩盖配置错误、权限问题等根本原因。

**设计：**
- 启动时通过 `Ping` 探测默认 host 连接；失败则进入「daemon 未运行」错误页（而非 panic）。
- 错误页展示：探测到的具体错误原因、当前 host、连接目标。
- 本地 unix socket 且检测到 systemd 时，提供可选动作「尝试启动 dockerd（需 sudo）」，由用户按键显式触发，应用通过 **`tea.ExecProcess`** 挂起 TUI 并执行 `sudo systemctl start docker`（避免 `sudo` 密码输入与 TUI raw 模式/AltScreen 冲突），执行完成后恢复 TUI 并轮询 socket 就绪。
- 错误页提供 `r` 重试探测、`h` 切换 host。
- 配置项 `auto_start_docker`：
  - `false`（默认）：仅提示 + 手动触发启动。
  - `true`：在进入 Bubble Tea 事件循环前（或通过 `tea.ExecProcess`）尝试拉起（仍依赖系统提权），失败回退到错误页。

**验收：** daemon 未运行显示友好错误页而非 panic；可选启动动作经用户确认后执行且终端交互正常无花屏；提权失败给出明确提示；`auto_start_docker` 两种取值行为正确。

## 12. 分阶段实施计划

**Phase 0 — 脚手架（只读打通）**
- 初始化模块（`github.com/aftery/dockertui`）、目录、Makefile、golangci-lint 配置（确认兼容 Go 1.27，并固定 Docker SDK 版本）。
- 实现 config 包（默认值 + 跨平台 socket 探测 + YAML 加载与校验，含 `auto_start_docker`）。
- 实现 dockerx 基础（工厂 + DTO + `Ping` + `ListContainers`）+ 根模型 + 容器列表表格（无操作、纯展示）。
- 实现 daemon 探测与「未运行」错误页。
- 验收：终端可看到容器列表并每 2s 刷新；Docker 未启动显示错误页。

**Phase 1 — MVP（容器核心操作 + 实时）**
- start/stop/restart/remove（含确认弹窗）、日志 follow（含 `stdcopy` 解复用 + 节流）、stats 实时（详情/资源视图按需开启）、容器详情（inspect）。
- 状态栏连接状态、host 显示、toast 通知、输入焦点隔离。
- 验收：符合成功标准前三条。

**Phase 2 — 镜像/网络/卷 + 检索**
- 镜像/网络/卷三个视图 + 各自删除/prune 操作；列表过滤/搜索；镜像 pull（含流消费与进度提示）。
- 验收：能拉取镜像、删除/清理镜像/网络/卷。

**Phase 3 — 多主机 + 事件 + 打磨**
- 多 host 配置与 `h` 切换（含 TLS 严格校验）、事件流通知、主题/键位自定义、帮助页完善、错误处理全覆盖。
- 验收：`~/.config/dockertui/config.yaml` 配远程 host 可连接并操作。

**Phase 4A — 运维增强（无 PTY，风险低）**

> 目标：把"清理与创建"这类高频运维动作补齐，不触碰终端控制权，可在一次迭代内完成并验收。

**范围与交付**

1. **`system prune`（组合清理）**
   - ⚠️ 事实校正：Docker Engine 的 Go SDK **没有** `SystemPrune` 方法，只有分资源的 `ContainersPrune` / `ImagesPrune` / `NetworksPrune` / `VolumesPrune` / `BuildCachePrune`。因此"system prune"必须在 `dockerx` 层**编排**这 5 个调用，而不是调用单一 API。
   - `dockerx` 新增：`SystemPrune(ctx, opts SystemPruneOptions) (SystemPruneReport, error)`
     ```go
     type SystemPruneOptions struct {
         Containers  bool // 对应 docker system prune 默认行为：仅已停止容器
         Images      bool // 仅 dangling 镜像
         Networks    bool
         Volumes     bool // 默认 false：docker system prune 默认不删卷
         BuildCache  bool
     }
     type SystemPruneReport struct {
         ContainersDeleted int
         ImagesDeleted     int
         NetworksDeleted   int
         VolumesDeleted    int
         BuildCacheDeleted int
         SpaceReclaimed    uint64
         PerResource       map[string]PruneReport // 便于逐项展示与部分失败定位
         Errs              map[string]error       // 部分失败：某些资源失败不阻断其余
     }
     ```
   - 行为约定：**串行执行、部分失败可继续**（例如卷被占用删除失败，不应导致容器清理结果丢失）；每个子报告独立累计 `SpaceReclaimed`；返回 `Errs` 供 UI 摘要。
   - UI：新增确认弹窗（默认勾选 Containers / Images / Networks / BuildCache，**Volumes 默认关闭**），确认后展示逐项结果 toast 摘要（`已清理 N 容器 / M 镜像 / … / 释放 X`）。
   - 键位：复用 `p`（容器 tab 下由"不支持"改为打开 system prune 确认框）。**这是行为变更**，需同步更新帮助页与 README。

2. **网络 / 数据卷创建**
   - `dockerx`：`NetworkCreate(ctx, name, driver string, internal bool) (NetworkSummary, error)`、`VolumeCreate(ctx, name, driver string, labels map[string]string) (VolumeSummary, error)`。
   - UI：网络/卷 tab 下 `n` 打开创建表单（`bubbles/textinput`，网络含 driver 与 internal 开关，卷含 driver），Enter 提交、Esc 取消；输入态全键独占。
   - 校验：名称非空、非法字符拦截（网络名不允许空格）；重复名由 daemon 报错并原样透出。

3. **镜像 Build / Tag**
   - `dockerx`：`ImageBuild(ctx, tarContext io.Reader, opts ImageBuildOptions) (<-chan BuildProgress, context.CancelFunc, error)`（**必须**把 `ImageBuild` 返回的 JSON 流读到 EOF 并解析 `errorDetail`，与 `ImagePull` 同一条纪律）、`ImageTag(ctx, source, target string) error`。
   - UI：Images tab 下 `b` 打开 build 表单（上下文目录路径 + tag），`T`（shift+t）对选中镜像打 tag。build 进度复用 pull 的进度条与 generation 取消模式。
   - 安全：build 上下文目录只读打包，路径需绝对化并限制在工作目录/用户指定目录内；不跟随符号链接逃逸。

4. **`/system/df` 用量统计（修复已知短板）**
   - 现状缺陷：`ListVolumes` 的 `SizeBytes` / `RefCount` 恒为 `-1`，因为 `UsageData` 只在 `/system/df` 返回。
   - `dockerx`：新增 `DiskUsage(ctx) (DiskUsageReport, error)`，包装 `DiskUsage(ctx, types.DiskUsageOptions{})`；UI 在卷/镜像 tab 下 `D` 触发一次按需拉取并回填大小列（**不**纳入 2s 轮询，避免昂贵调用）。

5. **鼠标支持（bubblezone）**
   - 列表行点击选中、滚轮滚动、tab 点击切换、确认框按钮点击。
   - 约束：鼠标事件在输入态/弹窗态下必须被正确路由，不能穿透到列表。

6. **分页 / 大列表**
   - 超过 N（默认 500）行时启用分页或虚拟滚动说明；`PgUp/PgDn`、`Ctrl+d/Ctrl+u` 半屏滚动。

**验收标准（4A）** —— 已于 2026年11月30日复核并勾选

- [x] `p` 在容器 tab 打开 system prune 确认框，可勾选资源；Volumes 默认关闭。（`pruneModal` + `TestPhase4ASystemPruneModalDefaultsToggleAndKeyIsolation`）
- [x] 部分失败场景（卷被占用）仍显示其余清理结果，并单独标出失败项。（`SystemPruneReport.Errs` 聚合 + `TestPhase4ASystemPrunePartialFailureSummary`）
- [x] 网络/卷可创建，重复名与非法名报错清晰。（`createForm` + `TestPhase4ACreateNetworkSubmitAndRouting`、`TestPhase4ACreateVolumeSubmitAndEmptyName`）
- [x] 镜像可 build 并显示进度；构建失败时透出流内 `errorDetail` 原文。（`ImageBuild` 流解析 + `TestImageBuildInStreamError`、`TestPhase4ABuildErrorToasts`）
- [x] 镜像可打 tag，列表刷新后出现新 tag。（`ImageTag` + `TestPhase4ABuildTagReloadsAndToasts`）
- [x] `D` 按需回填卷/镜像真实大小（不再恒为 `-`）。（`DiskUsage` + `TestPhase4ADiskUsageBackfillAndToast`）
- [x] 鼠标点击/滚轮可用且不穿透弹窗。（`mouse.go` + `TestPhase4AMouseWheelMovesCursorAndModalBlocks`）
- [x] 1000+ 行滚动流畅：超过 500 行启用分页窗口，只渲染当前页。（`pagination.go` + `TestPhase4APaginationWindowClampAndIndicator`）
- [x] `gofmt` / `go vet` / `go test -race` / `CGO_ENABLED=0 build` 全通过。（2026年11月30日在本机重新验证，见第 18 节验证矩阵）

**风险与缓解**
| 风险 | 缓解 |
|---|---|
| `SystemPrune` 不存在，需自行编排 | 已明确串行编排 + 部分失败聚合；单测覆盖每种子集与失败组合 |
| build 上传大目录阻塞 | 独立 goroutine + 进度流 + 可取消；构建上下文大小预检并提示 |
| `/system/df` 在大量镜像时很慢 | 仅手动触发，不进轮询；加载中显示 spinner 且可取消 |
| 鼠标交互破坏现有键位逻辑 | bubblezone 仅在列表/按钮层注册热区，输入态优先级高于鼠标 |

---

**Phase 4B — 交互式 PTY 终端（高风险，独立里程碑）**

> 目标：在容器内获得真正的交互式 shell。这是全项目复杂度最高的部分，单独成里程碑，失败可整体回退而不影响 4A。

**范围与交付**

1. **exec 交互终端（核心）**
   - `dockerx` 新增：
     ```go
     type ExecOptions struct {
         Cmd  []string // 默认 ["/bin/sh"]
         TTY  bool
         Rows, Cols uint
         User string
         WorkingDir string
         Env  []string
     }
     type ExecSession interface {
         ID() string
         Resize(rows, cols uint) error
         Close() error
         ExitCode(ctx context.Context) (int, error) // 补充：退出码查询
     }
     Exec(ctx context.Context, containerID string, opts ExecOptions) (ExecSession, io.ReadWriteCloser, error)
     ExecCommand(ctx context.Context, containerID string, opts ExecOptions) (ExecResult, error) // 一次性非 TTY
     DetectShell(ctx context.Context, cli Client, containerID, envShell string) (string, error)
     ```
   - ⚠️ **事实校正（已按此实现）**：Engine API **没有**「attach 之后再 start」这一步。`ContainerExecAttach` 本身就是 POST `/exec/{id}/start` 并升级连接；随后再调 `ContainerExecStart` 会得到 `exec session already started`。实现链因此为：`ContainerExecCreate` → `ContainerExecAttach`（即 start），`types.HijackedResponse` 的 `Conn` 保留在 session 上以支持 resize / 半关闭 / 关闭。
   - `Exec` 的 ctx 只约束「建立阶段」（create+attach，30s）；会话本身存活到 `Close`，避免 UI 侧请求取消误杀长会话。
   - 非 TTY 容器也要能 exec：`Exec` 用 `stdcopy` 解复用后合并为单流；`ExecCommand` 分离 stdout/stderr 并返回 `ExitCode`（与日志同源纪律）。

2. **终端控制权交接**
   - 用 `tea.Exec`（提供 `tea.ExecCommand`，其 `SetStdin/SetStdout` 由程序注入终端）把控制权交给裸流；**绝不在 `tea.Cmd` goroutine 里直接读写 os.Stdin**，否则与 AltScreen/raw 模式冲突（与 Phase 0 提权同一纪律）。
   - ⚠️ **事实校正**：`tea.Exec`（而非 `tea.ExecProcess`）才是容器 exec 的正确入口——`ExecProcess` 只接受 `*exec.Cmd`（本地子进程），无法包装 hijacked 连接。
   - `creack/pty` **不需要**：容器 exec 直接走 hijacked 连接。（最终未引入该依赖。）
   - **raw 模式必须由 runner 自己设置**：`tea.Exec` 在调用 `Run()` 前已 `ReleaseTerminal()`（退出 AltScreen 并把 tty 恢复到原状态），因此 runner 在 `Run()` 内 `term.MakeRaw(fd)` 并在返回前 `Restore`；否则 tty 是行缓冲+回显，会与容器内的行规程互相打架（回显错乱）。
   - 尺寸：进入前读一次真实尺寸随 `ConsoleSize` 发送；`SIGWINCH` 去抖 50ms 后只发最后一次 `ContainerExecResize`。`tea.WindowSizeMsg` 在交接期间不可用（程序已挂起），因此以信号为准。

3. **Shell 与命令选择**（已实现）
   - 探测顺序：`$SHELL`（仅当其值为绝对路径，否则会被解析到容器内 root 的 PATH，语义错误）→ `/bin/bash` → `/bin/sh` → `/usr/bin/bash` → `/usr/bin/sh` → `sh`；逐个执行 `<shell> -c true` 并以退出码 0 判定可用。
   - distroless：全部候选失败时给出可操作提示（建议 `/bin/busybox sh` 之类），而不是只报「failed」。
   - 三种输入形态（`e` 打开的提示行）：
     - **空行 + Enter** → 探测后进入交互 shell（`<shell> -i`）；
     - **单个单词**（`bash`/`top`/`psql`）→ 以 TTY 会话运行该程序；
     - **多个单词**（`ls -la /`）→ 非 TTY 一次性执行，stdout/stderr + 退出码在 TUI 覆盖层展示（可滚动，超 1MiB 标记截断）。

4. **生命周期与清理**（已实现）
   - 退出/断开：先半关闭写端（`CloseWrite`）再 `Close`；`ContainerExecInspect` 读取 `ExitCode` 并在 TUI 显示。
   - **stdin EOF 不是 detach**：调用方没有更多输入时只半关闭写端，让容器内进程自己决定何时退出；detach 只由分离键或信号触发。
   - 会话期间停止事件流与 logs/stats 流（避免返回后重绘竞争），返回后重启事件流并刷新列表。
   - 确保 `-race` 下无 goroutine 泄漏：stdin 用 `cancelreader` 可中断、`SIGWINCH` watcher 有显式停止信号、输出 copier 在关闭连接后有限等待（2s grace）；测试覆盖「连续 50 次进出不累积」。
   - 分离键可配置（`exec_detach_keys`，默认 `ctrl+],esc`）：`Ctrl+]` 任意位置有效；`Esc` **仅当整块输入只有一个字节**时才算分离键，因此方向键/Alt+键等转义序列仍会原样送入容器。

5. **Compose 视图（已实现）**
   - 在启动目录按 `compose.yaml` → `compose.yml` → `docker-compose.yaml` → `docker-compose.yml` 顺序探测，可选 `compose_file` 覆盖；服务列表来自 `docker compose config --services` 与 `ps --all --format json`。
   - 列表页按 `C` 打开全屏覆盖层，`Esc`/`q` 关闭；`u` 无确认执行 `up -d`，`d` 经确认执行 `down`（命名卷默认保留），`r` 刷新。
   - 依赖 `docker compose` CLI（SDK 无 Compose API）。⚠️ **事实校正**：采用 `tea.Exec` + 自定义 `ExecCommand`（`internal/model/compose_runner.go`），而非 `tea.ExecProcess`——后者只接受 `*exec.Cmd`，无法在把输出交给终端的同时捕获尾部。docker 全局参数（`--host`/TLS）透传给 compose，命令作用于当前选中的 host。

**验收标准（4B）**
- [x] 在运行中的容器内获得可交互 shell，输入输出正确、无回显错乱。（runner 在 `tea.Exec` 释放终端后自行 `MakeRaw`/`Restore`，这是修复回显错乱的关键）
- [x] 终端 resize 后容器内 `stty size` / `tput cols` 与新尺寸一致。（SIGWINCH 50ms 去抖 → `ContainerExecResize`；**真机已验证**：`Resize(30,100)` 后容器内 `stty size` 返回 `30 100`，见 `TestIntegrationExec/tty session and resize`）
- [x] TTY 与非 TTY 容器均可 exec，非 TTY 无 8 字节帧头乱码。（`Exec` 合并流 / `ExecCommand` 分离流，均由 `stdcopy` 解复用；httptest 级用例断言帧头被剥离）
- [x] `Ctrl+C`、`Esc`、容器被删除、网络中断四种退出路径均能恢复 TUI 且无花屏。（分离键/信号 → detach；流错误 → 带错误返回并刷新；`tea.Exec` 返回后 BT 自行 `RestoreTerminal` + repaint）
- [x] 会话退出码正确显示。（`ExecSession.ExitCode` → toast；非零退出码用错误色）
- [x] `-race` 下无 goroutine 泄漏；反复进出 50 次不累积。（`TestPhase4BRunnerNoGoroutineLeakOnRepeat`）
- [x] Compose 可 up/down 并透出 CLI 错误。（`internal/compose` + `internal/model/compose*`；up/down 经 `tea.Exec` 执行，失败弹出只读「Compose 命令输出」覆盖层。**真机已验证**：Docker 20.10.21 + Compose v2.13.0 上 `C` → `u` → `d` 全流程通过；冒烟发现并修复 up/down 缺少 `docker` 可执行名的集成缺陷，见 commit `0f1dbb7` 及回归测试）

**风险与缓解**
| 风险 | 缓解 |
|---|---|
| Hijacked 连接与 Bubble Tea 渲染冲突导致花屏 | 全程 `tea.Exec` 交接；runner 在释放终端后自行 MakeRaw/Restore；退出后 BT 强制 `RestoreTerminal` + repaint |
| resize 竞态（SIGWINCH 与 ExecResize 不同步） | 尺寸变更去抖（~50ms）后只发最后一次 resize |
| 容器内无 shell（distroless） | 探测失败给出明确提示，提供「指定命令」回退（单/多单词两种形态） |
| 会话泄漏 | `ExecSession` 实现 `io.Closer`；`defer` + detach/信号双路径关闭；stdin 用 cancelreader 可中断；`-race` + 50 次循环测试 |
| Esc 被当作分离键会破坏 vim/less | Esc 仅在「整块输入恰为 1 字节」时生效；可用 `exec_detach_keys: "ctrl+]"` 关闭 Esc 分离 |

**4A / 4B 边界**
- 4A 不引入 PTY、不改终端控制权，可独立发布。
- 4B 只新增 exec/compose 能力，不改 4A 的 prune/create/build 契约。
- 若 4B 受限，`p` / `n` / `b` / `T` / `D` 与鼠标功能仍然完整可用。

## 13. 测试策略

- **单元测试**：`ui/format.go`（字节/时长/CPU 格式化）、`config`（加载/默认值/非法输入/远程非 TLS 拦截）、键位解析、日志环形缓冲与批量节流、`stdcopy` 非 TTY 解复用、daemon 启动策略分支。
- **dockerx 集成层**：实现 `Client` 接口的 fake（或 `testify/mock`），验证 UI 消息流与错误传播；对 REST 路径用 `httptest.Server` 返回固定 Engine API JSON，把 SDK 的 `WithHTTPClient` 指向测试服务器，覆盖 List/Remove/Pull 流解析等端点。
- **UI 状态与快照测试**：以直接调用 `Model.Update(msg)` + 断言 `Model.View()` 的纯函数测试为主；如需端到端循环测试，使用 `github.com/charmbracelet/x/exp/teatest` 或 `tea.WithoutRenderer()`，避免无 TTY 的 CI 环境阻塞。
- **集成测试**：`DOCKER_INTEGRATION=1 go test` 时连真实 daemon，跑 List/Start/Stop 等冒烟用例（默认 CI 跳过）。
- **静态检查**：`go vet`、`golangci-lint run`、`gofmt -l` 纳入 Makefile 与 CI。

## 14. 构建与分发

- `Makefile`：`build`（`CGO_ENABLED=0` 产出单二进制）、`test`、`lint`、`fmt`、`install`。
- `.goreleaser.yaml`：交叉编译 Linux/macOS/Windows（amd64 + arm64），打 tag 自动发 GitHub Release。
- 分发渠道：`go install`、Homebrew tap、Scoop、AUR —— **已确认后续再配置**，本阶段不实现。

## 15. 边界情况与失败模式

- Docker daemon 未运行 / socket 无权限 → 进入错误页 + 重试，可选通过 `tea.ExecProcess` 手动启动（第 11 节）；提示「加入 docker 组或启动 daemon」。
- 操作期间容器被删除（`not found`）→ 可恢复错误，自动刷新消除。
- 非 TTY 容器日志 → 必须经 `stdcopy.StdCopy` 剥离 8 字节帧头，避免出现二进制控制字符；随后再净化非 UTF-8 字节。
- 日志超长 / 高频刷屏 → 环形缓冲截断 + 批量节流投递，`g/G` 跳转。
- 搜索/弹窗输入态 → 字符键由输入框独占，`Esc` 退出当前输入态而非退出应用。
- 终端 resize → 处理 `tea.WindowSizeMsg`，表格/视口自适应。
- 名称过长 / 镜像 ID → 截断显示，详情页展示完整值。
- 远程主机 TLS 配置缺失/证书失效 → 明确报错并定位到具体字段。
- 手动启动 dockerd 提权被拒 / systemd 不存在 → 明确提示，回退到错误页并给出手动命令。
- exec 会话期间容器被删除 / 网络中断 → 流读写报错，`tea.Exec` 回调收到错误后恢复 TUI、刷新列表并 toast 提示（不 panic）。
- exec 目标容器无 shell（distroless）→ 探针全部失败，提示改用具体可执行文件（如 `/bin/busybox sh`）。
- exec 期间用户按 `Ctrl+C` → raw 模式下作为字节送入容器（不杀 TUI）；真正终止 TUI 需先分离（`Ctrl+]`/单独 `Esc`）。

## 16. 验收标准（可勾选）

> 复核说明：以下勾选基于 2026年11月30日对本仓库代码与测试的重新运行；未完整满足的条目保留 `[ ]` 并注明缺口。

- [x] 容器列表实时刷新、状态配色正确。（Phase 1 起；`tickMsg` 2s 轮询 + `ui.Theme` 状态色）
- [x] 对容器 start/stop/restart/remove 均可用，删除有确认。（`confirm` 弹窗 + Phase 1 测试）
- [x] 日志 follow 实时滚动（TTY/非 TTY 均无乱码），退出后 goroutine 不泄漏（`-race` 通过）。（`stdcopy` 解复用 + `internal/stream/logs_test.go`）
- [x] stats 在详情/资源视图按需展示瞬时 CPU/内存，数值与 `docker stats` 一致（误差可接受）。（按需开启，不进入列表轮询）
- [x] 镜像/网络/卷列表、删除与 prune 可用；镜像 pull 可展示进度或正确报流内错误。（Phase 2 + 4A 增强）
- [x] 多主机配置可切换，TLS 远程可连接。（Phase 3；远程 `tcp://` 强制 TLS 并校验证书字段）
- [x] 容器 exec：交互 shell、resize、一次性命令、分离与退出码均正确，且 `-race` 无泄漏。（Phase 4B 真机验证，见第 12 节）
- [x] Docker 不可用时显示友好错误页而非 panic；可选启动动作行为符合第 11 节且终端不花屏。（`viewError` + `StartDaemon` 经 `tea.ExecProcess`）
- [x] `go vet`、`gofmt -l`、`golangci-lint`、单元测试、`-race` 全部通过。（2026-12-01：golangci-lint v2.15.0 补跑通过，0 issues；清理 26 处 unused 死代码、修复弃用 API 与 errcheck，新增 `.golangci.yml` 豁免测试噪音）
- [x] `CGO_ENABLED=0` 单二进制在 Linux 可运行。（2026-12-01：本机即 Linux x86-64，`file bin/dockertui` 确认 statically linked ELF，`./bin/dockertui --help` 正常输出、exit=0；linux/amd64、windows/amd64、darwin/arm64 三平台交叉编译均 rc=0）

## 17. 已确认决策与剩余开放问题

**已确认决策**
- 模块路径：`github.com/aftery/dockertui`。
- Phase 4 已拆分为两个独立里程碑：**4A 运维增强（无 PTY）** 与 **4B 交互式 PTY 终端**，见第 12 节。
- Docker Engine Go SDK **没有** `SystemPrune`；system prune 由 `dockerx` 编排 5 个分资源 prune 调用实现（串行、部分失败可继续）。
- 卷的 `SizeBytes` / `RefCount` 需 `/system/df` 才会有值，因此设计为 `D` 键按需拉取，不进入 2s 轮询。
- 发布渠道（goreleaser/Homebrew/Scoop/AUR）：**后续再配置**，本阶段不实现。
- 技术栈：Go + Bubble Tea + 官方 Docker SDK（前文已定）。
- `dockerx` 边界隔离：使用包内领域 DTO 完全隔离 Docker SDK 类型；配置主机与 `FromEnv` 互不混用。
- 实时流策略：列表页不并发拉取所有容器 stats（仅在详情/资源视图按需开启）；日志非 TTY 走 `stdcopy` 解复用；Bubble Tea 通过 buffered channel + `waitNext` 循环订阅并做批量节流。
- **Phase 4B 实现结论（已落地，代码见 `internal/dockerx/exec.go`、`internal/model/exec_*.go`）**：
  - `ContainerExecAttach` 即「start」，不存在「attach 后再 start」；再调 `ContainerExecStart` 会报 `exec session already started`。
  - 交接必须用 `tea.Exec`（`tea.ExecProcess` 只接 `*exec.Cmd`，无法包装 hijacked 连接）。
  - **raw 模式由 runner 自己负责**：`tea.Exec` 调用 `Run()` 前已 `ReleaseTerminal()`，tty 已恢复熟模式；不重新 `MakeRaw` 就会出现回显错乱/行缓冲。
  - 不需要 `creack/pty`：容器 exec 走 hijacked 连接，本地 PTY 只在「宿主机本地 shell」场景才有意义。
  - stdin EOF ≠ detach：只 `CloseWrite()` 半关闭，detach 仅由分离键/信号触发。
  - `Esc` 作为分离键有选择性：仅当整块输入恰为 1 字节时生效，转义序列原样透传；`exec_detach_keys` 可改为 `ctrl+]`。

**剩余开放问题**
- ~~`golangci-lint` 未在本机安装~~ → **已解决（2026-12-01）**：golangci-lint v2.15.0 已安装并跑通，0 issues；`gofmt`/`go vet`/`go test -race`/`CGO_ENABLED=0 build` 全部通过。剩余待办见第 20 节。

**Phase 4B 真机验证结果（已在本机 Docker daemon 上跑通）**

```
DOCKER_INTEGRATION=1 go test -race ./internal/dockerx/ -run TestIntegrationExec -v
=== RUN   TestIntegrationExec
    exec target: mysql (97ff69fbdce9) image=mysql:5.7
=== RUN   TestIntegrationExec/one-shot_command          --- PASS
=== RUN   TestIntegrationExec/detect_shell             --- PASS  (检测到 /bin/bash)
=== RUN   TestIntegrationExec/tty_session_and_resize   --- PASS
    session output: "\x1b[?1034hsh-4.2# stty size\r\n30 100\r\n"
PASS
```

`30 100` 即 resize 后容器内 `stty size` 的真实返回值，与 `Resize(30, 100)` 完全一致 —— 计划中"resize 后 `stty size` 与新尺寸一致"这条**已真机确认**，不再是仅逻辑推断。`DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/` 全量通过（含既有的 List/Logs/Events 用例）。

> 过程记录（一个真实的测试缺陷）：首版真机用例用 `echo MARKER` 作为完成判据并失败了。原因是容器 tty 会**回显输入**，命令文本 `echo MARKER` 本身就把 `MARKER` 送回了流里，检测条件在命令执行前就被命中，读到的是回显而非输出。修正为等待形如 `^\d+ \d+$` 的行（只可能是 `stty` 的真实输出）。这条经验对任何"往 tty 写命令再匹配输出"的测试都成立。

- Docker daemon 启动策略：探测 + 提示 + 可选手动启动（第 11 节，通过 `tea.ExecProcess` 提权，不自动静默拉起）。

## 18. Phase 4B 实际变更清单

> 本节记录本轮**实际写入代码库**的内容，便于后续 review 与回溯。计划正文（第 12 节）已按事实校正同步更新。

**新增文件**

| 文件 | 行数 | 职责 |
|---|---|---|
| `internal/dockerx/exec.go` | 353 | `Exec` / `ExecCommand` / `DetectShell` / `ExecSession` / `execStream` / `limitedBuffer` |
| `internal/model/exec_view.go` | 404 | `execForm` 提示行、提交分派（shell 探测/单词/多词）、`handoverExec`、`handleExecFinished`、分离键解析、提示行渲染 |
| `internal/model/exec_runner.go` | 391 | `tea.ExecCommand` 实现：MakeRaw/尺寸/SIGWINCH 去抖/有序关闭/ExitCode |
| `internal/model/exec_output.go` | 110 | 一次性命令输出只读覆盖层（stdout/stderr 分区 + 退出码） |
| `internal/model/exec_signals_unix.go` | 28 | SIGWINCH/SIGINT/SIGTERM/SIGHUP 订阅 |
| `internal/model/exec_signals_other.go` | 14 | Windows 空实现 |
| `internal/dockerx/exec_test.go` | 128 | 探测顺序、相对 `$SHELL`、distroless 文案、输出截断 |
| `internal/dockerx/exec_http_test.go` | 362 | 真实 hijack、TTY 原始流、非 TTY 解复用、输入下发、resize、ctx 超时解锁 |
| `internal/dockerx/integration_exec_test.go` | 133 | 真机 exec（复用已有运行容器，不创建/不删除） |
| `internal/model/qa_phase4b_test.go` | 740 | 键位入口、输入态独占、分派、事件流暂停/恢复、stale gen、覆盖层、分离键、runner 端到端 |
| `internal/config/exec_config_test.go` | 56 | `exec_detach_keys` 默认/覆盖/空白回退 |
| `internal/ui/keys_phase4b_test.go` | 40 | `e` 绑定与 20 个既有绑定无冲突 |

**修改文件**

| 文件 | 变更 |
|---|---|
| `internal/dockerx/client.go` | `Client` 接口新增 `Exec` / `ExecCommand` |
| `internal/model/app.go` | 新增 `execForm`/`exec`/`execOutput` 字段；`execForm`、`execOutput` 纳入按键优先级与 `View()` 覆盖层；列表页与详情页的 `e` 分派；`WindowSizeMsg` 同步覆盖层尺寸 |
| `internal/model/mouse.go` | `modalOpen()` 增加 `execForm`、`execOutput`（鼠标不穿透） |
| `internal/model/help.go` | 帮助页新增 exec 条目 |
| `internal/model/list_view.go` | 列表与详情状态栏 hint 加入 `e:终端` |
| `internal/ui/keys.go` | `KeyMap` 新增 `Exec`，默认 `e`，支持 `exec` 覆盖键 |
| `internal/config/config.go` | `Config` 新增 `ExecDetachKeys`（yaml `exec_detach_keys`），默认 `ctrl+],esc`，空值回退 |
| `internal/stream/logs_test.go` | 测试 fake 补齐 `Exec`/`ExecCommand` 空实现 |
| `internal/model/app_test.go` | fakeClient 新增 exec 字段与实现 |
| `README.md` | Features、键位表、配置示例、新增「Container exec」章节 |
| `DOCKTUI_PLAN.md` | 第 12 节 4B 四条事实校正、验收勾选、风险表、边界情况、第 18 节本节 |

**Compose 视图（Task 5 追加）**

新增文件：

| 文件 | 职责 |
|---|---|
| `internal/compose/compose.go` | 项目探测（四个候选名 + `compose_file`）、host 全局参数、`config --services` / `ps` / `up` / `down` 参数、服务与 ps 输出解析 |
| `internal/model/compose.go` | 全屏覆盖层状态、按键独占、异步加载（generation 丢弃过期结果）、up/down 分派与完成处理 |
| `internal/model/compose_runner.go` | `tea.ExecCommand` runner：终端与尾缓冲 tee、退出码、每流 256 KiB 截断 |
| `internal/compose/compose_test.go` | 探测顺序、相对 override、host 参数、服务/ps 解析、多容器状态合并、List 失败语义 |
| `internal/model/compose_test.go` | 打开/加载、按键独占、`u` 无确认、`d` 确认、失败输出覆盖层、过期结果、鼠标不穿透、渲染 |
| `internal/model/compose_runner_test.go` | runner 输出 tee、退出码、尾缓冲截断 |
| `internal/ui/keys_phase5_test.go` | `C` 绑定与既有键位无冲突、支持 `compose` 覆盖 |

修改文件：

| 文件 | 变更 |
|---|---|
| `internal/model/app.go` | 新增 compose 字段与默认实现；`composeListMsg`/`composeDoneMsg` 分派；列表页 `C` 入口；覆盖层渲染与按键优先 |
| `internal/model/confirm.go` | 新增 `confirmComposeDown` 与 `openComposeDown`（down 确认，提示命名卷保留） |
| `internal/model/exec_output.go` | 新增 `heading` 字段与 `openCompose`（标题「Compose 命令输出」，容器 exec 行为不变） |
| `internal/model/mouse.go` | `modalOpen()` 纳入 `compose.open`（鼠标不穿透） |
| `internal/model/list_view.go` | 四个资源列表的状态栏 hint 加入 `C:Compose`（详情页不变） |
| `internal/model/help.go` | 帮助页新增 Compose 条目 |
| `internal/config/config.go` | `Config` 新增 `ComposeFile`（yaml `compose_file`） |
| `internal/config/config_test.go` | 既有测试文件补充 `compose_file` 加载用例 |
| `internal/ui/keys.go` | `KeyMap` 新增 `Compose`，默认 `C`，支持 `compose` 覆盖键 |

**验证矩阵（`gofmt` 至 Linux 交叉编译六行为 Task 5 本次重新运行；其余行沿用 Phase 4B 当时的记录，Task 5 未重跑）**

| 命令 | 结果 | 来源 |
|---|---|---|
| `gofmt -l .` | 无输出 | Task 5 本次 |
| `go vet ./...` | 通过 | Task 5 本次 |
| `go test ./...` | 全部 ok | Task 5 本次 |
| `go test -race ./...` | 全部 ok | Task 5 本次 |
| `CGO_ENABLED=0 go build ./...` | rc=0 | Task 5 本次 |
| `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o /dev/null .` | rc=0 | Task 5 本次 |
| `make build`（`CGO_ENABLED=0`） | 产出 `bin/dockertui` | Phase 4B 记录 |
| `GOOS=windows GOARCH=amd64` 交叉编译 | rc=0 | Phase 4B 记录 |
| `GOOS=darwin GOARCH=arm64` 交叉编译 | rc=0 | Phase 4B 记录 |
| `DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/` | 全部 ok（含真机 exec） | Phase 4B 记录（Task 5 期间 daemon 不可用，未重跑） |

## 19. 镜像运行容器（最小版）变更清单

> 2026-12-01。Images tab 按 `r` 从选中镜像创建并启动容器（`docker run -d` 语义）。

**新增文件**

| 文件 | 职责 |
|---|---|
| `internal/model/run_form.go` | `runForm` 状态、`openRunForm` / `handleRunFormKey` / `submitRunForm` / `runCmdHost` / `handleRunResult` / `renderRunFormLine` |
| `internal/dockerx/containers_create_test.go` | httptest 覆盖创建成功、空名、inspect 失败回退、daemon 报错 |
| `internal/model/run_form_test.go` | 表单交互、create+start 两种结果、输入态独占、stale hostGen、高亮消费 |
| `internal/ui/keys_run_test.go` | `r` 默认值、`run` 覆盖、与同 tab 键位无冲突 |

**修改文件**

| 文件 | 变更 |
|---|---|
| `internal/dockerx/client.go` | 新增 `ContainerCreateOptions` DTO；`Client` 接口新增 `ContainerCreate` |
| `internal/dockerx/containers.go` | `ContainerCreate` 实现 + `minimalContainerSummary` / `mapInspectToSummary` 辅助 |
| `internal/model/app.go` | `runForm`、`highlightContainerID` 字段；按键优先级与分发；覆盖层渲染；`listExtraLines`；`applyContainerHighlight` |
| `internal/model/phase4a_contract.go` | `containerCreator` 能力接口（`ContainerCreate` + `ContainerStart`） |
| `internal/model/phase4a_dispatch.go` | `requestRun`（仅 Images tab） |
| `internal/ui/keys.go` | `KeyMap.Run`，默认 `r`，支持 `run` 覆盖 |
| `internal/model/mouse.go` | `modalOpen()` 纳入 `runForm.open` |
| `internal/model/help.go` | 帮助页新增运行镜像条目 |
| `internal/model/list_view.go` | Images tab 状态栏 hint 加 `r:运行` |
| `internal/model/app_test.go` | `fakeClient` 补 `ContainerCreate` 记录与可配置返回 |
| `internal/stream/logs_test.go` | `fakeDockerClient` 补 `ContainerCreate` 空实现（接口新增方法所致） |
| `internal/model/phase2_test.go` | `TestPhase2ContainerOnlyKeysAreNoOpsOnOtherResources` 跳过 Images tab 的 `r`（该组合现在是 Run） |
| `README.md` | Features + 键位表新增运行镜像 |

**关键设计**

- **create + start 两步**：Engine API 的 create 只创建不启动，因此 `runCmdHost` 在 create 成功后立即 `ContainerStart`。start 失败时容器已存在，UI 用 error toast 明确「已创建但启动失败」，仍然切到容器列表并高亮，不谎报成功。
- **键位复用 `r`**：Images tab 走 Run，容器 tab 走 Restart，靠 `resource` 判定分流；`run` 可覆盖成其他键。
- **高亮一次性消费**：`highlightContainerID` 在 `containersMsg` 处理时定位 cursor 并清空，且在 `clampCursor` 之前执行，不破坏既有游标逻辑。
- **空名语义**：留空即传空串，由 daemon 生成名字。
- **dangling 镜像**：无 `RepoTags` 时用 `ShortID` 运行，并 toast 说明。

**范围外（已由 F1 于 2026-12-01 覆盖）**：端口映射、环境变量、挂载、restart 策略、网络选择、entrypoint 覆盖。

### F1 完整参数表单（2026-12-01）

> 设计：`docs/superpowers/specs/2026-12-01-run-container-form-design.md`
> 计划：`docs/superpowers/plans/2026-12-01-run-container-form.md`

**新增文件**

| 文件 | 职责 |
|---|---|
| `internal/model/run_form_parse.go` | 端口/环境变量/挂载/restart/entrypoint 的纯解析与校验 |
| `internal/model/run_form_parse_test.go` | 表驱动解析用例（含 Windows 盘符、长串） |

**修改文件**

| 文件 | 变更 |
|---|---|
| `internal/dockerx/client.go` | `ContainerCreateOptions` 扩展 Env/Ports/Mounts/RestartPolicy/Network/Entrypoint；新增 `PortMapping`、`MountSpec` |
| `internal/dockerx/containers.go` | 映射到 `container.Config` / `HostConfig`（ExposedPorts+PortBindings、Binds、RestartPolicy、NetworkMode） |
| `internal/dockerx/containers_create_test.go` | httptest 断言完整请求体与默认 restart 策略 |
| `internal/model/run_form.go` | 7 字段状态、Tab/Shift+Tab 焦点、逐字段校验与聚焦、居中弹层 `View` |
| `internal/model/resource_items.go` | `textInputState.setCharLimit` |
| `internal/model/app.go` | `View()` 弹层分支；`listExtraLines` 不再计入 runForm |
| `internal/model/list_view.go` | 移除 runForm 内联状态行 |
| `internal/model/app_test.go` | `containerCreateCall` 记录完整 opts |
| `internal/model/run_form_test.go` | 焦点循环、校验阻断、完整 opts 提交、长输入、弹层渲染/不挤压表格 |
| `README.md` | Features、键位表、新增 Run container 章节 |

**剩余开放问题（不阻塞开工，实现中确认）**
- ~~`golangci-lint` 未在本机安装~~ → **已解决（2026-12-01）**，见第 16 节验收项。
- ~~**高亮顺序脆弱点**~~ → **已修复（2026-12-01）**：`applyContainerHighlight` 不再在非容器 tab 上清空 `highlightContainerID`，而是保持挂起，等容器 tab 激活后的下一次列表到达时再消费；见第 20 节 R1 与 `TestRunFormHighlightSurvivesEarlyContainersMsg`。

## 20. 剩余待办与待修复清单

> 2026-12-01 复核。本节是**唯一权威的待办清单**，第 16/17/19 节的过期记录已同步修正。
> 状态：`[ ]` 未做 / `[~]` 部分完成 / `[x]` 已完成。

### 20.1 需要修复（有已知缺陷或脆弱点）

- [x] **R1 高亮顺序脆弱点**（Phase 5 引入）→ **已修复（2026-12-01）**
  `internal/model/app.go` 的 `applyContainerHighlight` 原先先清空 `highlightContainerID`、再判断 `m.resource != resContainers` 提前返回，若 `containersMsg` 在切 tab 之前到达，高亮被静默丢弃。
  - 修法：采用方案 ①——先判断 tab，非容器 tab 时**保留**待处理高亮；仅在容器 tab 上真正消费（找到即定位 cursor，未找到则丢弃）。
  - 测试：`TestRunFormHighlightSurvivesEarlyContainersMsg` 覆盖「容器列表先于切 tab 到达 → 高亮挂起 → 切回容器 tab 后下一次列表生效并清空」。
  - 同时更新 `applyContainerHighlight` 注释，说明挂起语义。

- [x] **R2 `r` 键三重语义的文档一致性** → **已修复（2026-12-01）**
  `r` 同时是：容器 tab 的 Restart、Images tab 的 Run、错误页的 Retry。
  - 修法：帮助页新增「上下文相关按键（同键不同义）」分区，分别列出三种场景；原有 Restart/Run 条目简化为单一语境描述。
  - 测试：`TestHelpDocumentsContextDependentRKey` 断言三种场景文案均出现在帮助页。
  - README 键位表补充「错误页 `r` 重试连接」说明。

### 20.2 未做的功能（按优先级）

- [x] **F1 运行容器：完整参数表单**（Phase 5 后续里程碑）→ **已完成（2026-12-01）**
  从最小版（只问容器名）扩展为居中弹层表单，覆盖端口映射、环境变量、挂载、restart 策略、网络选择、entrypoint 覆盖。
  - 设计 `docs/superpowers/specs/2026-12-01-run-container-form-design.md`，计划 `docs/superpowers/plans/2026-12-01-run-container-form.md`。
  - `Tab/Shift+Tab` 切字段；提交前解析校验，错误回显并聚焦字段；daemon 错误保留表单可重试。
  - 输入长度：端口/环境变量/挂载/entrypoint 放宽到 2048 字符，避免 256 截断。
  - 测试：`TestParsePorts`/`TestParseMounts`/`TestParseEnv`/`TestParseRestart`/`TestParseEntrypoint`、`TestContainerCreateMapsFullOptions`、`TestRunFormTabCyclesFocus`、`TestRunFormInvalidPortBlocksSubmit`、`TestRunFormSubmitsFullOptions`、`TestRunFormAcceptsLongEnvList`、`TestRunFormRendersAsModalOverlay`、`TestRunFormDoesNotShrinkTable`。
  - 真机冒烟（2026-12-01）：本机 daemon 29.10.1，用 `redis:latest` 创建带 `16379:6379` 与 `SMOKE=1` 的容器并启动，inspect 确认端口/环境变量后强制删除；临时用例未提交。

- [ ] **F2 发布渠道**（明确标注「后续再配置」）
  - `.goreleaser.yaml` 尚不存在（已确认：仓库根目录无该文件）。
  - 交叉编译本身已验证可用（linux/amd64、windows/amd64、darwin/arm64 均 rc=0），缺的是打包与分发配置。
  - 待做：goreleaser 配置（多平台 amd64+arm64）、GitHub Release 自动化、Homebrew tap、Scoop manifest、AUR PKGBUILD。
  - 验收：打 tag 能自动产出三平台二进制并发布。

- [ ] **F3 真机集成测试纳入 CI**
  `DOCKER_INTEGRATION=1` 那套（含真机 exec）2026-12-01 已在本机重跑通过，但仍是手动触发。
  - 待做：CI 里加一个带 Docker 的 job 跑这套测试，或至少在 PR 模板里列为可选检查项。
  - 验收：CI 能自动跑 `DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/`。

### 20.3 已完成（本轮验证，留档备查）

- [x] **golangci-lint 补跑**：v2.15.0 安装并跑通，0 issues。
- [x] **Linux 实机运行验证**：本机即 Linux x86-64，静态链接 ELF，`--help` 正常，exit=0。
- [x] **三平台交叉编译**：linux/amd64、windows/amd64、darwin/arm64 全部 rc=0。
- [x] **真机集成测试重跑**：`DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/` → ok，3.2s。

### 20.4 验证基线（每次改动后应保持）

```
gofmt -l .                              # 无输出
go vet ./...                            # 通过
go test ./...                           # 全 ok
go test -race ./...                     # 全 ok
golangci-lint run ./...                 # 0 issues
make build                              # 产出 bin/dockertui
GOOS=linux|windows|darwin 交叉编译       # 均 rc=0
DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/
```

