# 通过飞书连接两台机器

[English](feishu-app-setup.md) | 简体中文

每台机器使用一个飞书企业自建应用，两个应用属于同一租户，并都加入同一个专用群。Cross Ping 只发起出站 HTTPS 和飞书长连接，不需要公网回调地址。群成员能看到收发内容，请只邀请协作者。支持文字消息、回信和文件。暂不支持 Lark（`larksuite.com`）租户。

## 1. 配置每个飞书应用

1. 在[飞书开放平台](https://open.feishu.cn/app)为每台机器各创建一个企业自建应用，名称体现设备，并添加**机器人**能力。
2. 在权限管理中添加 `im:message.group_at_msg.include_bot:readonly`（接收群里 @ 本机器人的消息，包括其他机器人发的）、`im:message:send_as_bot`，以及收发文件所需的 `im:resource`（上传与下载消息中的文件）。
3. 在事件订阅中选择**使用长连接接收事件**，并添加 `im.message.receive_v1`。只有客户端在线时控制台才能保存这一选项：先完成下文第 2 步到 `crossping feishu discover`，保持它运行，再保存。
4. 发布应用版本，让机器人和权限生效，再把两个机器人都拉进专用群。**以后每次新增权限（例如 `im:resource`），都要再发布一次新版本**；发布前飞书会一直拒绝新的调用。

每个应用只能对应一个正在运行的 Cross Ping worker。飞书会把一个应用的每条事件只投给它的一条连接，两个 worker 共用一个应用会各自漏收消息。

## 2. 配置每台机器

在每台机器上运行 `crossping enable`。在 Cross Ping 主目录创建 `feishu.json`：macOS/Linux 默认是 `~/.cross-ping/feishu.json`，Windows 默认是 `%USERPROFILE%\.cross-ping\feishu.json`；如设置了 `CROSS_PING_HOME`，则放在该目录。macOS/Linux 上请用 `umask 077` 创建，并确认文件属于你、权限为 `0600`。Windows 上请放在你的私有 Cross Ping 目录。

应用凭据可以通过环境变量 `FEISHU_APP_ID` 和 `FEISHU_APP_SECRET` 提供给启动 worker 的进程，也可以写在这个私有文件的 `app_id` 和 `app_secret` 中。JSON 中的非空值优先。不要把 Secret 放进代码仓库、聊天或日志。

### 获取 ID

同一个机器人在不同应用眼里的 `open_id` 不同，所以每台机器都要拿到"本应用看到的"对方机器人 ID：

1. 只配好凭据，在两台机器上分别运行 `crossping feishu discover`。每台会打印 `This app's bot open_id`。
2. 请一位成员在群里发一条同时 @ 两个机器人的消息。
3. 每台机器会打印群的 `chat_id` 和两个 @。与本机 `open_id` 相同的是自己，另一个就是本机要填的对端 `open_id`。
4. 用 Ctrl-C 停止 `discover`。worker 运行时 `discover` 会拒绝启动，因为两者会分走同一应用的事件。

然后在每台机器上补全 `feishu.json`：两台的 `chat_id` 相同，`host` 各不相同，`peers` 填本机看到的对方机器人 `open_id`：

```json
{
  "enabled": true,
  "chat_id": "oc_0123456789abcdef",
  "host": "laptop",
  "peers": [
    {"open_id": "ou_0123456789abcdef"}
  ]
}
```

peer 条目里可选的 `host` 用来固定你对那台机器的称呼；不填则使用对方自己通告的名称。如果两台机器可能用同一个名称，请填写：对方自报的名称若已被占用，会被忽略。

## 3. 双向验证

1. 在每台机器上运行 `crossping feishu start`，再运行 `crossping feishu status`，等待出现 `connected (pid …)`。在每台机器上打开一个受支持的 Agent 会话。
2. 运行 `crossping list`，复制对方机器的完整地址 `host/name [ref]`。对方 worker 连上后几秒内会出现。`last heard` 表示最后一次收到那台机器消息的时间，不代表它现在在线；是否送达以回执为准。
3. 发送一条短消息，把示例地址换成实际地址：

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' 'Can you see this message?'
   ```

4. 回信时，复制**收到的消息信封里的完整回信地址**，包括 `#om_…`。回信会出现在群里原消息下面。对方 Cross Ping 接受消息后，`crossping status` 显示 `accepted`；接收会话的回执为 `delivered`，表示本机已取件。

发送文件时，与 Slack 一样在收件人前加 `--attach <路径>`。一批最多 8 个文件、合计 32 MiB；飞书另外限制每个文件不超过 30 MB，且不接受空文件。每个文件在群里显示为一条文件消息，接收方会逐个核对大小和 SHA-256，全部一致才接收这一批。[附件用法](../README.zh-CN.md#使用收到的附件)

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
| 停止直到手动重启 | 把 `feishu.json` 的 `enabled` 设为 `false`，再运行 `crossping feishu stop`。若为 `true`，之后的 SessionStart 可能再次拉起 worker。 |
