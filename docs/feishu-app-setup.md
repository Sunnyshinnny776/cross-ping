# Connect two machines through Feishu

English | [简体中文](feishu-app-setup.zh-CN.md)

Use one self-built Feishu app per machine, both in the same tenant and both added to one dedicated group. Cross Ping uses outbound HTTPS and Feishu's long connection, so no public callback URL is needed. Group members can see the traffic, so keep the group to your collaborators. It carries text messages, replies and files. Lark (`larksuite.com`) tenants are not supported yet.

## 1. Set up each Feishu app

1. In the [Feishu Open Platform](https://open.feishu.cn/app), create a self-built app for each machine with a device-specific name, and add the **Bot** capability.
2. Under permissions, add `im:message.group_at_msg.include_bot:readonly` (group messages that mention the bot, including those sent by other bots), `im:message:send_as_bot` and, for files, `im:resource` (upload and download message files).
3. Under events, choose to receive events through a **long connection** and add `im.message.receive_v1`. The console saves this choice only while a client is connected: complete step 2 below up to `crossping feishu discover`, keep it running, then save.
4. Publish an app version so that the bot and its permissions take effect, and add both bots to the dedicated group. **Whenever you add a permission later, such as `im:resource`, publish a new app version again**; until then Feishu keeps refusing the new calls.

Each app must serve exactly one running Cross Ping worker. Feishu delivers each event to only one of an app's connections, so two workers sharing an app would each miss messages.

## 2. Configure each machine

Run `crossping enable` on each machine. In the Cross Ping home, create `feishu.json` (by default `~/.cross-ping/feishu.json` on macOS/Linux or `%USERPROFILE%\.cross-ping\feishu.json` on Windows; under `CROSS_PING_HOME` if you set it). On macOS/Linux create it with `umask 077` and check that it is yours with mode `0600`. On Windows keep it in your private Cross Ping directory.

Supply the app credentials as `FEISHU_APP_ID` and `FEISHU_APP_SECRET` to the process that starts the worker, or set `app_id` and `app_secret` in this private file. A nonempty JSON value takes precedence. Keep the secret out of source control, chat and logs.

### Find the IDs

A bot's `open_id` differs for every app that sees it, so each machine must learn the other bot's ID as its own app sees it:

1. With only the credentials configured, run `crossping feishu discover` on both machines. Each prints `This app's bot open_id`.
2. Have a person send one message in the group that mentions both bots.
3. Each machine prints the group's `chat_id` and both mentions. The mention matching its own `open_id` is itself; the other one is the peer's `open_id` for this machine.
4. Stop `discover` with Ctrl-C. It refuses to run while the worker runs, because the two would share the app's events.

Then complete `feishu.json` on each machine, with the same `chat_id`, a distinct `host` per machine and the other bot's `open_id` as seen here:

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

An optional `host` in a peer entry fixes the name you use for that machine; otherwise the name it advertises is used. Set it if two machines could advertise the same name: a peer that claims a name already in use is ignored.

## 3. Verify both directions

1. On each machine run `crossping feishu start`, then `crossping feishu status`, and wait for `connected (pid …)`. Open a supported agent session on each machine.
2. Run `crossping list` and copy the other machine's full `host/name [ref]` address. It appears within a few seconds of the other worker connecting. `last heard` is when that machine last sent anything, not a promise that it is online now; the receipt of your message tells you.
3. Send a short message, substituting actual addresses:

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' 'Can you see this message?'
   ```

4. To answer, copy the **full reply address from the received envelope**, including `#om_…`. The reply appears under the original message in the group. `crossping status` shows `accepted` once the other Cross Ping has accepted the message; the receiving session's `delivered` receipt confirms local pickup.

For a file, add `--attach <path>` before the recipient, as with Slack. A batch holds up to eight files and 32 MiB in total; Feishu also limits each file to 30 MB and refuses empty files. Each file appears in the group as a file message, and the receiver checks every file's size and SHA-256 before accepting the batch. [Attachment handling](../README.md#use-a-received-attachment)

## Operation and troubleshooting

| Symptom or task | What to check |
| --- | --- |
| Worker starts and then stops | Stop any running worker, then run `crossping feishu run` in the foreground to see the diagnostic. A Feishu code points to credentials, a missing permission or an unpublished version. |
| Connected but no remote session | Check that both bots are in the group, `chat_id` matches on both machines, each `peers` entry holds the other bot's `open_id` as seen by this app, and the event subscription uses the long connection. Keep an agent session open on the other machine, and run the same Cross Ping version on both. |
| Messages sent but never accepted | The receiving bot gets only messages that mention it. Recheck the `open_id` values with `discover`, and that no second worker or `discover` is using the same app. |
| Files refused with `missing_resource_permission` | The receiving app lacks `im:resource`. Add it, publish a new app version and send again. The receiver's `adapter.log` names the remedy. |
| Message refused with `content_mismatch` | Feishu changed the text on the way, so Cross Ping did not deliver it. Reword the message or send the text as a file. |
| Files refused with `file_hash_mismatch` or `file_size_mismatch` | The downloaded bytes differ from what the sender declared. Send again; if it repeats, check for a proxy that alters downloads. |
| Files refused with `file_transfer_failed` | The receiving machine could not download them for half an hour. Check its connection to Feishu, then send again. Other messages were not affected. |
| Connection interrupted | The worker reconnects by itself. Check the original receipt before resending: `unconfirmed` means the message might have arrived. |
| Stop until manually restarted | Set `enabled` to `false` in `feishu.json`, then run `crossping feishu stop`. With `true`, a later SessionStart can start the worker again. |
