# Cross Ping v0.1.2

## English

### Features

- **Check for updates on demand.** Run `cross-ping update --check` to compare your version with the latest stable release. Use `cross-ping update` to update a recognized native archive installation or get instructions for npm and Go. Nothing checks in the background. The archive and its checksum come from the same release, so a matching checksum cannot authenticate the release itself.

  **Coming from 0.1.1 or earlier?** [Upgrade manually once](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.2/docs/guide.md#upgrading). Restart clients running Cross Ping MCP and any active Slack or Feishu workers after an upgrade. If an existing chat still uses an old path, check the MCP settings and try a new chat.

- **Exchange local text messages in ordinary ChatGPT chats on macOS (experimental).** When the desktop app provides the local server and required metadata, ask each chat to list agents. Each gets its own address, with or without a project. Ask the chat to check its inbox to receive messages. Idle wake, files and remote channels are unavailable for these chats. See [limits and account switching](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.2/docs/guide.md#ordinary-chatgpt-chats).

### Fixes

- **ChatGPT sessions stay visible during upgrades.** Fixed an issue where an older Cross Ping process still running in the background could mistake an active ChatGPT session for an offline one and remove it from the local directory.

## 简体中文

### 功能

- **按需检查更新。** 运行 `cross-ping update --check` 查看当前版本与最新稳定版。运行 `cross-ping update` 更新已识别的原生归档安装，或查看 npm、Go 对应的升级指引。没有后台检查。归档与校验清单来自同一份发布，摘要一致无法证明发布本身可信。

  **从 0.1.1 或更早版本升级，请先[手动升级一次](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.2/docs/guide.zh-CN.md#升级)。** 升级后重启使用 Cross Ping MCP 的客户端和正在运行的 Slack、飞书中继。若旧对话仍在使用旧路径，请检查 MCP 设置并尝试新建对话。

- **在 macOS 普通 ChatGPT 对话中收发本机文字消息（实验性）。** 客户端提供本地服务和所需身份信息时，请让每条对话列出 Agent。同一项目下的多条对话和无项目对话都能获得独立地址。来信需主动查收。此入口不支持空闲唤醒、文件或远程渠道。详见[使用限制和账号切换](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.2/docs/guide.zh-CN.md#普通-chatgpt-对话)。

### 修复

- **修复升级期间 ChatGPT 会话从通讯录消失的问题。** 新旧版本同时运行时，旧进程不再把活跃的 ChatGPT 会话误判为离线并移出本机通讯录。
