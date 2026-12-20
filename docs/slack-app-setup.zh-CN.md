# 用 Slack 连接两台设备

[English](slack-app-setup.md) | 简体中文

每台设备使用独立的 Slack App，安装到同一个工作区，并把两个 App 加入同一个专用频道。Cross Ping 主动发起 HTTPS 和 Socket Mode WebSocket 连接。建议使用只对协作者开放的私有频道：频道成员能看到消息流量和共享文件，参与的 App 可以广播会话并发送消息。[Slack Socket Mode 配置文档](https://docs.slack.dev/apis/events-api/using-socket-mode/)

## 1. 配置每台设备的 Slack App

1. 打开 [Your Apps](https://api.slack.com/apps)，选择 **Create New App → From scratch**，用设备名称区分 App，选择工作区。为另一台设备重复一次。
2. 在 **Socket Mode** 开启 Socket Mode。到 **Basic Information → App-Level Tokens** 创建带 `connections:write` 权限的 App Token，把 `xapp-` 开头的令牌保存在这台设备上。
3. 在 **OAuth & Permissions → Bot Token Scopes** 添加 `chat:write` 和下表中与频道类型对应的历史记录权限。需要传附件时，两个 App 都要添加 `files:read`、`files:write`。
4. 在 **Event Subscriptions** 开启事件订阅，添加表中对应的 **bot event** 并保存。Socket Mode 负责投递事件，无需公网回调地址。
5. 将每个 App 安装到工作区，分别复制其 **Bot User OAuth Token**（以 `xoxb-` 开头）。修改 scopes 后重新安装。在 Slack 频道的 **Integrations → Add apps** 添加两个 App，或用 `/invite @app-name` 邀请。到频道详情复制**频道 ID**。

| 用于发现的频道 | Bot 历史记录权限 | 订阅的 Bot 事件 |
| --- | --- | --- |
| 私有 | `groups:history` | [`message.groups`](https://docs.slack.dev/reference/events/message.groups/) |
| 公开 | `channels:history` | [`message.channels`](https://docs.slack.dev/reference/events/message.channels/) |

## 2. 交互式配置（推荐）

每台设备任选一种方式。可以跟随向导，也可以跳过向导，直接[手动配置 JSON](#3-手动配置-json)。

在终端运行 **`cross-ping slack setup`**。下文命令中的 `crossping` 是 npm 安装提供的别名，使用原生程序时请改用 `cross-ping`。

[![两端分别运行 Slack 配置向导。默认使用专用频道自动发现，也可指定固定对端。核对配置，保存后验证双向收发。](images/slack-setup.zh-CN.svg)](images/slack-setup.zh-CN.svg)

1. 按提示输入本机应用的 **App Token** 和 **Bot User OAuth Token**，输入时不回显。不要把令牌写在命令、聊天或日志里。也可以预先设置 `SLACK_APP_TOKEN` 或 `SLACK_BOT_TOKEN`，在对应提示处输入 `/env`。worker 和负责启动它的宿主都要能读取该变量。
2. 按回车选择自动发现。两台设备填同一个专用频道 ID，分别取不同的别名，例如 `laptop` 和 `server`。只用自动发现时，跳过添加固定对端。
3. 选择后续 Agent 会话启动时是否自动启动 worker。核对频道、别名和凭据来源，在 **Save configuration** 输入 **y** 保存。最后这一步直接回车会取消。
4. 向导在 `CROSS_PING_HOME` 下创建私有的 `slack.json`（默认目录为 `~/.cross-ping`，Windows 为 `%USERPROFILE%\.cross-ping`）。手动输入的令牌以明文保存在该文件中，环境变量中的值不会写入。Windows 请使用本地 NTFS 私有目录。

**修改和取消。** 再次运行向导，回车保留原值。文件里已有的令牌优先于环境变量，可以输入新令牌替换，或用 `/env` 清除文件值并改用环境变量。设备别名输入 `/clear` 可恢复自动命名。保存前按 Ctrl-C 退出会保留原配置。遇到并发修改或陌生字段时，核对文件版本，用兼容版本重试。向导不验证连接，也不重启已有 worker。保存后先用 `crossping slack status` 查看状态，已运行时先执行 `crossping slack stop` 再启动。

### 固定配对（可选）

在自动发现提示处选 **n**，依次填写**对方**设备的唯一小写别名、双方共享的频道 ID、对方的 Bot ID（`B…`）和 Bot User ID（`U…` 或 `W…`）。对方可在本机用自己的 Bot Token 调用 [Slack auth.test](https://docs.slack.dev/reference/methods/auth.test/) 获取 ID。双方只交换 ID。新增对端按 Cross Ping 配对，保留的已有对端沿用原来的 bridge 设置。

如果配置文件是符号链接，向导会退出并保留链接和目标文件。可以继续手动管理，或使用独立的私有 `CROSS_PING_HOME`。

## 3. 手动配置 JSON

**本节可选。** 已用向导保存配置的用户可以直接跳到[双向验证](#4-双向验证)，无需再编辑文件。

手动配置时，在每台设备上创建或编辑 `~/.cross-ping/slack.json`（Windows 为 `%USERPROFILE%\.cross-ping\slack.json`）。如果设置了 `CROSS_PING_HOME`，请将 `slack.json` 放在该目录下。

用 UTF-8（无 BOM）保存。文件中的凭据是明文，请勿提交到仓库或发给他人。macOS 和 Linux 上，文件须归当前用户所有，权限为 `0600`（默认路径可用 `chmod 600 ~/.cross-ping/slack.json`）。Windows 上请使用本地 NTFS 私有目录，确保其他普通用户无权读取。

**自动发现。** 将 `app_token` 和 `bot_token` 替换为本机 App 的 App Token 和 Bot User OAuth Token。两台设备填写同一个专用频道 ID，`discovery.name` 分别用不同的本机别名，例如 `laptop` 和 `server`。

```json
{
  "enabled": false,
  "app_token": "xapp-REPLACE-ME",
  "bot_token": "xoxb-REPLACE-ME",
  "discovery": {
    "channel": "C0123456789",
    "name": "laptop"
  }
}
```

**固定配对。** 如果只连接指定的对端，改用下面这份配置。令牌仍属于本机 App。`agents` 中填写对方的小写别名、共享频道 ID，以及对方 App 的 `bot_id` 和 `user_id`。对方可用自己的 Bot Token 调用 [Slack auth.test](https://docs.slack.dev/reference/methods/auth.test/) 获取这两个 ID。双方只交换 ID。对方也运行 Cross Ping 时，将 `bridge` 设为 `true`。

```json
{
  "enabled": false,
  "app_token": "xapp-REPLACE-ME",
  "bot_token": "xoxb-REPLACE-ME",
  "agents": [
    {
      "name": "server",
      "channel": "C0123456789",
      "bot_id": "B0123456789",
      "user_id": "U0123456789",
      "bridge": true
    }
  ]
}
```

**也可通过环境变量提供令牌。** 程序逐项读取 `app_token` 和 `bot_token`。非空文件值优先，省略或留空的字段分别读取 `SLACK_APP_TOKEN` 和 `SLACK_BOT_TOKEN`。请确保 worker 能读取所需变量，自动启动时宿主也要能读取。

示例中的 `"enabled": false` 表示手动启动。改为 `true` 后，后续 Agent 会话启动时可自动拉起 worker。修改已有配置后，如果 worker 正在运行，先执行 `crossping slack stop`，再按下节步骤启动。

## 4. 双向验证

两种配置方式都需要在每台设备上启用 Cross Ping。尚未接入本机 Agent 时，先运行 `crossping enable`。

1. 两端分别运行 `crossping slack start` 和 `crossping slack status`，等到显示 `connected (pid …)`。每台设备各打开一个受支持的 agent 新会话，让它注册到本机。
2. 运行 `crossping list`，复制对方完整的 `host/name [ref]` 地址。本机有多个会话时，也复制发件会话的 `name [ref]`。
3. 发送一条短消息。把下面的两个示例地址替换为实际地址：

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' '能收到这条消息吗？'
   ```

4. 如需主动收件，让接收会话调用 `check_inbox`。回复时复制**收到的信封内的完整回信地址**，保留末尾的 `#thread_ts`。用 `crossping status` 查看最近的回执。发给另一台 Cross Ping 时，`accepted` 表示对端适配器已接收；收件端的 `delivered` 表示目标会话已接收这条消息。

发送文件时，在收件地址之前加 `--attach <路径>`。会话可以发送已注册工作目录内的文件，也可以转发自己收到的附件。要发送目录外的普通文件，请通过 agent 的 `share_files` 工具提供绝对路径，并核对宿主的审批提示。每批最多 8 个文件，合计上限 32 MiB。[附件使用说明](guide.zh-CN.md#使用收到的附件)

## 运行与排障

| 情况 | 处理方法 |
| --- | --- |
| 启动后很快停止 | 停止已运行的 worker，再用 `crossping slack run` 前台启动，查看诊断。核对本机的令牌配对、App 安装状态和权限变更。 |
| 已连接但看不到远端会话 | 两端分别核对频道 ID、两个 App 的频道成员身份、历史记录权限和事件订阅。对端保持一个已注册会话在线，等待目录刷新。 |
| 文字可发，附件失败 | 确认两个 App 都有两项文件权限，更改后重新安装。检查回执原因及文件大小。 |
| 连接中断 | worker 会重试。用 `crossping slack status` 观察是否回到 `connected`。重发前先看原回执；`unconfirmed` 表示消息可能已送达。要延续原线程，请继续使用原信封的回信地址。 |
| 停止并改为手动启动 | 在向导中关闭自动启动并保存，或手动将 `enabled` 设为 `false`，再运行 `crossping slack stop`。为 `true` 时，后续 SessionStart 可以重新拉起 worker。手动启动仍要求已执行全局 `crossping enable`。 |
