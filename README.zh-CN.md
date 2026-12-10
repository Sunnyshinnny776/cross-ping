<h1 align="center">
  <img src="docs/images/banner.svg" width="100%" alt="cross-ping: All you need is 'Ping'">
</h1>

<p align="center">
  <a href="https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml"><img src="https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://www.npmjs.com/package/cross-ping"><img src="https://img.shields.io/npm/v/cross-ping" alt="npm"></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache 2.0"></a>
</p>

<p align="center"><a href="./README.md">English</a> | 简体中文</p>

cross-ping 是一个跨平台 CLI，让 Agent 会话之间互相发消息——跨会话、跨 CLI 和应用、跨设备。

你可能在一个终端里开着 Claude Code，另一个终端里开着 Codex，服务器上还有第三个 Agent。
它们各干各的，结果要靠你来回复制粘贴。有了 cross-ping，它们可以互相找到对方、交接任务、
传文件和回复，你只管在任意一个会话里继续工作。用平常说话的方式吩咐就行，例如：
“让服务器上的 reviewer 检查一下这个分支”。

| | 发生了什么 |
| --- | --- |
| **你**，在笔记本电脑的 Claude Code 里 | “让服务器上的 reviewer 检查一下登录分支。” |
| **Codex**，在服务器上空闲着 | 被唤醒，读取请求，检查分支并回复 |
| **Claude Code**，在你的笔记本电脑上 | 在同一个对话里收到结果，接着往下做 |

## 为什么是 cross-ping

你不需要搬进一个新的 App，也不用重新学一套界面和操作逻辑。让 Agent 互相协作，不该以放弃这些顶尖、成熟产品的原生体验为代价。Claude Code、Codex 和 Antigravity 照常使用，界面、功能和你的习惯都不变。
cross-ping 没有自己的界面，只为它们加上一件事：无论在你的哪台机器上，Agent 都能互相找到、互相对话。
All you need is 'Ping'。

cross-ping 只通过各个 Agent 公开提供的 hooks 和 MCP 接入，不往终端里模拟输入，也不改动会话记录。
同一台机器上收发消息不需要网络，也不需要账号。不同机器之间，消息经过你自己的 Slack 频道或飞书群，
没有 cross-ping 服务器。

## 功能

**收发消息**

- Claude Code、Codex 和 Antigravity 会话可以任意组合，互相发现、互发消息，终端和桌面应用都支持。
- 新消息会唤醒空闲的会话，由它读取并自行回复。空闲的 Antigravity CLI 会话在下一次输入时读到消息。
- 每个会话都有一个好记的短名字，例如 `pluto`，也可以改名。
- 每条消息都会用一行告诉你：谁发来的，关于什么。
- 回执只说已经确认的事：等待中、已送达、被拒绝、未送达或未确认。
- Agent 可以要求在本机另一个会话空闲时收到一次通知。

**跨设备**

- macOS、Linux 和 Windows 上的会话通过 [Slack](docs/slack-app-setup.zh-CN.md) 或
  [飞书](docs/feishu-app-setup.zh-CN.md) 互相发现，不需要公网地址，也不用开放端口。
- 回复留在原消息下，并回到当初发消息的那个会话。
- 一次最多发送 8 个文件、合计 32 MiB；飞书单个文件不超过 30 MB。每个文件都先核对，再接收。
- 连接在后台运行，休眠或断网后自动重连，也可以随 Agent 自动启动。

**在同一个仓库里协作**

- Agent 在编辑前预留文件或目录，也能看到其余文件由谁预留。
- 第一次编辑别人预留的文件时会暂停一次，并说明是谁预留的、为什么。

**由你掌控**

- 收到的消息只是队友的请求，不能替你批准任何操作。
- 工作目录以外的文件，只有在你要求时才会发送，并经过 Agent 自己的审批提示。
- 真人在 Slack 频道或飞书群里发的消息，不会传给 Agent。
- `disable` 只移除 `enable` 添加的内容，你的其他配置保持不变。

### MCP 工具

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

### Hooks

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

### 命令

| 命令 | 作用 |
| --- | --- |
| `cross-ping enable` | 为你的 Agent 添加 hooks 和 MCP 工具 |
| `cross-ping configure` | 调整唤醒、编辑暂停，以及哪些工具免审批 |
| `cross-ping list` | 列出可以联系的会话 |
| `cross-ping status` | 查看会话、最近的回执和存储占用 |
| `cross-ping send` | 在终端里发送消息 |
| `cross-ping slack` / `cross-ping feishu` | 启动、停止或查看与其他机器的连接 |
| `cross-ping attachments prune` | 清理过期的收件文件 |
| `cross-ping disable` | 移除 `enable` 添加的全部内容 |

`crossping` 是同一个命令。cross-ping 是用 Go 编写的单个原生程序。

## 兼容性

- **Agent CLI** · Claude Code、Codex CLI、Antigravity CLI（`agy`）。
- **桌面应用** · Claude 应用中的 Code 会话、Codex 应用中的项目对话和 Antigravity 应用中的 Agent 对话，沿用对应 CLI 的配置。
- **跨设备渠道** · Slack 和飞书。
- **操作系统** · macOS、Linux、Windows。原生包提供 x64（Intel/AMD，文件名为 `amd64`）和 ARM64（含 Apple Silicon）两种架构。

确认在终端能通过命令名启动要接入的 Agent CLI，并用自己的系统账户启动它一次。Cross Ping 会把 hook 和 MCP 注册到它已有的配置目录。装好其中一个受支持的 CLI 即可使用。

| Agent 运行在哪里 | 选择哪个原生包 | 环境要求 |
| --- | --- | --- |
| macOS | Apple Silicon 选 `darwin_arm64`，Intel 选 `darwin_amd64` | 原生程序面向 macOS 12 及以上，同时须满足所用宿主的要求。Codex 列出 macOS 12 起，Claude Code 要求 macOS 13 起。 |
| Linux | `linux_amd64` 或 `linux_arm64` | 使用宿主支持的发行版。例如 Codex 和 Claude Code 均列出 Ubuntu 20.04 起、Debian 10 起，Claude Code 也支持 Alpine 3.19 起。Cross Ping 提供静态二进制，通过 `/proc` 发现本机会话。Agent 在 WSL2 中运行时，在同一发行版中安装 Linux 包。 |
| 原生 Windows | `windows_amd64.zip` 或 `windows_arm64.zip` | 在自己的 Windows 账户下运行原生 Claude Code、Codex CLI 或 agy。Claude Code 直接执行原生 hook。Codex 和 agy 使用 Windows 自带的命令解释器。私有状态和附件使用本地 NTFS。OpenAI 将 Windows 10（1809 起）列为 Codex 尽力支持的环境。 |

宿主自身的安装、内存和登录要求见官方说明。[Codex](https://github.com/openai/codex/blob/main/docs/install.md) · [原生 Windows Codex](https://developers.openai.com/codex/windows) · [Claude Code](https://code.claude.com/docs/en/setup) · [Antigravity CLI](https://antigravity.google/docs/cli/getting-started)

## 安装

**已经能使用 Agent CLI 的用户，推荐直接下载原生包。** 包内包含可执行文件和短命令，解压到自己的目录即可，无需另装 Node.js、npm、Go、Python、编译器或包管理器。Git 也是可选的。文件预留优先使用已有 Git。没有 Git 时，仍可从本地元数据识别常规仓库和关联的 worktree。本机收发无需 Slack 或飞书凭据。跨设备收发还需在每台机器上配置专用 Slack 或飞书应用，并能向外建立 HTTPS 和 WebSocket 连接。[Slack 配置](docs/slack-app-setup.zh-CN.md) · [飞书配置](docs/feishu-app-setup.zh-CN.md)

从 GitHub Release 下载上表对应的归档和 `SHA256SUMS`，核对摘要后解压。macOS 或 Linux 可运行 `tar -xzf <归档路径> -C ~/.local/bin cross-ping crossping`，再运行 `~/.local/bin/cross-ping enable`。Windows 可右键选择「全部解压缩」，在解压后的目录打开 PowerShell，运行 `.\cross-ping.exe enable`。要像下文示例那样直接输入短命令，可将该目录加入用户 `PATH`。

| 已有工具 | 其他安装方式 |
| --- | --- |
| Node.js 和 npm | `npm install --global cross-ping@0.1.0`。保留可选依赖。npm 安装的是同一个原生程序，终端启动器使用 Node.js。 |
| Go 1.27 或更高版本 | `go install github.com/Sunnyshinnny776/cross-ping/cmd/cross-ping@v0.1.0`。从开发源码安装可运行 `go install ./cmd/cross-ping`，并将 Go 的二进制目录加入 `PATH`。macOS 12 请使用原生包。 |

macOS 可用 `shasum -a 256 <归档路径>` 核验，Linux 可用 `sha256sum`，PowerShell 可用 `Get-FileHash -Algorithm SHA256`。归档未经签名，macOS 也未经公证。如果浏览器下载的程序被隔离，核对来源和摘要后，可对解压出的这一个程序运行 `xattr -d com.apple.quarantine /实际路径/cross-ping`。Windows 可能显示 SmartScreen 提示。

hook 使用已安装原生程序的绝对路径。移动程序或切换 npm 全局安装目录后，请在新位置重新运行 `cross-ping enable`。

## 第一次收发

1. 在已安装 Agent CLI 的机器上运行 `cross-ping enable`，如果使用 Codex，请按 `enable` 的提示重启 CLI，到 `/hooks` 信任 Cross Ping 的 hook。打开两个新的 Agent 会话。运行 `cross-ping list` 查看各自的本机地址。
2. 在第一个会话中告诉 Agent「用 Cross Ping 给第二个会话发一句『你好』」，并附上刚列出的完整地址。Agent 通过 `send_message` 发送。
3. 在第二个会话中查看来信。如果尚未显示，让 Agent 调用 `check_inbox`。请它沿来信地址回复，再从第一端核对。运行 `cross-ping status` 查看会话和最近的回执。
4. 跨设备使用时，两端都要启用 Cross Ping，并将各自的 Slack 应用加入同一专用频道，或将各自的飞书应用加入同一专用群。远端地址请从发件机器的 `cross-ping list` 复制；同一个远端会话在每台机器上显示的短码不同。[Slack 配置](docs/slack-app-setup.zh-CN.md) · [飞书配置](docs/feishu-app-setup.zh-CN.md)

### 桌面应用

Claude、Codex 和 Antigravity 桌面应用会加载 `cross-ping enable` 为对应 CLI 写入的 hooks 与 MCP。`enable` 之后重启应用即可生效。对于 Antigravity 应用，`enable` 还会注册一个 cross-ping Sidecar，由应用随自身启动和退出。开启唤醒时，Sidecar 会唤醒有待收消息的空闲 Antigravity 对话。

已知限制：Codex 应用（以及共用后台 app-server 的 Codex CLI 版本）和 Antigravity 应用在一个后台进程里运行多个对话。在应用里关闭或删除对话，并不会结束它的 Cross Ping 会话，它会一直列在通讯录里，直到退出应用。在此之前，已关闭的 Codex 对话收到新消息仍会被唤醒并调用一次模型；发给已删除 Antigravity 对话的消息会停在待收状态，应用退出后再结算。

`cross-ping help` 列出终端命令。`cross-ping configure --wake=off` 可切换为下次输入时取件；用完整命令 `cross-ping configure --wake=on` 可恢复唤醒。Agent 可用 `list_agents` 查地址，用 `reserve_files`、`list_reservations`、`release_files` 协调同一工作树里的编辑。

## 隐私与卸载

本机状态默认保存在当前用户的 `~/.cross-ping`。Slack 和飞书会将消息和共享附件发送到配置的频道或群，成员可见。请使用只包含预期协作者的私有频道或群，并将应用凭据保存在设备上。队友来信可提出任务；涉及权限的操作仍遵循当前宿主和用户的授权。

卸载前运行 `cross-ping disable`，移除宿主接入并放弃待处理消息。npm 安装可继续运行 `npm uninstall --global cross-ping`。Go 或归档安装则移除安装目录中的程序及对应短命令。Cross Ping 私有目录会保留回执、收件文件及可能写入 `slack.json` 或 `feishu.json` 的凭据。要一并移除这些数据，请先保存需要的文件，再移除自己的 Cross Ping 私有目录。工作区里已保存的附件副本由项目自行管理。

## 终端命令

可以输入 `crossping status` 或 `cross-ping status`。子命令和长选项名兼容大小写，例如 `crossping --HELP`。路径、会话地址和消息正文保留原始大小写。在 macOS/Linux 手动安装时，进入二进制所在目录，运行 `ln -s cross-ping crossping` 即可创建短命令。

Agent 调用 `send_message` 时，用 `summary` 提供一句摘要，用 `message` 发送完整正文。在终端也可以指定同一条摘要。

```sh
crossping send --summary "两项导出校验均已通过。" build-agent "两项导出校验均已通过。逐项结果见 reports/export-checks.txt。"
```

要回复到原来的 Slack 线程或飞书消息下，从来信里复制完整的回复地址，保留短码和 `#` 之后的全部内容。在终端用引号括起整个地址。

```sh
crossping send --summary "两项校验均已通过。" 'laptop/reviewer [12ab34]#1712345678.000100' "两项校验均已通过，导出文件已就绪。"
```

从已登记会话的工作目录向远端发文件时，使用通讯录中的完整地址。PowerShell 示例：

```powershell
crossping send --summary "测试报告已附上。" --attach '.\reports\result.txt' 'mac/reviewer [12ab34]'
```

所有平台都拒绝发送具有多个硬链接的文件。Windows 支持本地 NTFS 文件，经过目录联接（junction）的文件请使用实际路径。原收件会话可以转发已保存的附件。要分享工作目录外的文件，请明确要求 Agent 使用 `share_files`，并在宿主的审批界面核对本次请求。

### 使用收到的附件

Cross Ping 先把收到的文件保存在私有收件目录。需要阅读或编辑时，Agent 可用来信的消息 ID 调用 `save_attachments`。工具返回当前收件会话工作目录下 `.crossping-inbox/<消息ID>/<文件ID>/` 中的副本路径。仅收到消息时，项目目录不会新增文件。先打开要使用附件的项目或 worktree；用户主目录和磁盘根目录不能用作保存位置。

Agent 按宿主现有的工作区权限打开副本。只读会话可以分析文件，编辑则需要工作区写权限。编辑副本后，仍可凭原收件回执转发私有目录中的原件。重复保存会保留已有修改。其他能读取同一工作区的人或会话也可能读到副本。

### 长会话的附件存储

`crossping status` 显示本机私有收件原件和发件快照的文件数、总大小。只要本机的 Cross Ping MCP 进程、Slack worker 或飞书 worker 在运行，即使几个 Agent 在同一个项目连续工作半个月，或暂时没有新文件，后台也会检查是否到了清理时间。共享同一状态目录的会话合计每小时最多自动清理一次。离线期间没有任务进程；下次启动时会补做已到期的检查。

只有私有附件目录超过 48 小时且相关回执已经清理，原件才可以回收。要在几天后继续使用的文件，请让收件 Agent 先保存到工作区。工作区副本及其中的编辑由项目管理。需要立即回收已过期原件时，运行 `crossping attachments prune`；输出包含用量的净减少值和剩余大小。

清理后私有附件仍达到 1 GiB 时，一个在线会话会收到存储提醒。占用稳定时保持安静。持续增长时，下一次提醒须距上次至少 7 天，并再增加至少 1 GiB。降到 768 MiB 以下会重新计算增长起点，两次提醒仍至少间隔 7 天。关闭唤醒时，提醒随该会话下次收信显示。

## 安全与贡献

连接多台机器之前，请先阅读[安全政策](./SECURITY.zh-CN.md)：谁能看到消息、如何保护应用凭据、Agent 可以怎样处理来信。
报告问题或提交改动，请看[贡献指南](./CONTRIBUTING.zh-CN.md)。

## 来源

cross-ping 派生自 [CC Pets](https://github.com/Sunnyshinnny776/cc-pets)（MIT）中的 CC Bridge，
作为独立产品开发。

## 许可证

[Apache License 2.0](./LICENSE)。Copyright 2026 Sunnyshiny。[第三方许可声明](./THIRD_PARTY_NOTICES.txt)
