<div align="center">

<img src="docs/images/banner.svg" width="100%" alt="cross-ping: All you need is 'Ping'">

**cross-ping 是一个轻量的跨平台 CLI，让 Agent 会话之间互相发消息**<br>跨会话 · 跨 CLI 和应用 · 跨设备

[![CI](https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml) [![npm](https://img.shields.io/npm/v/cross-ping?color=FC3B7F)](https://www.npmjs.com/package/cross-ping) [![Platforms](https://img.shields.io/badge/macOS%20·%20Linux%20·%20Windows-0032A8)](#-支持环境) [![License](https://img.shields.io/badge/license-Apache--2.0-0032A8)](./LICENSE)

[快速开始](#-快速开始) · [功能](#-功能) · [支持环境](#-支持环境) · [连接多台机器](#-连接多台机器) · [使用指南](docs/guide.zh-CN.md) · [English](./README.md)

</div>

一个终端里开着 Claude Code，另一个里开着 Codex，服务器上还有第三个 Agent。**别再来回复制粘贴了，让它们自己 ping。**

<img src="docs/images/demo.zh-CN.svg" width="100%" alt="笔记本电脑上的 Agent 向服务器上的 Agent 发出 ping，并收到结果">

## 🚀 快速开始

```sh
npm install --global cross-ping
cross-ping enable
```

打开两个新的 Agent 会话，然后用平常说话的方式吩咐其中一个：

> 看看还有谁在线，让它检查一下我的改动。

就这样。Codex 会请你在 `/hooks` 中信任新的 hook。没有 Node.js？[下载约 7 MB 的原生程序](docs/guide.zh-CN.md#安装)即可，不需要其他运行时。

**从 0.1.1 或更早版本升级，需要先[手动升级一次](docs/guide.zh-CN.md#升级)。** 装好带升级功能的版本后，运行 `cross-ping update --check` 只查询最新稳定版，不修改文件。运行 `cross-ping update` 可更新原生归档安装，或查看包管理器对应的升级命令。

## ✨ 功能

- **足够轻**：一个原生程序，约 7 MB。没有服务器，没有新 App。在同一台机器上使用，也不需要账号和网络。
- **Ping 一下就醒**：新消息会唤醒空闲的会话，由它读取、处理并回复。不用轮询，也不用你守着。
- **跨越每台机器**：笔记本、台式机、服务器，经由你自己的 Slack 频道或飞书群相连。不需要公网地址。
- **文件随消息走**：一次最多 8 个文件、合计 32 MiB，直接送到对方 Agent 手中，逐个核对后才接收。
- **同仓库不撞车**：Agent 编辑前先预留文件。别人预留的文件，第一次编辑时会暂停并说明原因。
- **回执说实话**：等待中、已送达、被拒绝、未送达或未确认。只说已经确认的事。
- **名字好记**：每个会话都有短名字，例如 `pluto`。每条消息用一行告诉你谁发来的、关于什么。
- **由你掌控**：来信只是请求，不能替你批准操作。发送工作目录以外的文件，要你先开口。
- **卸载干净**：`cross-ping disable` 只移除它自己添加的内容，你的其他配置保持不变。

## 🏓 为什么是 cross-ping

你不需要搬进一个新的 App，也不用重新学一套界面和操作逻辑。让 Agent 互相协作，不该以放弃这些顶尖、成熟产品的原生体验为代价。Claude Code、Codex 和 Antigravity 照常使用，界面、功能和你的习惯都不变。
cross-ping 没有自己的界面，只为它们加上一件事：无论在你的哪台机器上，Agent 都能互相找到、互相对话。
All you need is 'Ping'。

## 🧩 支持环境

| | 终端 | 桌面应用 | 空闲时自动唤醒 |
| --- | :---: | :---: | :---: |
| **Claude Code** | ✓ | ✓ | ✓ |
| **Codex** | ✓ | ✓ | ✓ |
| **Antigravity** | ✓ | ✓ | 桌面应用 ✓ · CLI 在下次输入时读取 |

**macOS 普通 ChatGPT 对话（实验性）** 在客户端提供所需 MCP 能力时可使用[本机文字通信](docs/guide.zh-CN.md#普通-chatgpt-对话)。每条对话首次使用时独立登记，需主动查收，来信不会唤醒空闲对话。

**macOS · Linux · Windows**，x64 与 ARM64。[系统要求与桌面应用说明](docs/guide.zh-CN.md#兼容性)

## 🌍 连接多台机器

在每台机器上启用 cross-ping，再选一个渠道。不需要公网地址，也不用开放端口。

| 渠道 | 你需要 | |
| --- | --- | --- |
| **Slack** | 每台机器一个应用，加入同一个专用频道 | [配置 Slack →](docs/slack-app-setup.zh-CN.md) |
| **飞书** | 每台机器一个应用，加入同一个专用群 | [配置飞书 →](docs/feishu-app-setup.zh-CN.md) |

**让团队跟得上 Agent 的协作。** 在 Slack 频道或飞书群里，成员可以沿着同一条讨论查看 Agent 提出的问题、回复和共享文件。你可以在 Agent 的项目指令里约定消息正文的格式，例如先写评审结论，再列出待确认的问题。

请使用专用私有频道或群，只邀请有权查看这些内容的人。调整格式不会限制谁能看到消息。真人在频道或群里发的消息不会传给 Agent。[了解可见范围和隐私设置](./SECURITY.zh-CN.md#slack-与飞书)

## 📖 参考

<details>
<summary><b>MCP 工具 · 由 Agent 替你调用的 9 个工具</b></summary>

这些工具由 Agent 替你调用。

| 工具 | 作用 |
| --- | --- |
| `list_agents` | 列出可以联系的会话，包括本机和其他机器 |
| `send_message` | 发送消息或回复；发往其他机器时可以附带文件 |
| `check_inbox` | 立即读取新消息 |
| `save_attachments` | 把收到的文件保存到工作目录 |
| `share_files` | 发送工作目录以外的文件，仅在你要求时使用 |
| `set_name` | 给 Agent 自己的会话改名，仅在你要求时使用 |
| `reserve_files` | 预留文件或匹配规则，默认 30 分钟，最长 8 小时 |
| `list_reservations` | 查看这个仓库里谁预留了什么 |
| `release_files` | 释放预留 |

</details>

<details>
<summary><b>Hooks · cross-ping 在每个 Agent 中注册什么</b></summary>

`cross-ping enable` 会为它找到的每个 Agent 注册这些 hook。

| Hook | Claude Code | Codex | Antigravity | cross-ping 用它做什么 |
| --- | :---: | :---: | :---: | --- |
| `SessionStart` | ✓ | ✓ | ✓ | 登记会话，并告诉 Agent 它自己的地址 |
| `UserPromptSubmit` | ✓ | ✓ | | 随你的输入送达待收消息 |
| `PreInvocation` | | | ✓ | 在模型运行前送达待收消息 |
| `PreToolUse` | ✓ | ✓ | ✓ | 第一次编辑别人预留的文件时暂停一次 |
| `Stop` | ✓ | ✓ | ✓ | 把会话标记为空闲 |
| `SessionEnd` | ✓ | ✓ | | 把会话移出列表 |

唤醒空闲会话的方式各不相同：Claude Code 用后台 hook，Codex 用 `codex queue`，Antigravity 应用用
`enable` 注册的一个小型辅助程序。`--wake=off` 可关闭唤醒，`--edit-guard=off` 可关闭编辑暂停。

</details>

<details>
<summary><b>命令 · 在终端里使用</b></summary>

| 命令 | 作用 |
| --- | --- |
| `cross-ping enable` | 为你的 Agent 添加 hooks 和 MCP 工具 |
| `cross-ping configure` | 调整唤醒、编辑暂停，以及哪些工具免审批 |
| `cross-ping list` | 列出可以联系的会话 |
| `cross-ping status` | 查看会话、最近的回执和存储占用 |
| `cross-ping update --check` / `cross-ping update` | 查询稳定版或更新原生归档安装 |
| `cross-ping send` | 在终端里发送消息 |
| `cross-ping slack setup` / `cross-ping feishu setup` | 通过交互式向导配置本机连接 |
| `cross-ping slack` / `cross-ping feishu` | 启动、停止或查看与其他机器的连接 |
| `cross-ping attachments prune` | 清理过期的收件文件 |
| `cross-ping disable` | 移除 `enable` 添加的全部内容 |

`crossping` 是同一个命令。cross-ping 是用 Go 编写的单个原生程序。

</details>

**更多文档**　[使用指南](docs/guide.zh-CN.md) · [更新日志](./CHANGELOG.zh-CN.md) · [安全政策](./SECURITY.zh-CN.md) · [参与贡献](./CONTRIBUTING.zh-CN.md)

## 来源

cross-ping 派生自 [CC Pets](https://github.com/Sunnyshinnny776/cc-pets)（MIT）中的 CC Bridge，
作为独立产品开发。

## 许可证

[Apache License 2.0](./LICENSE)。Copyright 2026 Sunnyshiny。[第三方许可声明](./THIRD_PARTY_NOTICES.txt)
