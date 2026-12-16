# 通过飞书连接两台机器

[English](feishu-app-setup.md) | 简体中文

每台机器使用一个飞书企业自建应用，两个应用属于同一租户，并都加入同一个专用群。Cross Ping 只发起出站 HTTPS 和飞书长连接，不需要公网回调地址。群成员能看到收发内容，请只邀请协作者。支持文字消息、回信和文件。暂不支持 Lark（`larksuite.com`）租户。

## 1. 配置每个飞书应用

1. 在[飞书开放平台](https://open.feishu.cn/app)为每台机器各创建一个企业自建应用，名称体现设备，并添加**机器人**能力。
2. 在权限管理中添加 `im:message.group_at_msg.include_bot:readonly`（接收群里 @ 本机器人的消息，包括其他机器人发的）、`im:message:send_as_bot`，以及收发文件所需的 `im:resource`（上传与下载消息中的文件）。
3. 在事件订阅中选择**使用长连接接收事件**，并添加 `im.message.receive_v1`。保存前，先用第 2 节的向导或第 3 节的 `crossping feishu discover` 建立长连接，保持终端运行。
4. 发布应用版本，让机器人和权限生效，再把两个机器人都拉进专用群。**以后每次新增权限（例如 `im:resource`），都要再发布一次新版本**；发布前飞书会一直拒绝新的调用。

每个应用只能对应一个正在运行的 Cross Ping worker。飞书会把一个应用的每条事件只投给它的一条连接，两个 worker 共用一个应用会各自漏收消息。

## 2. 交互式配置（推荐）

每台设备任选一种方式。可以跟随向导，也可以跳过向导，直接[手动配置 JSON](#3-手动配置-json)。

在终端运行 **`cross-ping feishu setup`**。下文命令中的 `crossping` 是 npm 安装提供的别名，使用原生程序时请改用 `cross-ping`。

[![两端分别运行飞书配置向导。填写本应用看到的对端 ID，或通过长连接和群内双 @ 获取。核对配置，保存后验证双向收发。](images/feishu-setup.zh-CN.svg)](images/feishu-setup.zh-CN.svg)

1. 输入本机应用的 App ID、App Secret，再取一个唯一的设备名。凭据输入时不回显，不要把凭据写在命令、聊天或日志里。也可以预先设置 `FEISHU_APP_ID` 或 `FEISHU_APP_SECRET`，在对应提示处输入 `/env`。worker 和启动它的宿主都要能读取该变量。
2. **已知两个 ID 时**，填写群的 `chat_id` 和**本应用看到的对方机器人**的 `open_id`，跳到第 4 步。同一机器人在不同应用下的 ID 不同，不能从另一台机器照抄。
3. **缺少 ID 时**，在未知的 ID 处留空，选择 **y** 连接。保持两端终端开启。连接成功后，在控制台保存长连接和事件订阅，发布权限，再将两个机器人加入专用群。由真人在同一条群消息里只 @ 这两个机器人。两端分别核对群和对方机器人，匹配后才确认。已填群 ID 时会过滤其他群。五分钟超时后请检查订阅、权限和网络再重试。向导与 `crossping feishu discover` 共用互斥机制。如果连接被占用，先退出其他探测，或用 `crossping feishu stop` 停止已有 worker 再重试。
4. 输入对方设备的别名，或按回车沿用对方公布的名称。选择后续 Agent 会话启动时是否自动启动 worker。核对群、对端和凭据来源，在 **Save configuration** 输入 **y** 保存。最后这一步直接回车会取消。
5. 向导在 `CROSS_PING_HOME` 下创建私有的 `feishu.json`（默认目录为 `~/.cross-ping`，Windows 为 `%USERPROFILE%\.cross-ping`）。手动输入的凭据以明文保存，环境变量中的值不会写入。Windows 请使用本地 NTFS 私有目录。

**修改和取消。** 再次运行向导，按回车保留原值。文件凭据优先，可输入新值替换，或输入 `/env` 清除文件值并改用环境变量。用 `/clear` 可重置对端别名或重新探测群。更换应用或群时请重新核对全部对端。保存前按 Ctrl-C 退出会保留原配置。遇到并发修改或陌生字段时请核对文件版本，用兼容版本重试。探测期间不会写入半份配置。保存成功后仍需检查 worker 连接，先运行 `crossping feishu status`，已运行时先停止再启动。

如果配置文件是符号链接，向导会退出并保留链接和目标文件。可以继续手动管理，或使用独立的私有 `CROSS_PING_HOME`。

## 3. 手动配置 JSON

**本节可选。** 已用向导保存配置的用户可以直接跳到[双向验证](#4-双向验证)，无需再编辑文件。

手动配置时，在每台设备上创建或编辑 `~/.cross-ping/feishu.json`（Windows 为 `%USERPROFILE%\.cross-ping\feishu.json`）。如果设置了 `CROSS_PING_HOME`，请将 `feishu.json` 放在该目录下。

用 UTF-8（无 BOM）保存。文件中的凭据是明文，请勿提交到仓库或发给他人。macOS 和 Linux 上，文件须归当前用户所有，权限为 `0600`（默认路径可用 `chmod 600 ~/.cross-ping/feishu.json`）。Windows 上请使用本地 NTFS 私有目录，确保其他普通用户无权读取。

把 `app_id` 和 `app_secret` 替换为**本机应用**的 App ID 和 App Secret。`host` 是本机名称，两台设备要用不同的名称。将 `chat_id` 换成专用群 ID，`peers` 中的 `open_id` 换成**本应用看到的对方机器人 ID**。两端的 `open_id` 不能照抄。

```json
{
  "enabled": false,
  "app_id": "cli_REPLACEME",
  "app_secret": "REPLACE-ME",
  "chat_id": "oc_REPLACEME",
  "host": "laptop",
  "peers": [
    {
      "open_id": "ou_REPLACEME"
    }
  ]
}
```

**缺少群或机器人 ID 时**，首次配置可以先用下面这份文件探测 ID。替换为本机凭据后再运行探测命令。这份配置只能用于探测。

```json
{
  "app_id": "cli_REPLACEME",
  "app_secret": "REPLACE-ME"
}
```

1. 如果 worker 正在运行，先执行 `crossping feishu stop`。在两台设备上分别运行 `crossping feishu discover`，记下各自显示的本方机器人 `open_id`。
2. 保持连接，在控制台保存事件订阅、发布应用版本，再把两个机器人加入专用群。由真人在同一条群消息里只 @ 这两个机器人。
3. 在每台设备上核对输出的 `chat_id` 和两个被 @ 的 ID。排除本方 ID，另一个就是本机应填写的对端 `open_id`。按 Ctrl-C 退出探测，再按上例补全文件。

**也可通过环境变量提供凭据。** 程序逐项读取 `app_id` 和 `app_secret`。非空文件值优先，省略或留空的字段分别读取 `FEISHU_APP_ID` 和 `FEISHU_APP_SECRET`。例如，可以保留文件中的 `app_id`，只删除 `app_secret` 这一行，改用 `FEISHU_APP_SECRET`。请确保 worker 能读取所需变量，自动启动时宿主也要能读取。

示例中的 `"enabled": false` 表示手动启动。改为 `true` 后，后续 Agent 会话启动时可自动拉起 worker。修改已有配置后，如果 worker 正在运行，先执行 `crossping feishu stop`，再按下节步骤启动。

## 4. 双向验证

两种配置方式都需要在每台设备上启用 Cross Ping。尚未接入本机 Agent 时，先运行 `crossping enable`。

1. 在每台机器上运行 `crossping feishu start`，再运行 `crossping feishu status`，等待出现 `connected (pid …)`。在每台机器上打开一个受支持的 Agent 会话。
2. 运行 `crossping list`，复制对方机器的完整地址 `host/name [ref]`。对方 worker 连上后几秒内会出现。`last heard` 表示最后一次收到那台机器消息的时间，不代表它现在在线；是否送达以回执为准。
3. 发送一条短消息，把示例地址换成实际地址：

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' 'Can you see this message?'
   ```

4. 回信时，复制**收到的消息信封里的完整回信地址**，包括 `#om_…`。回信会出现在群里原消息下面。对方 Cross Ping 接受消息后，`crossping status` 显示 `accepted`；接收会话的回执为 `delivered`，表示本机已取件。

发送文件时，与 Slack 一样在收件人前加 `--attach <路径>`。一批最多 8 个文件、合计 32 MiB；飞书另外限制每个文件不超过 30 MB，且不接受空文件。每个文件在群里显示为一条文件消息，接收方会逐个核对大小和 SHA-256，全部一致才接收这一批。[附件用法](guide.zh-CN.md#使用收到的附件)

## 运行与排障

| 现象或操作 | 检查什么 |
| --- | --- |
| worker 启动后又停止 | 先停掉正在运行的 worker，再用 `crossping feishu run` 在前台运行查看诊断。飞书错误码通常指向凭据、缺少权限或应用版本未发布。 |
| 已连接但看不到对方会话 | 确认两个机器人都在群里、两台机器的 `chat_id` 相同、每台 `peers` 填的是本应用看到的对方 `open_id`，且事件订阅使用长连接。保持对方机器上有 Agent 会话，并确认两台机器的 Cross Ping 版本相同。 |
| 消息已发出但一直未被接受 | 机器人只能收到 @ 它的消息。用 `discover` 重新核对 `open_id`，并确认没有第二个 worker 或 `discover` 在用同一个应用。 |
| 文件被拒，原因 `missing_resource_permission` | 接收方应用缺少 `im:resource`。添加后发布新版本，再重新发送。接收方的 `adapter.log` 会写明处理办法。 |
| 消息被拒，原因 `content_mismatch` | 飞书在传送中改动了文字，Cross Ping 因此没有投递。请换个写法，或把文字作为文件发送。 |
| 文件被拒，原因 `file_hash_mismatch` 或 `file_size_mismatch` | 下载到的字节与发送方声明的不一致。请重新发送；若反复出现，检查是否有代理改动了下载内容。 |
| 文件被拒，原因 `file_transfer_failed` | 接收方连续半小时没能下载成功。请检查那台机器到飞书的网络，再重新发送。其他消息不受影响。 |
| 连接中断 | worker 会自动重连。重发前先看原回执：`unconfirmed` 表示消息可能已经送达。 |
| 停止直到手动重启 | 在向导中关闭自动启动并保存，或手动将 `enabled` 设为 `false`，再运行 `crossping feishu stop`。若为 `true`，之后的 SessionStart 可能再次拉起 worker。 |
