# devbox vs e2b：create / pause / resume / connect 差异对照

> 状态：调研对照稿 v1.0（2026-12-08）
> 证据基线：devbox（devspace-devbox `dev` 分支源码 + devbox-infra wire 契约）；e2b（本地 e2b@2.66.0 d.ts + e2b CLI 2.26.0）
> 用途：逐项评估是否向 e2b 靠拢；结论见文末汇总

---

## 一、SDK 层（核心差异区）

### 1. create

| 能力 | e2b | devbox | 差异评估 |
|---|---|---|---|
| template / envs / metadata / timeout | ✅ | ✅ | 对齐 |
| idempotencyKey / idempotency_key | ✅（PR#1978） | ✅ | 对齐 |
| **timeout 单位** | **毫秒**（timeoutMs） | **秒**（timeout=300） | ⚠️ 已知差异，向后不兼容才能改，不建议动 |
| **cpuCount / memoryMB**（起秒规格） | ✅ `cpuCount?: number; memoryMB?: number` | ❌ 无（wire 里 CPUCount 字段被后端 `UnsupportedOption()` 拒绝） | **依赖后端**——infra 未支持可变规格，SDK 无从加 |
| **lifecycle.onTimeout 对象形态** `{action:'pause', mode}` | ✅ 判别联合：`'pause' \| 'kill' \| {action:'pause', mode?: 'full'\|'filesystem', keepMemory?}` | ❌ 仅字符串 `onTimeout: 'kill'\|'pause'` | devbox 后端有 `autoPauseMemory` wire 字段，SDK 未透出 `mode`。**可低成本补齐**（SDK 层映射 `mode:'filesystem'` → wire `autoPauseMemory:false`） |
| keepMemory（deprecated 别名） | ✅ 标记 deprecated 保留 | ❌ | 别名不值得加 |
| mcp / iam / volumeMounts / allowInternetAccess / secure | ✅ | ❌（network 仅 allowPublicTraffic） | e2b 特性面大；devbox 后端已显式拒绝 iam/mcp，**不建议铺** |
| lifecycle.autoResume | ✅ boolean | ✅（wire 里是 `{enabled:bool}` 对象） | 语义一致，形状不同——e2b 的后端限制模式 devbox 已在 wire 层有对应实现 |

### 2. pause

| 能力 | e2b | devbox | 差异评估 |
|---|---|---|---|
| mode: 'full'/'filesystem' | ✅（wire `memory: false`） | ✅ `mode: Literal['full','filesystem']`，wire 同样 `memory:false` | **完全对齐** |
| keepMemory（deprecated） | ✅ 别名保留 | ❌ | 不值得加（新 API 无历史包袱） |
| **strict**（envd 无响应时拒绝暂停，503+保持运行） | ✅ `strict?: boolean`（wire `requireHealthyGuest`） | ❌ 后端 wire 只有 `Memory *bool`，**没有 requireHealthyGuest 字段** | 真实差异：e2b 的运维安全阀。devbox 暂无 envdUnresponsiveAtPause 概念，需后端先支持才有意义 |
| 返回值 | Promise\<boolean\>（false=已暂停） | void / None | 小差异，不值得对齐 |

### 3. resume / connect（含静态 `Sandbox.connect`）

| 能力 | e2b | devbox | 差异评估 |
|---|---|---|---|
| onResume: 'restore'/'reboot' | ✅ | ✅（wire `memory:false`） | 对齐 |
| **onResume 对象形态** `{action, memoryMB?, cpuCount?}`（恢复时改配额） | ✅ `SandboxOnResumeOptions`，wire `memoryMB/cpuCount`（2026-11-25 加入） | ❌ devbox wire `ConnectSandbox` 只有 `timeout/resume/memory/autoPause` | **依赖后端**——同 create 的规格问题，SDK 无法单独补 |
| **connect 上的 timeoutMs** | ✅ 可带 | ✅（秒） | 对齐（单位不同） |
| **独立 resume 端点** | ✅ wire 有 `POST /sandboxes/{id}/resume`（标记 @deprecated，功能并入 connect） | ✅ 有 resume 方法 + 独立端点 | 对齐；e2b 正把 resume 淡化合并进 connect，devbox 保持双入口没问题 |
| 静态 connect(sandboxId, opts) | ✅ | ✅（JS `connect(sandboxId, options)`；Py `connect(sandbox_id,...)`） | 对齐 |
| connect 专属配置（apiHeaders/domain/retries 等连接项） | ✅ ConnectionOpts 全量可传 | ✅ per-call 配置参数（api_key/api_url/headers...） | 形状不同但等价，无需动 |

### 4. 错误/重试层（前一轮已对齐）

重试曲线（3 次、100ms→10s、60s 预算、Should-Retry 权威）已在 cb442e1 对齐。剩余差异：e2b 有 `GuestUnresponsiveError` 专用异常类（提示用户改用 `onResume:'reboot'`），devbox 用通用错误码——与 strict 同根，后端支持前不必加。

## 二、CLI 层（差异很小）

| 命令 | devbox 旗标 | e2b 旗标 | 评估 |
|---|---|---|---|
| create | -t/-m/-b/--lifecycle.ontimeout/--lifecycle.autoresume/--network.allow-public-traffic/-d + 会话旗标（-c/-e/-u） | -d/--lifecycle.ontimeout/--lifecycle.autoresume/--timeout/-u/-c/-e | 基本同构。devbox 多 `-m/--metadata`、`-b/--build-id`（合理自有特性）；两者都没有 pause `mode`、onResume、幂等 key |
| pause | 无旗标，body=null | 无旗标 | **一致**（e2b CLI 同样不透出 mode/strict） |
| resume | **-t/--timeout** | **无旗标** | 唯一实质差异：devbox 允许 CLI 恢复时改 timeout。合理保留（e2b CLI 恰好偏保守），删了反而损失功能 |
| connect | -t/--timeout + 会话旗标 | 仅会话旗标 -u/-c/-e | 同上：devbox 的 -t 是超集，无对齐损失 |

CLI 结论：**不需要任何改动**。e2b CLI 本来就比 SDK 暴露面窄（幂等 key、mode、onResume 全都不透出），devbox CLI 的超集旗标（-m/-b/-t）都是自己后端支持的功能。

## 三、汇总：值得做 / 不值得做

**不必动（已对齐）**：pause mode、onResume 字符串形态、幂等 key、重试协议、CLI 四命令结构。

**低成本可对齐（纯 SDK 改动，后端 wire 已支持）**：
1. `lifecycle.onTimeout` 接受对象形态 `{action:'pause', mode:'full'|'filesystem'}` → 映射 wire `autoPauseMemory`。补齐后与 e2b 的判别联合类型完全同形。

**依赖后端、暂不做（建议记录到 backlog）**：
2. create/resume 的 `cpuCount`+`memoryMB`（e2b 2026-08-20/11-25 分两批上的规格参数）——devbox-infra 的 CPUCount 目前是 `UnsupportedOption()`。
3. pause `strict` / `GuestUnresponsiveError`——需要 infra 增加 `requireHealthyGuest` 和 envd 健康标记。

**明确不建议**：keepMemory/secure 等 deprecated 别名、timeout 秒→毫秒（破坏性）、e2b 的 mcp/iam/volumeMounts 大特性面、pause 返回 boolean、CLI 增删旗标。

## 附 1：onTimeout 的 SDK 入参 → wire 映射（e2b 2.66.0 index.js 6752 行起逐行核得）

e2b wire 上**没有 lifecycle/onTimeout 对象**——SDK 把对象形态拆平成 3 个平铺字段：`autoPause?: boolean`、`autoPauseMemory?: boolean`（default true）、`autoResume?: {enabled: boolean}`。

| SDK 入参 | wire `autoPause` | wire `autoPauseMemory` | wire `autoResume` |
|---|---|---|---|
| `{action:'pause', mode:'full'}` | `true` | `true` | — |
| `{action:'pause', mode:'filesystem'}` | `true` | `false` | —（SDK 禁止与 autoResume 同传） |
| `{action:'pause', keepMemory:true/false}` | `true` | 同 keepMemory 值 | — |
| `{action:'pause'}`（无 mode） | `true` | **缺席**（服务端默认 true=full） | — |
| `{action:'kill'}` | `false` | **缺席** | — |
| `'pause'`（字符串） | `true` | **缺席** | — |
| `'kill'`（字符串） | `false` | **缺席** | — |
| 未配置 | **缺席** | 缺席 | `{enabled:...}` 或缺席 |

- 字符串与"无 mode 对象"等价；mode 才是决定 `autoPauseMemory` 的唯一来源。
- SDK 本地校验（零网络）：action 值域、mode 仅限 pause、mode/keepMemory 互斥、autoResume 仅限 pause、filesystem+autoResume 禁止。
- **e2b CLI 只传字符串**（`--lifecycle.ontimeout` 单值旗标表达不了对象），mode 在 CLI 侧缺席、吃服务端默认——与 devbox CLI 现状一致。

**devbox 侧**：wire 契约（infra routes.go `NewSandbox`）已有完全同构的三字段（`AutoPause`/`AutoResume{enabled}`/`AutoPauseMemory`），SDK `_create_body` 已映射前两个，只欠 `autoPauseMemory` 从未发送（无 mode 入参）。补 onTimeout 对象形态 = 纯 SDK 改动，wire 零改动。

## 附 2：发现的一个 wire 细节

devbox SDK `_create_body` 同时发 `autoPause`+`autoResume`+`lifecycle` 三份冗余字段（e2b 只发一份 `lifecycle` 对象），这是 devbox wire 的历史形态，幂等指纹把三份都算进去，语义不冲突，无需清理——但如果做第 1 条 onTimeout 对象形态时顺手把 body 归一到 `lifecycle` 单字段，后端 create.go 已经同时解析两边，是安全的。

---

**一句话结论**：只有第 1 条（onTimeout 对象形态）是"现在就能做且值得"的，其余要么已对齐，要么卡在后端能力，要么是刻意不抄的历史包袱。
