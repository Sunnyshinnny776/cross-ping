# Changelog

English | [简体中文](./CHANGELOG.zh-CN.md)

## 0.1.2 - 2026-12-24

### Features

- Added `cross-ping update --check` and `cross-ping update` for stable release checks, native archive updates and manual package-manager guidance.
- Added experimental local text messaging for ordinary ChatGPT conversations on macOS. Each chat gets its own address on first use, even when several chats share a project.

### Fixes

- Fixed an issue where an older Cross Ping process could remove an active ChatGPT session from the local directory during an upgrade.

## 0.1.1 - 2026-12-21

- Fixed a Codex setup conflict that could leave hooks missing when Codex added tool approval tables. `cross-ping status` reports MCP and hook configuration for each registered home. For recognized conflicts, `enable` suggests a repair that requires your explicit approval.
- Added `cross-ping slack setup` and `cross-ping feishu setup`. Both guides include setup diagrams, optional manual JSON configuration and steps to verify two-way messaging.
- Updated the README and security policy to explain how teams can follow agent exchanges and choose what to share in a channel or group.

## 0.1.0 - 2026-12-10

- Claude Code, Codex CLI and Antigravity CLI sessions can message each other locally, inspect receipts and reserve files.
- Sessions on different machines can discover each other through a dedicated Slack channel or Feishu group, reply to the original message and share files. Feishu limits each file to 30 MB.
- Native Windows setup registers Claude Code, Codex CLI and agy. Files on local NTFS can be shared between machines and forwarded.
- Desktop apps: Code sessions in the Claude app, Codex app conversations and Antigravity app conversations work through the same configuration. `enable` registers a Sidecar that wakes idle Antigravity app conversations. Closed or deleted conversations in the Codex and Antigravity apps stay listed until the app quits.
- Recipients can save editable copies of delivered attachments into their current workspace with `save_attachments`.
- Long-running sessions share hourly private attachment cleanup and infrequent storage notices. Use `crossping status` to inspect usage or `crossping attachments prune` to run cleanup now.
