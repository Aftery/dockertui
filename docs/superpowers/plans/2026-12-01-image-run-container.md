# 镜像运行容器（最小版）实现计划

> **执行顺序：** T1 后端 → T2 前端 → T3 测试 → T4 文档。T2 依赖 T1 的接口，T3 依赖 T1+T2。

**Goal:** Images tab 按 `r` 打开一个只问容器名的小表单，Enter 后以 `docker run -d` 语义创建并启动容器；成功后跳到容器列表并高亮新容器。

## 范围（最小版）

**做：**
- 只问容器名（可留空 → 由 daemon 自动生成）
- detached，无端口映射、无挂载、无环境变量
- 不选网络（走 daemon 默认）
- 失败回显在表单 inlineErr，表单不关闭，用户可改名重试

**不做（后续里程碑）：** 端口 / 环境变量 / 挂载 / restart 策略 / 网络选择 / 镜像 entrypoint 覆盖。

## 设计决策

- **键位 `r`**：Images tab 下 `r` 空闲（Restart 是容器专属）。现有 `keys_phase5_test.go` 只校验 Compose 与其他键不冲突，不校验其他键彼此，因此 `r` 复用安全；新测试只钉 Run 自身默认值 + 覆盖 + 同 tab 无冲突。
- **返回 ContainerSummary 而非 ID**：创建后直接拿到可高亮的 summary，避免二次查询。
- **空名语义**：`name == ""` 时传空字符串给 SDK，daemon 自动生成名字。
- **dangling 镜像**：`RepoTags` 为空时用 `ShortID` 作为 image ref，允许运行但 toast 提示。

## T1 后端（dockerx 层）

**Files:**
- Modify: `internal/dockerx/client.go` — 新增 DTO + 接口方法
- Modify: `internal/dockerx/containers.go` — 实现
- Create: `internal/dockerx/containers_create_test.go`

**接口：**
```go
// ContainerCreateOptions configures creating a container from an image.
type ContainerCreateOptions struct {
    Name     string // empty = daemon-generated
    ImageRef string
}

// in Client interface:
ContainerCreate(ctx context.Context, opts ContainerCreateOptions) (ContainerSummary, error)
```

**实现要点：**
- `sdk.ContainerCreate(ctx, &container.Config{Image: opts.ImageRef}, &container.HostConfig{}, nil, nil, opts.Name)`
- 成功后 `ContainerInspect` 拿完整 summary；inspect 失败则回退最小 summary（ID/ShortID/Name/Image/State="created"），不丢 ID
- 错误包装：`create container from image %s (%s): %w`
- 复用 `mapContainerSummary`（若存在）或等价映射

**测试：** httptest 模拟 `POST /containers/create` + `GET /containers/{id}/json`；覆盖成功、inspect 失败回退、daemon 400 报错。

**验收：** `go build ./...` + `go test ./internal/dockerx/` 全过。

## T2 前端（model 层）

**Files:**
- Create: `internal/model/run_form.go`
- Modify: `internal/model/app.go` — 字段、按键优先级、View 覆盖层、listExtraLines
- Modify: `internal/model/phase4a_dispatch.go` — `requestRun`
- Modify: `internal/model/phase4a_contract.go` — `containerCreator` 能力接口
- Modify: `internal/ui/keys.go` — `Run` binding
- Modify: `internal/model/mouse.go` — modalOpen 纳入 runForm
- Modify: `internal/model/help.go` — 帮助条目
- Modify: `internal/model/list_view.go` — Images tab 状态栏 hint

**结构：**
```go
type runForm struct {
    open       bool
    imageRef   string
    name       textInputState
    inlineErr  string
    submitting bool
}
```

**流程：**
- `openRunForm()`：从 `selectedImage()` 取 ref（`RepoTags[0]`，空则 `ShortID`）；无选中 → toast
- `handleRunFormKey`：esc 关闭 / enter 提交 / 其余转 textinput
- `submitRunForm`：trim 名字，允许空；置 submitting
- `runCmdHost(cli, hostGen, opts)`：类型断言 `containerCreator`，30s 超时
- `handleRunResult`：stale hostGen 丢弃；失败 → `inlineErr` + submitting=false（表单保留）；成功 → close + toast + 切 `resContainers` + `highlightContainerID = summary.ID` + 刷新
- **高亮**：App 新增 `highlightContainerID string`；容器列表渲染时把 cursor 定位到该容器（一次消费后清空）

**验收：** `go build ./...` + `go test ./internal/model/` 全过。

## T3 测试

**Files:**
- Create: `internal/ui/keys_run_test.go`
- Create: `internal/model/run_form_test.go`

**覆盖：**
- keys：Run 默认 `r`、`run` 覆盖生效、与同 tab 其他键不冲突
- model：打开表单 / esc 取消 / 空名提交 / 失败保留表单并回显 / 成功切 tab 并高亮 / 输入态独占（q、s、d 不穿透）/ stale hostGen 丢弃 / 非 Images tab 按 r 不打开表单

## T4 文档

- `README.md`：功能列表 + 键位表加 `r` 运行镜像
- `DOCKTUI_PLAN.md`：第 18 节追加本次变更清单

## 总验收

```
gofmt -l .          # 无输出
go vet ./...        # 通过
go test ./...       # 全 ok
go test -race ./... # 全 ok
golangci-lint run ./...  # 0 issues
make build          # 产出 bin/dockertui
```
