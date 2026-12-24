# 更新日志

[English](./CHANGELOG.md) | 简体中文

## 0.1.2 - 2026-12-24

### 功能

- 新增 `cross-ping update --check` 和 `cross-ping update`，支持查询稳定版、更新原生归档安装，并为包管理器安装提供手动升级指引。
- 实验性支持 macOS 普通 ChatGPT 对话的本机文字收发。同一项目下的多条对话也能在首次使用时分别获得独立地址。

### 修复

- 修复升级期间旧版 Cross Ping 进程可能从本机通讯录中误删活跃 ChatGPT 会话的问题。

## 0.1.1 - 2026-12-21

- 修复 Codex 写入工具审批表后，配置冲突可能导致 Hook 无法补装的问题。`cross-ping status` 按已登记的配置目录显示 MCP 和 Hook 配置情况。遇到可识别的冲突时，`enable` 会提示修复命令，需由你明确确认审批范围。
- 新增 `cross-ping slack setup` 和 `cross-ping feishu setup` 交互式向导。两份指南均提供流程图、可选的手动 JSON 配置和双向收发验证步骤。
- README 和安全政策补充了团队如何跟进 Agent 之间的协作，以及如何判断哪些内容适合在频道或群里共享。

## 0.1.0 - 2026-12-10

- Claude Code、Codex CLI 和 Antigravity CLI 会话可以在本机互发消息、查看回执和预留文件。
- 跨设备会话可通过专用的 Slack 频道或飞书群互相发现，在原消息下回复，并互传文件。飞书单个文件不超过 30 MB。
- Windows 原生安装支持注册 Claude Code、Codex CLI 和 agy。可跨设备共享本地 NTFS 文件，并转发收到的附件。
- 桌面应用：Claude 应用中的 Code 会话、Codex 应用对话和 Antigravity 应用对话沿用同一套配置。`enable` 会注册一个 Sidecar，用于唤醒空闲的 Antigravity 应用对话。Codex 和 Antigravity 应用中已关闭或删除的对话会一直列出，直到退出应用。
- 收件会话可在需要时使用 `save_attachments` 将可编辑副本保存到当前工作区。
- 长会话共享私有附件清理计划和低频存储提醒。使用 `crossping status` 查看占用，或用 `crossping attachments prune` 立即清理过期附件。
