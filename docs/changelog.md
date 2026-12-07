---
title: 更新日志
description: DevBox 的版本与能力变更记录。
---

# 更新日志

## 2026-11-27

### 新增

- DevBox 发布：华为云云端隔离沙箱，程序在本地或应用服务器运行，命令与文件操作发生在远端沙箱内。
- Python SDK（`devbox-sdk`，Python 3.10+，同步 API 与 `AsyncSandbox`）。
- JavaScript / TypeScript SDK（`devbox-js-sdk`，Node.js 20.18.1+，Promise / async 风格）。
- CLI：单文件二进制、中英双语，支持 Linux / Windows、x86-64 / ARM64。
- Agent Skill：面向 AI Agent 的技能包，把沙箱能力变成对话中可直接调用的动作。
- 生态兼容 E2B，已有调用方式可迁移，见 [E2B 兼容说明](./api/sandboxes.md#e2b)。

### 核心能力

- **全生命周期**：创建 / 连接 / 暂停 / 恢复 / 删除；TTL 10–86400 秒，`set_timeout` 重设、`refresh` 只延不累加。
- **暂停即快照**：内存与磁盘一起保存，恢复后仍是同一个沙箱，文件与未结束的进程都在；超时支持自动转为暂停。
- **命令与进程**：前台、后台、实时流式输出、stdin、信号、进程重连与列表。
- **文件系统**：读写、上传下载、目录监听、批量 stat / 移动 / 删除。
- **交互式终端**：完整 PTY，`start` / `connect` / `resize`，本地终端直连沙箱 shell。
- **Git 工作流**：clone / status / checkout / add / commit / pull / push / config。
- **运行时可观测**：Manager 归档的历史资源指标，SDK `sandbox.get_metrics()` / `getMetrics()`，CLI `devbox sandbox metrics`（别名 `sbx mt`）。
- **双平面鉴权**：管理面 `X-API-Key`，数据面短时 `connectToken`；SDK 不持久化凭证，也不随重定向外发。
