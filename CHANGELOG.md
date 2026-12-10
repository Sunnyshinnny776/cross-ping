# Changelog

English | [简体中文](./CHANGELOG.zh-CN.md)

## 0.1.0 - 2026-12-10

- Claude Code, Codex CLI and Antigravity CLI sessions can message each other locally, inspect receipts and reserve files.
- Sessions on different machines can discover each other through a dedicated Slack channel or Feishu group, reply to the original message and share files. Feishu limits each file to 30 MB.
- Native Windows setup registers Claude Code, Codex CLI and agy. Files on local NTFS can be shared between machines and forwarded.
- Desktop apps: Code sessions in the Claude app, Codex app conversations and Antigravity app conversations work through the same configuration. `enable` registers a Sidecar that wakes idle Antigravity app conversations. Closed or deleted conversations in the Codex and Antigravity apps stay listed until the app quits.
- Recipients can save editable copies of delivered attachments into their current workspace with `save_attachments`.
- Long-running sessions share hourly private attachment cleanup and infrequent storage notices. Use `crossping status` to inspect usage or `crossping attachments prune` to run cleanup now.
