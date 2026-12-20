# Connect two machines through Feishu

English | [简体中文](feishu-app-setup.zh-CN.md)

Use one self-built Feishu app per machine, both in the same tenant and both added to one dedicated group. Cross Ping uses outbound HTTPS and Feishu's long connection, so no public callback URL is needed. Group members can see the traffic, so keep the group to your collaborators. It carries text messages, replies and files. Lark (`larksuite.com`) tenants are not supported yet.

## 1. Set up each Feishu app

1. In the [Feishu Open Platform](https://open.feishu.cn/app), create a self-built app for each machine with a device-specific name, and add the **Bot** capability.
2. Under permissions, add `im:message.group_at_msg.include_bot:readonly` (group messages that mention the bot, including those sent by other bots), `im:message:send_as_bot` and, for files, `im:resource` (upload and download message files).
3. Under events, choose to receive events through a **long connection** and add `im.message.receive_v1`. Before saving, start discovery with the wizard in section 2 or `crossping feishu discover` in section 3. Keep the connection open while you save.
4. Publish an app version so that the bot and its permissions take effect, and add both bots to the dedicated group. **Whenever you add a permission later, such as `im:resource`, publish a new app version again**; until then Feishu keeps refusing the new calls.

Each app must serve exactly one running Cross Ping worker. Feishu delivers each event to only one of an app's connections, so two workers sharing an app would each miss messages.

## 2. Interactive setup (recommended)

Choose one method per machine. Follow the prompts below or skip to [manual JSON configuration](#3-manual-json-configuration).

Run **`cross-ping feishu setup`** in a terminal. The commands below use the npm alias `crossping`. For the native binary, use `cross-ping` instead.

[![Run setup on both machines. Enter the other bot’s ID as seen by this app, or discover it by mentioning both bots. Review, save and test a reply.](images/feishu-setup.svg)](images/feishu-setup.svg)

1. Enter this machine’s App ID and App Secret at the hidden prompts, then choose a unique device name. Never put credentials in commands, chats or logs. To use `FEISHU_APP_ID` or `FEISHU_APP_SECRET`, set it in the environment and enter `/env` at that prompt. The worker and the host starting it must inherit the variable.
2. **If you know both IDs**, enter the group’s `chat_id` and the other bot’s `open_id` **as seen by this app**. Skip to step 4. Each app sees different IDs for the same bot. Never copy an ID from the other machine.
3. **To find IDs**, leave an unknown ID blank and choose **y** to connect. Keep both terminals open. Once connected, save the long connection and event subscription in the console, publish permissions and add both bots to the group. Have a person send one message mentioning exactly the two bots. Confirm the group and the other bot on each machine only if they match your intended pair. A known group ID filters out other groups. If discovery times out after five minutes, check the subscription, permissions and network, then retry. Discovery uses the same exclusive connection as `crossping feishu discover`. Exit any other discovery or stop the existing worker with `crossping feishu stop` before retrying.
4. Set an optional alias for the other device or press Enter to use its advertised name. Choose automatic startup for future agent sessions if wanted. Review the group, peers and credential sources. Type **y** at **Save configuration** to save. Enter at this final prompt cancels.
5. Setup creates a private `feishu.json` under `CROSS_PING_HOME` (default `~/.cross-ping`, or `%USERPROFILE%\.cross-ping` on Windows). Typed credentials are stored in plain text. Environment values are never copied into the file. Use private local NTFS storage on Windows.

**Change or cancel.** Rerun setup. Enter keeps existing values. File credentials take precedence, so type a replacement or use `/env` to remove a file value. Use `/clear` to reset a peer alias or rediscover the group. Recheck all peers when changing apps or groups. Ctrl-C before saving preserves the original file. For concurrent changes or unfamiliar fields, check the file version and retry with a compatible CLI. Discovery does not save a partial configuration. A saved file does not confirm a worker connection. Check `crossping feishu status` and stop an existing worker before restarting it.

If the configuration is a symbolic link, setup leaves both the link and its target untouched. Continue managing it manually or use a separate private `CROSS_PING_HOME`.

## 3. Manual JSON configuration

**Optional.** If you saved the configuration with the wizard, skip to [verification](#4-verify-both-directions). You can leave the file as it is.

For manual setup, create or edit `~/.cross-ping/feishu.json` on each machine (`%USERPROFILE%\.cross-ping\feishu.json` on Windows). If you set `CROSS_PING_HOME`, put `feishu.json` in that directory instead.

Save as UTF-8 without a BOM. Credentials in this file are plain text. Keep it out of source control and never share it. On macOS and Linux, your account must own the file and its mode must be `0600` (use `chmod 600 ~/.cross-ping/feishu.json` for the default path). On Windows, use a private local NTFS directory that other ordinary users cannot read.

Replace `app_id` and `app_secret` with **this machine’s** App ID and App Secret. Give each machine a distinct `host`. Replace `chat_id` with the dedicated group ID. Under `peers`, use the **other bot’s `open_id` as seen by this app**. Each app sees different IDs, so obtain them separately.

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

**If you need the group or bot IDs**, you can start with the file below on a new installation. Replace the placeholders with this app’s credentials. This file is sufficient only for discovery.

```json
{
  "app_id": "cli_REPLACEME",
  "app_secret": "REPLACE-ME"
}
```

1. If the worker is running, stop it with `crossping feishu stop`. Run `crossping feishu discover` on both machines. Note each app’s own bot `open_id`.
2. Keep both connections open. Save the event subscription in the console, publish the app version and add both bots to the dedicated group. Have a person mention exactly those two bots in one group message.
3. On each machine, check the printed `chat_id` and both mentions. Exclude this app’s own ID and use the other mention’s `open_id` for the peer. Press Ctrl-C to exit discovery, then complete the file as shown above.

**Environment variables.** Each nonempty file value takes precedence. Omit or leave `app_id` or `app_secret` empty to read `FEISHU_APP_ID` or `FEISHU_APP_SECRET`, respectively. For example, keep `app_id` in the file and omit `app_secret` to supply just the secret through the environment. The worker and any host starting it automatically must inherit those variables.

The example uses `"enabled": false` for manual startup. Set it to `true` to allow new agent sessions to start the worker automatically. After editing a running worker’s configuration, run `crossping feishu stop` before starting it again below.

## 4. Verify both directions

Both methods require Cross Ping to be enabled on each machine. If you haven’t installed the local host integrations yet, run `crossping enable` first.

1. On each machine run `crossping feishu start`, then `crossping feishu status`, and wait for `connected (pid …)`. Open a supported agent session on each machine.
2. Run `crossping list` and copy the other machine's full `host/name [ref]` address. It appears within a few seconds of the other worker connecting. `last heard` is when that machine last sent anything, not a promise that it is online now; the receipt of your message tells you.
3. Send a short message, substituting actual addresses:

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' 'Can you see this message?'
   ```

4. To answer, copy the **full reply address from the received envelope**, including `#om_…`. The reply appears under the original message in the group. `crossping status` shows `accepted` once the other Cross Ping has accepted the message; the receiving session's `delivered` receipt confirms local pickup.

For a file, add `--attach <path>` before the recipient, as with Slack. A batch holds up to eight files and 32 MiB in total; Feishu also limits each file to 30 MB and refuses empty files. Each file appears in the group as a file message, and the receiver checks every file's size and SHA-256 before accepting the batch. [Attachment handling](guide.md#use-a-received-attachment)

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
| Stop until manually restarted | Turn off automatic startup in the wizard or set `enabled` to `false` in the file, then run `crossping feishu stop`. With `true`, a later SessionStart can start the worker again. |
