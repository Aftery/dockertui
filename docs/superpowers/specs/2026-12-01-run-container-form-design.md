# 运行容器：完整参数表单 · 设计文档

日期：2026年12月1日
状态：设计待批准
关联计划：`DOCKTUI_PLAN.md` 第 20.2 节 F1（运行容器完整参数表单）

## 意图

当前 Images tab 的 `r` 只能填容器名（最小版）。真实工作负载几乎都需要端口映射和环境变量，挂载、restart 策略、网络、entrypoint 覆盖也常见。本设计把 `r` 表单扩成「一次能跑起日常容器」的完整参数表单，同时保持现有 create + start 语义、失败保留表单、成功高亮新容器的行为。

## 已确认决策

- **范围**：一次做全 6 项——端口、环境变量、挂载、restart 策略、网络、entrypoint 覆盖。
- **形态**：居中弹层表单（复用 `pruneModal` / `confirm` 的弹层模式），不再用表格上方的内联状态行。
- **输入语法**：Docker CLI 风格的逗号分隔字符串，单行 `textinput`；不做逐项子编辑器、不做下拉选择器。
- **解析位置**：model 层纯函数解析 + 校验，错误回显在表单内并聚焦出错字段；`dockerx` 只接收结构化 DTO。
- **后端**：扩展 `ContainerCreateOptions`，由 `dockerx` 映射到 SDK 的 `container.Config` / `container.HostConfig` / `NetworkMode`。

## 目标

1. `r` 打开居中表单，含 7 个字段：名称、端口、环境变量、挂载、restart、网络、entrypoint。
2. `Tab` / `Shift+Tab` 在字段间循环；`Enter` 提交；`Esc` 取消；表单打开时独占所有按键（含 `q`、`s`、`d`、`r`）。
3. 提交前逐字段校验；首个错误显示在表单内，焦点跳到该字段，不调用 daemon。
4. 校验通过后以 `docker run -d` 语义创建并启动容器；成功后关闭表单、切到容器列表、高亮新容器。
5. 创建失败保留表单与已填内容，可在表单内改名/改参数重试。
6. 所有新参数在请求体里正确落到 Engine API（httptest 断言请求 JSON）。

## 非目标

- 不做 host IP 绑定（`127.0.0.1:8080:80` 不在本版语法内）。
- 不做多行 textarea、逐条增删的列表编辑器、网络下拉选择。
- 不覆盖镜像的 `Cmd`（只覆盖 `Entrypoint`）；entrypoint 不做 shell 引号解析。
- 不做端口冲突预检、卷存在性预检（交给 daemon 报错并原样回显）。
- 不改变 `ContainerStart` 的独立失败语义（「已创建但启动失败」仍单独 toast）。
- **Windows 容器目标路径不支持**：源路径可以带盘符（`C:\data:/data`），目标侧只接受 Linux 风格路径（`/data`）。`C:\data:C:\app` 会被解析器明确拒绝并给出提示，不静默产生错误参数；本版不做盘符感知的完整切分。
- 不新增真机集成测试：会创建/删除容器，与现有 `DOCKER_INTEGRATION=1` 用例「只读复用容器」的约定冲突。真实 daemon 验证留作可选手动冒烟。

**反目标**：为了「完整」引入新依赖、把表单做成多页面向导、或让解析错误只以 daemon 报错的形式出现。

## 约束

- 不引入新依赖：`github.com/docker/go-connections/nat` 已是直接依赖。
- 现有 `runResultMsg` / `handleRunResult` 的成功、失败、stale hostGen 语义不变。
- 弹层打开期间鼠标事件不得穿透（`modalOpen()` 已包含 `runForm.open`）。
- 现有 `run_form_test.go` 尽量少改：保留 `runForm.name` 字段与「初始焦点在名称」的行为。

## 备选方案

| 方案 | 取舍 | 结论 |
|---|---|---|
| A. 内联表单扩到 9 行 | 改动最小，但 `listExtraLines` 把表格压到最小 5 行，小终端不可用 | 不采用 |
| B. 居中弹层表单 | 不挤压列表；与系统清理/确认框交互一致；需新增 `View()` 分支与测试更新 | **采用** |
| C. 全屏表单向导 | 空间最大，但 7 个字段一次可见即可，向导反而多点几次 | 不采用 |

解析位置也考虑过「原始字符串直接交给 dockerx」：这样 daemon 报错会变成创建失败，用户拿不到「哪个字段写错了」的即时反馈，且无法在提交前聚焦字段。放弃。

## 设计

### 字段与语法

| 字段 | 语法 | 默认 | 校验 |
|---|---|---|---|
| 名称 | 任意容器名 | 空（daemon 生成） | 不校验，daemon 报错原样回显 |
| 端口 | `[宿主端口:]容器端口[/tcp\|udp\|sctp]`，多条逗号分隔；宿主端口可空表示随机 | 空 | 端口为 1–65535 的整数；协议只允许 tcp/udp/sctp（与 daemon 接受集一致） |
| 环境变量 | `KEY=VALUE`，多条逗号分隔；值可空 | 空 | 必须含 `=`，键非空 |
| 挂载 | `源:目标[:ro\|rw]`，多条逗号分隔；源可为宿主路径或命名卷 | 空 | 源与目标非空；选项只允许 ro/rw；从右往左切分以兼容 Windows 盘符 |
| restart | `no` / `always` / `unless-stopped` / `on-failure[:最大重试次数]` | `no` | 只允许这四种；空值等价于 `no`；`on-failure` 的次数为非负整数 |
| 网络 | 网络名，空 = daemon 默认 | 空 | 不校验存在性，daemon 报错原样回显 |
| entrypoint | 空格分隔的可执行文件与参数 | 空 | 不解析引号；空 = 使用镜像默认 |

解析函数（model 层纯函数，便于表驱动测试）：

```go
func parsePorts(raw string) ([]dockerx.PortMapping, error)
func parseEnv(raw string) ([]string, error)
func parseMounts(raw string) ([]dockerx.MountSpec, error)
func parseRestart(raw string) (string, error)
func parseEntrypoint(raw string) []string
```

逗号分隔的通用处理：`strings.Split(raw, ",")` → `TrimSpace` → 丢弃空项。错误信息以字段名开头（`端口: ...`），直接进入 `runForm.inlineErr`。

### 后端 DTO（`internal/dockerx/client.go`）

```go
type ContainerCreateOptions struct {
    Name          string // empty = daemon-generated
    ImageRef      string
    Env           []string        // "KEY=VALUE"
    Ports         []PortMapping
    Mounts        []MountSpec
    RestartPolicy string          // "no" 等；空视为 "no"
    Network       string          // 空 = daemon 默认
    Entrypoint    []string        // nil = 镜像默认
}

type PortMapping struct {
    HostPort      string // "" = random
    ContainerPort string
    Protocol      string // "" = tcp
}

type MountSpec struct {
    Source   string
    Target   string
    ReadOnly bool
}
```

映射规则（`internal/dockerx/containers.go`）：

- `Env` → `container.Config.Env`；`Entrypoint` → `container.Config.Entrypoint`。
- `Ports` → `container.Config.ExposedPorts`（`nat.PortSet`）+ `HostConfig.PortBindings`（`nat.PortMap`），键为 `容器端口/协议`，绑定项只填 `HostPort`（空字符串 = 随机）。
- `Mounts` → `HostConfig.Binds`，拼成 `源:目标[:ro]`；命名卷与宿主路径都由 daemon 解析。
- `RestartPolicy` → `HostConfig.RestartPolicy`，`on-failure:N` 拆成 `Name` + `MaximumRetryCount`。
- `Network` → `HostConfig.NetworkMode`（空则不设）。
- 端口构造使用 `nat.NewPort(protocol, containerPort)`；构造失败返回包装错误（正常路径已被 model 校验，不应触发）。

### 弹层与模型结构（`internal/model/run_form.go`）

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
```

- `openRunForm`：初始化 7 个输入、`restart` 预填 `no`、聚焦名称；dangling 镜像 toast 行为不变。
- `handleRunFormKey`：`esc` 关闭；`enter` 提交；`tab` / `shift+tab` 循环焦点并转移 `Focus()`；其余按键交给当前焦点输入，并清空 `inlineErr`。
- `submitRunForm`：按字段顺序解析；首个错误设置 `inlineErr`、`focus` 指到该字段、返回；全部通过则置 `submitting` 并调用 `runCmdHost`，传入完整 DTO。
- `runForm.View(width, height, theme)`：居中弹层，标题「运行镜像 <ref>」，每行「标签 + 输入」，焦点行用 `SelectedRow` 高亮，错误行用 `StatusError`，底部提示 `Enter 提交   Tab/Shift+Tab 切换   Esc 取消`。
- `close()` 清空全部输入与错误，焦点回到 `fieldName`。

### 输入长度

`textInputState` 现在硬编码 `CharLimit = 256`，环境变量/挂载列表很容易超过，且超出后 `textinput` 会静默拒绝输入，等于悄悄丢参数。处理：

- `textInputState` 增加 `setCharLimit(n int)`；
- 运行表单中名称/网络/restart 保持 256，端口/环境变量/挂载/entrypoint 设为 2048；
- 解析测试补一条长字符串（>256）往返用例，确保不会被截断。

### 覆盖层接线

- `app.View()` 新增 `case m.runForm.open`，排在 `execOutput` 之后、`pruneModal` 之前。
- `list_view.go` 删除 `runForm` 分支；`listExtraLines()` 删除 `runForm` 计数（弹层不再占列表行）。
- 按键优先级已有 `if m.runForm.open { return m.handleRunFormKey(msg) }`，位置不变。
- 鼠标：`modalOpen()` 已包含 `runForm.open`，无需改动。

## 错误处理

| 场景 | 行为 |
|---|---|
| 端口写错（非数字、越界、非法协议） | 表单内红字 `端口: ...`，焦点跳到端口字段，不调用 daemon |
| 环境变量缺少 `=` 或键为空 | `环境变量: ...`，同上 |
| 挂载缺少源/目标或选项非法 | `挂载: ...`，同上 |
| restart 非法 | `restart: ...`，同上 |
| 网络名不存在 / 端口被占用 / 卷不可用 | daemon 报错，表单保留并显示 `创建容器失败: ...`，可改参数重试 |
| 创建成功但启动失败 | 现有语义：表单关闭、切容器列表、高亮、error toast 说明「已创建但启动失败」 |
| hostGen 过期 | 现有语义：整条结果丢弃 |

## 测试策略

- `run_form_parse_test.go`（新增）：表驱动覆盖每个解析器的正常/边界/错误输入，含 Windows 源盘符挂载、Windows 目标路径明确报错、`on-failure:3`、空 restart 视为 `no`、超过 256 字符的端口/环境变量/挂载输入不被截断。
- `containers_create_test.go`（扩展）：httptest 捕获 create 请求 JSON，断言 Env、Entrypoint、ExposedPorts/PortBindings、Binds、RestartPolicy、NetworkMode 全部落到正确字段。
- `run_form_test.go`（扩展/调整）：
  - 打开后 7 个字段存在、restart 默认 `no`、焦点在名称；
  - `Tab`/`Shift+Tab` 循环（含 wrap）；
  - 输入态独占（`q/s/d/r` 进入输入框）；
  - 端口非法 → `inlineErr` 且未调用 `ContainerCreate`；
  - 合法提交 → fakeClient 收到的 DTO 与解析结果一致；
  - 失败保留表单内容；成功切 tab + 高亮。
- `help_test.go` / `app_test.go`：弹层渲染出现「运行镜像」标题；`listExtraLines` 不再因 runForm 增加。
- 文档同步：`README.md` 功能与键位说明、`DOCKTUI_PLAN.md` 第 19/20 节 F1 勾选与变更清单。
- 不新增真机集成测试；若本机 daemon 可用，做一次手动冒烟（带端口 + 环境变量启动容器）。
- 全量基线：`gofmt`、`go vet`、`go test -race ./...`、`golangci-lint`、`make build`。

## 风险

| 风险 | 缓解 |
|---|---|
| Windows 盘符与冒号分隔冲突 | 挂载从右往左切分；解析函数有盘符用例 |
| 端口语法与 Docker CLI 不完全一致 | 明确非目标；错误信息说明支持的语法 |
| 弹层改版破坏既有 run 测试 | 保留 `runForm.name` 与初始焦点，仅新增字段；逐条更新必要断言 |
| entrypoint 多词歧义 | 明确不做引号解析；文档与占位符说明空格分隔 |
| 表单过长超出小终端 | 弹层内容约 12 行；`bodyAreaHeight` 最小 5 行，必要时后续加滚动（本版不处理） |
