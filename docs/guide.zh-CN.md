# cross-ping 使用指南

[English](guide.md) | 简体中文 · [返回 README](../README.zh-CN.md)

安装方式、支持环境、桌面应用、隐私与附件的详细说明。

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

**已经能使用 Agent CLI 的用户，推荐直接下载原生包。** 包内包含可执行文件和短命令，解压到自己的目录即可，无需另装 Node.js、npm、Go、Python、编译器或包管理器。Git 也是可选的。文件预留优先使用已有 Git。没有 Git 时，仍可从本地元数据识别常规仓库和关联的 worktree。本机收发无需 Slack 或飞书凭据。跨设备收发还需在每台机器上配置专用 Slack 或飞书应用，并能向外建立 HTTPS 和 WebSocket 连接。[Slack 配置](slack-app-setup.zh-CN.md) · [飞书配置](feishu-app-setup.zh-CN.md)

从 GitHub Release 下载上表对应的归档和 `SHA256SUMS`，核对摘要后解压。macOS 或 Linux 可运行 `tar -xzf <归档路径> -C ~/.local/bin cross-ping crossping`，再运行 `~/.local/bin/cross-ping enable`。Windows 可右键选择「全部解压缩」，在解压后的目录打开 PowerShell，运行 `.\cross-ping.exe enable`。要像下文示例那样直接输入短命令，可将该目录加入用户 `PATH`。

| 已有工具 | 其他安装方式 |
| --- | --- |
| Node.js 和 npm | `npm install --global cross-ping@0.1.2`。保留可选依赖。npm 安装的是同一个原生程序，终端启动器使用 Node.js。 |
| Go 1.27 或更高版本 | `go install github.com/Sunnyshinnny776/cross-ping/cmd/cross-ping@v0.1.2`。从开发源码安装可运行 `go install ./cmd/cross-ping`，并将 Go 的二进制目录加入 `PATH`。macOS 12 请使用原生包。 |

macOS 可用 `shasum -a 256 <归档路径>` 核验，Linux 可用 `sha256sum`，PowerShell 可用 `Get-FileHash -Algorithm SHA256`。归档未经签名，macOS 也未经公证。如果浏览器下载的程序被隔离，核对来源和摘要后，可对解压出的这一个程序运行 `xattr -d com.apple.quarantine /实际路径/cross-ping`。Windows 可能显示 SmartScreen 提示。

hook 使用已安装原生程序的绝对路径。移动程序或切换 npm 全局安装目录后，请在新位置重新运行 `cross-ping enable`。

## 升级

**0.1.1 及更早版本没有升级命令。** 请按原安装方式手动升级到 0.1.2。

| 原安装方式 | 手动升级步骤 |
| --- | --- |
| 原生归档 | 按[安装](#安装)中的步骤下载和校验新版归档，在原位置替换程序。Windows 手动替换前，请先关闭正在使用该程序的客户端。 |
| npm | 全局安装运行 `npm install --global cross-ping@latest`。项目安装在项目目录运行 `npm install cross-ping@latest`。 |
| Go | 运行 `go install github.com/Sunnyshinnny776/cross-ping/cmd/cross-ping@latest`。 |

用 `cross-ping version` 核对版本。如果之前已经启用，重新运行 `cross-ping enable` 刷新接入配置。重启使用 MCP 的客户端以及正在运行的 Slack、飞书中继，检查 `cross-ping status` 和客户端的 Hook 信任提示。

带升级功能的版本支持 `cross-ping update --check`，仅向 GitHub 查询最新稳定版，不下载归档、不修改文件，也不在后台检查。`cross-ping update` 只替换能确认来源的原生归档安装。它用 SHA256SUMS 校验归档，替换后核对新版程序的版本。之前已启用时，会沿用原有选项重新执行 `enable`。校验清单和归档来自同一份发布，可发现下载损坏，无法防范两者同时被篡改。npm、Go 和来源不明的安装均由用户手动升级，程序不会代为执行包管理器命令。

升级不会中断正在运行的客户端和中继，请手动重启它们以加载新版本。版本核对失败时，程序会尝试恢复旧文件。Windows 需要先把运行中的程序移到备份位置。替换中断时，先核对报错中的备份位置和程序旁的 `.cross-ping-update-*` 目录。程序旁的锁目录用于防止并发替换，在 macOS 和 Linux 上名为 `cross-ping.update`，在 Windows 上名为 `cross-ping.exe.update`。仅在确认没有升级任务且已检查备份后才可移除。若程序已更新但配置刷新失败，新文件会保留，请查阅 `cross-ping status`，解决提示的配置问题后再运行 `cross-ping enable`。

## 第一次收发

1. 在已安装 Agent CLI 的机器上运行 `cross-ping enable`，如果使用 Codex，请按 `enable` 的提示重启 CLI，到 `/hooks` 信任 Cross Ping 的 hook。打开两个新的 Agent 会话。运行 `cross-ping list` 查看各自的本机地址。
2. 在第一个会话中告诉 Agent「用 Cross Ping 给第二个会话发一句『你好』」，并附上刚列出的完整地址。Agent 通过 `send_message` 发送。
3. 在第二个会话中查看来信。如果尚未显示，让 Agent 调用 `check_inbox`。请它沿来信地址回复，再从第一端核对。运行 `cross-ping status` 查看会话和最近的回执。
4. 跨设备使用时，两端都要启用 Cross Ping，并将各自的 Slack 应用加入同一专用频道，或将各自的飞书应用加入同一专用群。远端地址请从发件机器的 `cross-ping list` 复制；同一个远端会话在每台机器上显示的短码不同。[Slack 配置](slack-app-setup.zh-CN.md) · [飞书配置](feishu-app-setup.zh-CN.md)

### 桌面应用

Claude、Codex 和 Antigravity 桌面应用会加载 `cross-ping enable` 为对应 CLI 写入的 hooks 与 MCP。`enable` 之后重启应用即可生效。对于 Antigravity 应用，`enable` 还会注册一个 cross-ping Sidecar，由应用随自身启动和退出。开启唤醒时，Sidecar 会唤醒有待收消息的空闲 Antigravity 对话。

已知限制：Codex 应用（以及共用后台 app-server 的 Codex CLI 版本）和 Antigravity 应用在一个后台进程里运行多个对话。在应用里关闭或删除对话，并不会结束它的 Cross Ping 会话，它会一直列在通讯录里，直到退出应用。在此之前，已关闭的 Codex 对话收到新消息仍会被唤醒并调用一次模型；发给已删除 Antigravity 对话的消息会停在待收状态，应用退出后再结算。

`cross-ping help` 列出终端命令。`cross-ping configure --wake=off` 可切换为下次输入时取件；用完整命令 `cross-ping configure --wake=on` 可恢复唤醒。Agent 可用 `list_agents` 查地址，用 `reserve_files`、`list_reservations`、`release_files` 协调同一工作树里的编辑。

### 普通 ChatGPT 对话

实验性接入面向 macOS 桌面端的普通对话，复用 `cross-ping enable` 为 Codex 配置的本地 MCP。客户端需要向对话提供该服务，并通过内置的远程执行器传入对话标识和授权通知。部分对话可能没有加载本地工具。

1. 在每条对话里说「请用 Cross Ping 列出本机 Agent，告诉我自己的地址」。第一次有效工具调用会登记当前对话。同一项目可以有多条对话，也可以不绑定项目。只打开对话不会登记。调用时省略 `session_id`。
2. 将包含短码的完整地址告诉本机另一个 Agent，让它发送文字。回到 ChatGPT 说「请查收我的 Cross Ping 信箱，并回复发件人」。整个流程使用 `list_agents`、`send_message` 和 `check_inbox`。
3. 继续主动查收回复。标为 `recent` 的对话曾使用过服务，可能已经空闲或关闭。消息在领取或过期前保持待收。来信不会唤醒空闲对话。此入口不支持附件、文件预留、Slack 或飞书通信。

执行器和授权持续有效时，重连 MCP 进程可以保留原地址。执行器重启、检测到归属变化或停用 Cross Ping 后，原地址失效，未取消息不会转入新地址。发送前请重新查询地址。断连期间可能漏掉归属变化，切换账号或工作区前请先停用 Cross Ping，再在目标账号下重新启用。工具不可用或身份不明确时，请勿填入其他对话的 ID。

如果升级或移动程序后，原对话提示工具不可用，请先在 **Settings → MCP servers** 中检查服务是否启用。原对话可能仍在使用旧路径。重启应用前，可以先新建对话尝试列出本机 Agent。新对话有独立的地址和信箱。

### Codex 能查看 Agent 列表，却没有自己的地址

运行 `cross-ping status`。**Enabled** 表示全局开关已打开。每个已登记的配置目录会单独显示 MCP 和 Hook 的配置情况。例如 `hooks=0/5` 表示预期的五个处理程序都没找到。此处只检查文件。安装后还要重启 Codex，在 `/hooks` 中检查是否需要确认信任。

如果 `cross-ping enable` 提示管理块已修改或配置表冲突，并给出修复命令，请逐项核对其中的工具。只有你愿意在所有已登记的 Codex 配置目录下自动批准这些工具时，才运行提示中的 `cross-ping enable --codex-approve <工具列表>`。该命令替换 Codex 的审批列表，保留其他客户端的审批设置，由 Cross Ping 接管所列审批表并补装缺失的 Hook。未给出修复命令时，请检查 `config.toml` 中的改动后再重试，不要手改校验值。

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
