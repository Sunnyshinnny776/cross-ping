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

## 2. 配置两台设备

在每台设备上运行 `crossping enable`，安装本机宿主接入。在 Cross Ping 主目录中创建不带 BOM 的 UTF-8 文件 `slack.json`。macOS/Linux 默认路径为 `~/.cross-ping/slack.json`，Windows 默认为 `%USERPROFILE%\.cross-ping\slack.json`。设置过 `CROSS_PING_HOME` 时，把文件放在该目录。

两端填同一个频道 ID，并取不同的设备名称，例如一端用 `laptop`，另一端用 `server`。下面的配置从环境变量读取令牌：

```json
{
  "enabled": true,
  "discovery": {
    "channel": "C0123456789",
    "name": "laptop"
  }
}
```

给启动 worker 的进程提供 `SLACK_APP_TOKEN` 和 `SLACK_BOT_TOKEN`。如需自动启动，运行 agent 的宿主也要能继承这两个变量。也可以直接在私有配置文件的顶层填写字符串 `app_token` 和 `bot_token`。每个字段有值时优先使用该值，否则读取对应的环境变量。每台设备使用自己 App 的一对令牌，避免令牌进入代码仓库、聊天或日志。

在 macOS/Linux 上，用 `umask 077` 创建文件，确认属主是当前用户且权限为 `0600`。默认路径可运行 `chmod 600 ~/.cross-ping/slack.json`。在 Windows 上，把文件放在本地 NTFS 的 Cross Ping 私有目录中，确认其他普通账户无权读取。

### 手动指定对端（可选）

固定配对的设备可以用 `agents` 替代 `discovery`。每端填写**对方 App** 的频道、Bot ID 和 Bot User ID。对方可在本机用自己的 Bot Token 调用 Slack 的 `auth.test` 取得这两个 ID。只需交换 ID，每个对端使用不同的别名。[Slack auth.test](https://docs.slack.dev/reference/methods/auth.test/)

```json
{
  "enabled": true,
  "agents": [
    {"name": "server", "channel": "C0123456789", "bot_id": "B0123456789", "user_id": "U0123456789", "bridge": true}
  ]
}
```

`bridge` 保持为 `true`，表示对方也是 Cross Ping 适配器。

## 3. 验证双向收发

1. 两端分别运行 `crossping slack start` 和 `crossping slack status`，等到显示 `connected (pid …)`。每台设备各打开一个受支持的 agent 新会话，让它注册到本机。
2. 运行 `crossping list`，复制对方完整的 `host/name [ref]` 地址。本机有多个会话时，也复制发件会话的 `name [ref]`。
3. 发送一条短消息。把下面的两个示例地址替换为实际地址：

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' '能收到这条消息吗？'
   ```

4. 如需主动收件，让接收会话调用 `check_inbox`。回复时复制**收到的信封内的完整回信地址**，保留末尾的 `#thread_ts`。用 `crossping status` 查看最近的回执。发给另一台 Cross Ping 时，`accepted` 表示对端适配器已接收；收件端的 `delivered` 表示目标会话已接收这条消息。

发送文件时，在收件地址之前加 `--attach <路径>`。会话可以发送已注册工作目录内的文件，也可以转发自己收到的附件。要发送目录外的普通文件，请通过 agent 的 `share_files` 工具提供绝对路径，并核对宿主的审批提示。每批最多 8 个文件，合计上限 32 MiB。[附件使用说明](../README.zh-CN.md#使用收到的附件)

## 运行与排障

| 情况 | 处理方法 |
| --- | --- |
| 启动后很快停止 | 停止已运行的 worker，再用 `crossping slack run` 前台启动，查看诊断。核对本机的令牌配对、App 安装状态和权限变更。 |
| 已连接但看不到远端会话 | 两端分别核对频道 ID、两个 App 的频道成员身份、历史记录权限和事件订阅。对端保持一个已注册会话在线，等待目录刷新。 |
| 文字可发，附件失败 | 确认两个 App 都有两项文件权限，更改后重新安装。检查回执原因及文件大小。 |
| 连接中断 | worker 会重试。用 `crossping slack status` 观察是否回到 `connected`。重发前先看原回执；`unconfirmed` 表示消息可能已送达。要延续原线程，请继续使用原信封的回信地址。 |
| 停止并改为手动启动 | 先把 `slack.json` 中的 `enabled` 设为 `false`，再运行 `crossping slack stop`。为 `true` 时，后续 SessionStart 可以重新拉起 worker。手动启动仍要求已执行全局 `crossping enable`。 |
