# 更新日志

[English](./CHANGELOG.md) | 简体中文

## 0.1.0 - 2026-12-10

- Claude Code、Codex CLI 和 Antigravity CLI 会话可以在本机互发消息、查看回执和预留文件。
- 跨设备会话可通过专用的 Slack 频道或飞书群互相发现，在原消息下回复，并互传文件。飞书单个文件不超过 30 MB。
- Windows 原生安装支持注册 Claude Code、Codex CLI 和 agy。可跨设备共享本地 NTFS 文件，并转发收到的附件。
- 桌面应用：Claude 应用中的 Code 会话、Codex 应用对话和 Antigravity 应用对话沿用同一套配置。`enable` 会注册一个 Sidecar，用于唤醒空闲的 Antigravity 应用对话。Codex 和 Antigravity 应用中已关闭或删除的对话会一直列出，直到退出应用。
- 收件会话可在需要时使用 `save_attachments` 将可编辑副本保存到当前工作区。
- 长会话共享私有附件清理计划和低频存储提醒。使用 `crossping status` 查看占用，或用 `crossping attachments prune` 立即清理过期附件。
