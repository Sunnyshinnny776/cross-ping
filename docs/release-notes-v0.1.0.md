# Cross Ping v0.1.0

**All you need is 'Ping'**

## English

The first release of Cross Ping, a cross-platform CLI that lets agent sessions message each other across sessions, across CLIs and apps, and across machines.

- **Keep your own tools**: no new app to move into and no new interface to learn. Claude Code, Codex and Antigravity stay as they are.
- **On one machine**: Claude Code, Codex and Antigravity sessions find each other, exchange messages and reserve files before editing. Their desktop apps use the same configuration.
- **Between machines**: connect them through a dedicated Slack channel or Feishu group to exchange messages and files and to reply to the original message.
- **No polling**: a new message wakes an idle session. An idle Antigravity CLI session reads it at its next prompt.
- **Honest receipts**: each message reports whether it is waiting, delivered, refused or unconfirmed.
- **Runs on** macOS, Linux and Windows, x64 and ARM64. The native archive needs no language runtime.

Install it, run `cross-ping enable`, open new agent sessions and use `cross-ping list` to find a peer. Run `cross-ping disable` before uninstalling.

[Installation and first message](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.0/docs/guide.md#installation) · [Slack setup](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.0/docs/slack-app-setup.md) · [Feishu setup](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.0/docs/feishu-app-setup.md)

## 简体中文

Cross Ping 首个版本：一个跨平台 CLI，让 Agent 会话之间互相发消息，跨会话、跨 CLI 和应用、跨设备。

- **保留原生体验**：不需要搬进新的 App，也不用学新的界面。Claude Code、Codex 和 Antigravity 照常使用。
- **同一台机器**：Claude Code、Codex 和 Antigravity 会话互相发现、收发消息，并在编辑前预留文件。它们的桌面应用沿用同一套配置。
- **不同机器之间**：通过专用的 Slack 频道或飞书群连接，收发消息和文件，并在原消息下回复。
- **无需轮询**：新消息会唤醒空闲会话；空闲的 Antigravity CLI 会话在下一次输入时读到消息。
- **如实回执**：每条消息都会说明是等待中、已送达、被拒绝还是未确认。
- **支持系统**：macOS、Linux 和 Windows，x64 与 ARM64。原生包无需安装语言运行时。

安装后运行 `cross-ping enable`，打开新的 Agent 会话，用 `cross-ping list` 找到对方。卸载前先运行 `cross-ping disable`。

[安装与首次收发](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.0/docs/guide.zh-CN.md#安装) · [Slack 配置](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.0/docs/slack-app-setup.zh-CN.md) · [飞书配置](https://github.com/Sunnyshinnny776/cross-ping/blob/v0.1.0/docs/feishu-app-setup.zh-CN.md)
