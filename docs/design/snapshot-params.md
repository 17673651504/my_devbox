# 快照参数适配设计（autoPauseMemory / memory / mode）

> 状态：设计稿 v3.0（2026-12-01）
> 需求：`Sandbox.create()` 支持 `autoPauseMemory=false`；`Sandbox.connect()`/`Sandbox.resume()` 支持 `memory=false`；`Sandbox.pause()` 支持 `memory=false, mode="filesystem"`；**CLI、SDK、Skill 三层，暴露原则 = e2b 有就实现、没有就不实现，实现处写清 e2b 的实现逻辑**
> e2b 参照：JS SDK 2.66.0（`index.d.ts`/`index.js` 反编译核实）+ @e2b/cli 2.26.0（`--help` 实测核实）

---

## 1. CLI 适配（按 e2b 暴露现状 → 不实现）

**结论：CLI 四个命令均不新增旗标，与 e2b CLI 保持一致。**

| 命令 | e2b CLI | devbox CLI 决策 |
|---|---|---|
| `create` | 无 autoPauseMemory 旗标 | 不加 `--autopausememory` |
| `connect` | 无 memory 旗标 | 不加 `--memory` |
| `resume` | 无旗标 | 不加 `--memory` |
| `pause` | 无旗标 | 不加 `--memory --mode` |


## 2. SDK 适配（按 e2b 暴露现状 → 实现 isRunning 探活、onResume、pause mode；不实现 autoPauseMemory）

### 2.1 create —— autoPauseMemory：不实现

e2b SDK `SandboxOpts` 无此字段 → devbox `CreateSandboxOptions` / `auto_pause_memory` **移除**（回退已实现代码）。快照策略未来如需暴露，随 e2b SDK 对齐后再加。

### 2.2 connect / resume —— onResume 封装（实现）

e2b 形态（d.ts 核实）：

```typescript
type SandboxOnResume = 'restore' | 'reboot';
type SandboxOnResumeOptions = {
  action?: SandboxOnResume;          // 默认 'restore'
  memoryMB?: number;                  // 恢复时内存大小（e2b 支持，devbox 后端不支持 → 不做）
};
// SandboxConnectOpts:
onResume?: SandboxOnResume | SandboxOnResumeOptions;
```

**devbox 实现**（py/js 同构）：

```typescript
// js
type OnResume = 'restore' | 'reboot';
interface ConnectSandboxOptions {
  timeout?: number;
  onResume?: OnResume;   // 'restore'（默认，恢复内存快照）| 'reboot'（冷启动）
}
```

```python
# py
class ConnectSandboxOptions:
    timeout: int = 300
    on_resume: Literal["restore", "reboot"] | None = None
```

**翻译逻辑**（SDK 内部，对齐 e2b）：

```text
on_resume 缺省 / 'restore' → wire 不发 memory（默认恢复内存快照）
on_resume = 'reboot'       → wire 发送 memory: false
```

### 2.3 pause —— mode 封装（实现，去掉 memory 直传）

e2b 形态（d.ts 核实）：`pause({ mode?: 'full' | 'filesystem' })`；**无 memory 布尔直传**。

**devbox 实现**（py/js 同构）：

```typescript
// js
interface PauseSandboxOptions {
  mode?: 'full' | 'filesystem';   // 默认 'full'
}
```

```python
# py
class PauseSandboxOptions:
    mode: Literal["full", "filesystem"] | None = None
```

**翻译逻辑**（SDK 内部，对齐 e2b）：

```text
mode 缺省 / 'full'       → wire 不发 body（默认完整内存快照）
mode = 'filesystem'      → wire 发送 memory: false
```

## 3. Skill 适配

Skill 文档 `docs/skill/index.md` 的「关键约束」表新增一行，措辞与既有条目风格一致（一行说清参数、效果与限制）：

| 主题         | 约束                                                                                                                               |
| ------------ | ---------------------------------------------------------------------------------------------------------------------------------- |
| 快照类型     | 快照默认完整内存快照；`pause(mode='filesystem')` 只存文件系统，`resume(on_resume='reboot')` / `connect(id, onResume='reboot')` 冷启动恢复（丢失运行中的进程），filesystem 快照不能被网关自动唤醒 |

要点：

- 只写 SDK 已暴露的封装参数（`mode` / `on_resume`）；CLI 无快照旗标，不写 CLI 示例，避免代理生成不存在的命令。
- 行文对齐既有条目：先默认行为（"快照默认完整内存快照"），再参数效果（"只存文件系统""冷启动恢复"），最后限制（"丢失运行中的进程""不能被网关自动唤醒"）。
- 不写 `autoPauseMemory`/`memory` 布尔直传——按 §2.1 它们不暴露，代理不应生成这类代码。

---
