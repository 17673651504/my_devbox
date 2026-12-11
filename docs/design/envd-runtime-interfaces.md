# envd 运行时接口适配设计（/health、/metrics、/envs）——双方案

> 状态：设计稿 v1.2（2026-12-01）
> 范围：envd 数据面三个运行时接口在 **SDK（Python/JS）、CLI、Skill** 三层的适配
> 参考：`docs/design/sandbox-metrics详细设计.md`（后端视角）、e2b SDK 2.66.0 实际行为（反编译核实）
> 用途：测试串讲功能实现与验收要点；含两套候选方案（A：全暴露，B：对齐 e2b），供评审后择一实施
> **已实施（2026-12-01）**：方案 C——SDK 侧按方案 B 的 health 部分落地（`isRunning`/`is_running` 改 envd 探活、`envd.health` 收为内部 `probe`），CLI 保持 `sbx mt` 不加命令；详见 §11
> **更新（2026-12-06，取代上一条）**：按 sandbox-metrics 详细设计 §6/§7，envd 实时三方法
> （`envd.get_metrics`/`health`/`get_envs`）整体从公开 API 移除，与 e2b 公开面对齐；
> `/health` 仅保留为 SDK 内部错误分类探针并注入数据面 transport（404/502 判定沙箱已消失）；
> 历史指标统一走 `sandbox.get_metrics()` / `getMetrics()`；CLI 仍只保留 `sbx mt`。

---

## 1. 背景与目标

envd（沙箱内数据面服务）暴露三个运行时 HTTP 接口，供客户端探活、取实时资源采样、读运行时环境变量：

| 接口 | 方法 | 用途 |
|---|---|---|
| `/health` | GET | 探活 + 版本握手 |
| `/metrics` | GET | 一次实时资源采样（CPU/内存/磁盘/hotplug/OOM） |
| `/envs` | GET | 当前合并后的运行时环境变量 |

三层的适配范围：**SDK（Python/JS）**、**CLI**、**Skill（AI 代理文档）**。Manager 历史指标（`GET /sandboxes/{id}/metrics`，已由 `sbx mt` / `get_metrics` 覆盖）不属于本篇，见 sandbox-metrics详细设计。

---

## 2. 接口协议（envd 后端行为，代码已实现）

三个接口均走数据面（`envdUrl`），鉴权为 `Cookie: relay_token=<connectToken>`（SDK 自动携带）。

### 2.1 GET /health

- 响应：**204 No Content**，头 `X-Envd-Version: <版本>`（无响应体）
- 路径无 `/envd` 前缀（SDK 探活直接命中）
- 实现：`envd/internal/api/server.go` 的 `handleHealth` 只写版本头

### 2.2 GET /metrics

- 响应：200 + JSON 实时采样，`Cache-Control: no-store`
- 字段（`host.Metrics`，即 e2b 兼容字段集）：

| 字段 | 类型 | 含义 |
|---|---|---|
| `ts` | int64 | guest UTC Unix 秒 |
| `cpu_count` | uint32 | 在线 CPU 数 |
| `cpu_possible` | uint32 | guest 可上线 CPU 数 |
| `cpu_target` | uint32 | 最近 /init 请求的目标在线数（0=未设置） |
| `cpu_target_attempts` | uint32 | 当前 target 收敛尝试次数 |
| `cpu_write_pending_ms` | uint64 | hotplug 写入滞留时长（持续增长 = 卡住） |
| `cpu_used_pct` | float32 | CPU 使用率（2 位小数） |
| `mem_total` / `mem_used` | uint64 | 内存字节（used = Total-Available 口径） |
| `mem_cache` | uint64 | page cache 字节 |
| `disk_total` / `disk_used` | uint64 | 根文件系统字节（used = Total-BAvail） |
| `oom_kills` | *[]OOMKill | 最近 32 次 kernel OOM kill（按 seq 升序；缺省=未知） |

- 采集源：CPU `/proc/stat`、内存 `/proc/meminfo`、磁盘 `statfs("/")`、OOM `/dev/kmsg` watcher、hotplug sysfs + CPU manager

### 2.3 GET /envs

- 响应：200 + JSON 字符串 map（`Cache-Control: no-store`）
- 内容：沙箱创建时的 `envVars` **加上** envd 注入的两个键：`DEVBOX_ID`（沙箱 ID）、`DEVBOX_TEMPLATE_ID`（模板 ID）
- 读锁下拷贝，避免与 `/init` 写入竞争

---

## 3. e2b 对齐基线（反编译核实的客观事实）

| 能力 | e2b JS SDK 2.66 实际行为 |
|---|---|
| `/health` | **不暴露用户 API**——仅内部错误分类探针（请求失败时区分"沙箱被杀" vs "网络不可达"，超时 5s） |
| `/metrics`（envd 实时） | `sandbox.getMetrics()` **转发 Manager 历史接口**（非直连 envd），带 envd 版本门槛（<0.1.5 抛 TemplateError，<0.2.4 警告无磁盘指标）；debug 模式返回 [] |
| `/envs` | **JS SDK 完全未暴露**（bundle 内 0 次出现） |
| CLI | 无上述任何命令 |
| wire 层 | 三个端点都存在（envd 后端真实提供），e2b 只是客户端没接 |

**关键结论**：e2b 是"后端有能力、客户端全没接"。两套方案的分歧不在后端（后端已实现且不变），而在**客户端暴露多少**。

---

## 4. 共同部分（两套方案一致）

### 4.1 SDK 现状（两套方案均不改代码）

| 接口 | Python | JS | wire |
|---|---|---|---|
| health | `sandbox.envd.health()` 返回 `X-Envd-Version` | `sandbox.envd.health()` | GET /health |
| metrics 实时 | `sandbox.envd.get_metrics()` 返回 `EnvdMetrics` | `sandbox.envd.getMetrics()` | GET /metrics |
| envs | `sandbox.envd.get_envs()` 返回 map | `sandbox.envd.getEnvs()` | GET /envs |

差异点（仅方案 A 会动，方案 B 保持）：`EnvdMetrics` 建模了全部字段（含 hotplug 状态与 oom_kills）——对齐 e2b 的话需要精简输出模型（见 §6）。

### 4.2 错误场景矩阵（两套方案共用，测试验收核心）

| 场景 | 预期 |
|---|---|
| 沙箱 running，正常调用 | health：版本；envs：map；metrics：采样 |
| 沙箱 paused（无 autoResume） | Manager connect 409 → CLI 非零退出提示 paused；SDK 抛 `ConflictError` |
| 沙箱 paused（autoResume=true） | connect 201 触发恢复 → 正常返回（首次慢） |
| 沙箱已删除/ID 不存在 | Manager 404 → `NotFoundError` |
| envd 未启动/网络断 | 连接级失败 → CLI 提示不可达；SDK health 失败 |
| envd 版本过旧（仅方案 B metrics 相关） | e2b 行为：抛 TemplateError / 警告；方案 B 需定义对应语义 |
| `-f json` 输出 | health/envs/metrics 的单字段/逐行 JSON |

### 4.3 凭证链路（两套方案共用）

CLI 的三个命令都复用 `prepareSandboxRef` 既有链路（Manager connect 拿凭证 → envd 数据面）。副作用（测试必考）：对**暂停沙箱执行会先触发恢复**；对运行中沙箱只延长不缩短期限。

---

## 5. 方案 A：全暴露（推荐）

**思路**：三个接口的三层全部暴露为用户级能力。我们后端真实支持，暴露比 e2b 更完整；e2b 用户拿不到的能力我们有——差异化竞争力。

### 5.1 CLI 新增命令

#### `devbox sbx health <sandboxID>`

```text
$ devbox sbx health <sandboxID>
envd 0.3.0
$ devbox sbx health <sandboxID> -f json
{"envdVersion":"0.3.0"}
```

- 链路：Manager connect → envd GET /health
- 204 + `X-Envd-Version` 头 → 打印版本
- 失败 → 非零退出，stderr 按 §4.2 场景提示

#### `devbox sbx envs <sandboxID>`

```text
$ devbox sbx envs <sandboxID>
DEVBOX_ID=5fcc97c0-...
DEVBOX_TEMPLATE_ID=tpl-devbox-base-test
PATH=/usr/local/bin:...
$ devbox sbx envs <sandboxID> -f json
{"DEVBOX_ID":"...","DEVBOX_TEMPLATE_ID":"...","PATH":"..."}
```

- pretty 按 key 字典序输出 `KEY=VALUE`；json 原样输出 map
- **不脱敏**（用户查自己的沙箱；文档提醒勿外贴输出）

#### `devbox sbx metrics`（实时，新增；与历史 `sbx mt` 并存）

```text
$ devbox sbx metrics <sandboxID>
ts=2026-12-01T12:07:40Z cpu=0.2%/2cores mem=58/473MiB disk=1590/22064MiB
$ devbox sbx metrics <sandboxID> -f json
{"ts":"...","cpu_count":2,"cpu_used_pct":0.2,...,"oom_kills":null}
```

- 直连 envd GET /metrics（单次快照），输出全字段
- 与 `sbx mt`（Manager 历史 + follow 流式）语义互补：实时单点 vs 历史+跟随

#### 注册与实现要点

- 三个命令复用 `prepareSandboxRef` + 新增 `envdClient()` 辅助（由 connect 凭证构造 envd HTTP 客户端）
- i18n：新增 Short 文案与错误消息（中英）
- 遵循 dev 新约定：Use 无别名语法（`root_test`）、`new()` 替代 P* 辅助、`-f` 缩写归属（health/envs 无缩写需求，mt 的 `-f` 已被 follow 占用，metrics 实时的 json 用 `--format json` 长格式）

### 5.2 SDK（无改动，接口表确认）

py/js 已全暴露（§4.1）。可选增强（非必须）：`EnvdMetrics` 模型已完整，无需精简。

### 5.3 Skill 文档更新

`docs/skill/index.md`：

1. 能力表加一行：**运行时诊断 | CLI / SDK | envd 健康探活（`sbx health`）、实时指标（`sbx metrics`）、历史序列（`sbx mt`）、环境变量（`sbx envs`）**
2. 示例新增："看看沙箱实时 CPU/内存" → `sbx metrics`；"看沙箱环境变量" → `sbx envs`
3. 约束表补充：paused 沙箱执行诊断命令会先触发恢复（autoResume=true 时）

### 5.4 方案 A 工作量

| 项 | 工作量 |
|---|---|
| CLI 三命令 + envd 客户端辅助 + i18n | 中（约 300 行 + 测试） |
| SDK | 无 |
| skill 文档 | 小 |
| 测试 | health/envs 的 mock + 三种错误路径 |

---

## 6. 方案 B：对齐 e2b（最小暴露面）

**思路**：客户端行为与 e2b 逐项对齐——SDK 只保留 metrics（且语义改为 Manager 历史）、health 收回为内部探针、envs 不暴露；CLI 不新增任何命令。

### 6.1 SDK 改动

| 现有接口 | 处理 | 对齐理由 |
|---|---|---|
| `envd.health()` | **降级为内部辅助**：从公开 API 移除（或标记 deprecated），仅保留 SDK 内部错误分类探针使用 | e2b 未暴露用户级 health |
| `envd.get_metrics()` / `getMetrics()` | **语义改造**：从"直连 envd 实时"改为"转发 Manager 历史接口"（即现有 `get_metrics` Manager 版本合并进 envd 命名空间），并引入 **envd 版本门槛**（<0.1.5 抛错、<0.2.4 警告无磁盘）——完整复刻 e2b 的 `sandbox.getMetrics` 行为 | e2b 的实时即最近历史 |
| `envd.get_envs()` / `getEnvs()` | **移除**（公开 API 删除；内部无用途） | e2b 未暴露 |

**破坏性变更评估**：
- `get_envs/getEnvs` 删除 = 公开 API 破坏性移除（需发 minor+1 或与产品确认；skill 现有"运行时诊断"能力表同步删行）
- `get_metrics` 语义变化 = 行为破坏性变更（返回字段从全字段变为 e2b 8 字段：`timestamp/cpuUsedPct/cpuCount/memUsed/memTotal/memCache/diskUsed/diskTotal`，丢失 hotplug 状态与 oom_kills）
- `health` 移除影响 README 示例与 skill 文档

### 6.2 CLI 改动

**零新增命令**。`sbx mt`（Manager 历史 + follow）保持现状——e2b CLI 的 `sbx metrics` 同为 Manager 历史，已对齐。

### 6.3 Skill 文档更新

- 能力表"运行时诊断"行删去 envs 与健康探活，改为：**运行时诊断 | CLI / SDK | 历史指标序列（`sbx mt`）、`get_metrics`（Manager 历史）**
- 示例与约束表同步删 envs/health 相关内容

### 6.4 方案 B 工作量

| 项 | 工作量 |
|---|---|
| SDK get_metrics 语义改造 + 版本门槛 | 中（含 py/js 两侧 + 测试重写） |
| get_envs / health 移除 + 文档清理 | 小-中（API 破坏性变更流程） |
| CLI | 无 |
| skill 文档 | 小 |

---

## 7. 方案对比与推荐

| 维度 | 方案 A（全暴露） | 方案 B（对齐 e2b） |
|---|---|---|
| 功能面 | 三层 × 三接口全通 | SDK 仅 metrics；CLI 仅 `sbx mt` |
| 破坏性变更 | 无 | 有（删 get_envs、改 get_metrics 语义） |
| 与 e2b 差异 | 客户端超集（后端同源） | 逐项一致 |
| 用户价值 | 探活/环境变量/实时采样开箱即用 | 需要时走裸 HTTP 或自己封装 |
| 工作量 | 中（纯新增） | 中（改造 + 移除 + 兼容沟通） |
| 风险 | 低（不动既有 API） | 中（删公开 API 需评审） |

**推荐**：方案 A。理由：后端三个接口已实现且稳定；方案 B 需要做公开 API 破坏性移除与语义改造，成本花在"砍功能"上；方案 A 是纯增量，且 health/envs 是运维与调试的高频刚需（探活、查注入变量）。

---

## 8. 错误场景矩阵（两套方案共用，测试串讲核心）

| 场景 | 预期 |
|---|---|
| 沙箱 running，正常调用 | health：版本；envs：map；metrics：采样 |
| 沙箱 paused（无 autoResume） | Manager connect 409 → CLI 非零退出提示 paused；SDK 抛 `ConflictError` |
| 沙箱 paused（autoResume=true） | connect 201 触发恢复 → 正常返回（首次慢，需等待） |
| 沙箱已删除/ID 不存在 | Manager 404 → `NotFoundError` |
| envd 未启动/网络断 | 连接级失败 → CLI 提示不可达；SDK health 失败 |
| 沙箱刚创建，envd 未就绪 | 探活窗口内可能失败，重试后成功 |
| `-f json` 输出 | health：`{"envdVersion":"..."}`；envs：JSON map；metrics：逐行 JSON |
| 新命令命名 | 遵循 Use 无别名约定（root_test）与 i18n 中英文案 |

---

## 9. 测试 Checklist（按层）

### SDK（回归）
- [ ] py/js `envd.health()` 对 running 沙箱返回非空版本串
- [ ] py/js `envd.get_metrics()` 字段断言：cpu_used_pct ∈ [0,100]、mem_used ≤ mem_total、oom_kills 缺省或列表
- [ ] py/js `envd.get_envs()` 含 `DEVBOX_ID` == sandbox_id、`DEVBOX_TEMPLATE_ID` == 模板 ID
- [ ] 异步版本与同步结构一致（py AsyncEnvd）
- [ ] paused 沙箱抛 `ConflictError`
- [ ] （仅方案 B）get_metrics 版本门槛：envd <0.1.5 抛错、<0.2.4 警告、≥0.2.4 正常

### CLI（仅方案 A）
- [ ] `sbx health <id>` 打印版本；`-f json` 输出单字段对象
- [ ] `sbx envs <id>` 按 key 排序输出；`-f json` 输出原 map
- [ ] `sbx metrics <id>` 输出实时单点全字段；`-f json` 逐行 JSON
- [ ] 不可达/暂停/不存在三种错误路径的退出码与 stderr 文案
- [ ] `sbx mt --follow` 无新数据不输出；沙箱关闭后打印停止提示并退出
- [ ] 新命令遵循 Use 无别名语法约定（root_test）与 i18n 中英文案

### Skill（文档验收）
- [ ] 能力表含"运行时诊断"行（按所选方案措辞）
- [ ] 示例可跑通：自然语言 → 命令选择正确
- [ ] 约束表说明 paused 沙箱的自动恢复副作用

---

## 10. 错误分类探针（两套方案共同增强项，e2b 对齐）### 10.1 背景与 e2b 基线

e2b 把 `/health` 的核心价值放在**内部错误分类**：当数据面请求失败且无法区分原因时（连接失败、503 不确定型），SDK 自动对 `/health` 发一次 5 秒超时的探测，把模糊的失败翻译成用户能决策的错误（"被杀了请重建" vs "网络问题可重试"）。我们 SDK 现状：重试耗尽后统一抛 `ServiceUnavailableError`，用户无法区分沙箱被杀与网络抖动——需补齐。

**e2b 挂点全景（反编译逐处定位，42 处引用）**：

| 层 | 内容 |
|---|---|
| 核心实现（1 处） | `checkSandboxHealth(envdApi)`：`GET /health` + `AbortSignal.timeout(5000)`，按响应三分类 |
| 绑定层（6 个 SDK 类） | `Filesystem`、`Commands`、`Pty`、`CommandHandle`、`CommandInputHandle`、`WatchHandle`——构造时绑定 `this.checkHealth = () => checkSandboxHealth(this.envdApi)` |
| 调用层（约 40 处 catch） | 两类包装：ConnectRPC 调用走 `handleRpcErrorWithHealthCheck(e, this.checkHealth)`；REST fetch 走 `handleEnvdApiFetchError(e, this.checkHealth)` |
| 覆盖方法 | Files：read/write/makeDir/rename/remove/exists/getInfo/watchDir；Commands：start/connect/sendStdin/closeStdin/kill/list；Pty：create/connect/resize/sendInput/kill；流式句柄迭代与输入流失败 |

**明确不挂的边界（关键设计约束）**：

| 调用 | 为什么不挂 |
|---|---|
| Manager 控制面（`/sandboxes/*`、templates、auth） | 404/409 语义已明确（不存在/状态冲突），无需二次探测 |
| CLI 命令代码 | e2b CLI 只 `console.error(e); exit(1)`——错误到达时已被 SDK 探针分类 |
| 探针自身 | 失败不递归触发探针 |

### 10.2 三分类语义

```
数据面请求失败（重试耗尽 / 503 不确定型）
  ↓ 自动探测 GET /health（5s 超时，用户无感知）
  ├─ 探测 404 / 网关确认沙箱没了  → 消息附"沙箱已删除或已停止，重试无用，请重建或恢复"
  ├─ 探测成功（204）但原请求失败   → 消息附"沙箱运行中但请求失败（envd 端口或代理问题）"
  └─ 探测也无响应                 → 消息附"沙箱不可达，健康探针亦无响应（网络问题或 envd 未就绪）"
```

约束：
- 探测只改变**错误消息与分类**，不改变错误类型映射规则（404→NotFound、409→Conflict 等仍以 Manager 响应为准）
- 探测失败不得掩盖原始错误；探测自身加防递归开关
- 对 paused 沙箱：探测由 connect 触发恢复后才可能成功，逻辑自然成立，无需特判

### 10.3 我们各层的实现落点

| 层 | 落点 | 说明 |
|---|---|---|
| Python SDK | `_transport.py` 数据面请求路径 | 重试耗尽 / 不确定型 5xx 后触发探针；Manager 请求路径（`/sandboxes`）不挂 |
| JS SDK | `src/internal/transport.ts` 数据面请求路径 | 同上；与 py 行为保持一致 |
| CLI (Go) | `internal/client` 数据面路径（exec/terminal/connect 的 envd 请求） | e2b CLI 复用 JS SDK 所以天然获得；我们是独立 Go 实现，需在客户端层实现同等逻辑 |
| Skill | 文档说明 | 排错示例中提示"不可达错误已自动含探针结论" |

### 10.4 验收要点

- [ ] 数据面调用对已删除沙箱失败 → 错误消息含"已删除/已停止"分类（py/js/CLI 三侧一致）
- [ ] 数据面调用对网络不可达沙箱失败 → 消息含"探针亦无响应"
- [ ] Manager 调用（list/create 等）失败 → 不触发探针（无额外请求）
- [ ] 探针 5s 超时生效，不显著拖慢失败路径（≤ 探针超时上限）
- [ ] 探测失败不覆盖原始错误信息

---

## 11. 已实施记录：checkSandboxHealth 探针（e2b 全对齐，2026-12-01，本地未推送）

**最终决策**：is_running/isRunning **维持 Manager 语义不动**；`envd.health()` 公开 API 保留；探针完全对齐 e2b 实现并**接入数据面错误路径自动触发**（e2b 怎么用我们怎么用）。

### 11.1 对齐核对表

| 维度 | e2b | devbox（本次） |
|---|---|---|
| 命名 | `checkSandboxHealth`（模块私有，无 export） | 同名：py `check_sandbox_health`（snake_case 惯例）/ js `checkSandboxHealth`（internal/ 目录，不进 index.ts） |
| 端点 | envd `GET /health` | 同 |
| 专用超时 | `AbortSignal.timeout(5000)` | py `timeout=HEALTH_PROBE_TIMEOUT_SECONDS (5.0)`；js `AbortSignal.timeout(5_000)` |
| 502 判定 | 裸 `502` 比较 | py `httpx.codes.BAD_GATEWAY` 常量；js `502`（e2b 同款裸数字） |
| 返回 | true / false / undefined / reject | True / False / None / 抛 ServiceUnavailableError（三态同构） |
| 自动触发 | 数据面调用 catch 链（`handleRpcErrorWithHealthCheck` 等） | 数据面 transport `error_probe` 回调（见 11.2） |
| 挂点范围 | 仅数据面类（Files/Commands/Pty/Watch），Manager 调用不挂 | 仅 gateway transport 实例（`error_probe` 参数注入），Manager 控制面 transport 不挂 |

### 11.2 自动触发接线（对齐 e2b 的 catch 挂钩模式）

e2b：`this.checkHealth = () => checkSandboxHealth(this.envdApi)` 构造注入，40 个数据面 catch 使用。
devbox：transport 构造时注入探针回调，`_send`/`#send` 的**最终失败路径**（重试耗尽、错误映射后）自动触发：

**py**：
- `SyncTransport/AsyncTransport.__init__` 新增 `error_probe: Callable[[], bool | None] | None = None`（Async 为 `Awaitable`）
- `_send` 最终失败路径：`mapped` 为 `ServiceUnavailableError` 时调 `error_probe()`，按三分类细化错误消息（探针抛错→附"探针亦无响应"；False→"沙箱已删除或已停止，重建或恢复"；True→"沙箱存活，瞬时问题"；None→消息不变）
- `Sandbox._gateway_transport` 构造 gateway transport 后注入 `error_probe=gateway.check_sandbox_health`（Manager 控制面 transport 不注入）

**js**：
- `Transport` options 新增 `errorProbe?: () => Promise<boolean | undefined>`
- `#send` catch：连接错误（`isConnectionError`）或 502（`DevBoxError.statusCode === 502`）时调 `errorProbe()`，按三分类细化错误（cause 保留原始错误）
- `Sandbox.#gatewayTransport` 构造 gateway Transport 时注入 `errorProbe: () => checkSandboxHealth(this.#gateway)`（模块私有 `checkSandboxHealth` 移至 `internal/transport.ts`，internal/ 目录不进 index.ts——对用户不可见，对齐 e2b 不暴露语义）

**触发条件对齐**：e2b 仅在传输层失败（`isFetchTransportFailure`）+ 不确定 503 触发；devbox 对应"连接错误 + 502"（`ServiceUnavailableError` 映射源），探针专用 5s 超时不拖慢失败路径。

### 11.3 变更文件

| 文件 | 变更 |
|---|---|
| py `_transport.py` | `HEALTH_PROBE_TIMEOUT_SECONDS` 常量、`check_sandbox_health`（sync/async，httpx.codes.BAD_GATEWAY）、`error_probe` 构造参数、`_send` 自动分类 |
| py `sandbox.py` | `_gateway_transport` 注入 `error_probe` |
| py `envd.py` | `_probe` 委托 `check_sandbox_health`（内部） |
| js `internal/transport.ts` | `checkSandboxHealth`（导出于 internal/ 目录）、`errorProbe` option、`#send` 自动分类 |
| js `sandbox.ts` | `#gatewayTransport` 注入 `errorProbe` |
| py/js `is_running`、`envd.health`、examples、CLI | 不动 |

### 11.4 验收要点（同 §10.4）

- [ ] 数据面对已删除/暂停沙箱失败 → 错误消息含"沙箱已删除或已停止"分类（探针 False）
- [ ] 数据面对网络不可达失败 → 消息含"探针亦无响应"（探针抛错）
- [ ] 数据面对沙箱存活但请求失败 → 消息含"沙箱存活，瞬时问题"（探针 True）
- [ ] Manager 控制面调用失败 → 不触发探针（无额外请求）
- [ ] 探针 5s 超时生效，不拖慢失败路径；探测失败不覆盖原始错误（cause 链保留）
## 12. 不做的事（明确排除）

- 不做 envs 脱敏/过滤开关（一期）
- 不做 OOM kill 查询 API（后端设计已排除）
- 不做 OTel collector（后端设计已排除）
- 不改 Manager 历史指标行为（已上线）
