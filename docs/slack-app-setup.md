# Connect two machines through Slack

English | [简体中文](slack-app-setup.zh-CN.md)

Use one Slack app per machine, installed in the same workspace. Both apps join one dedicated channel. Cross Ping uses outbound HTTPS and a Socket Mode WebSocket. Choose a private channel limited to your collaborators: channel members can see traffic and shared files, and participating apps can advertise sessions and send messages. [Slack Socket Mode setup](https://docs.slack.dev/apis/events-api/using-socket-mode/)

## 1. Set up each Slack app

1. Open [Your Apps](https://api.slack.com/apps), choose **Create New App → From scratch**, give the app a device-specific name and select the workspace. Repeat for the other machine.
2. Under **Socket Mode**, enable Socket Mode. Under **Basic Information → App-Level Tokens**, generate an app token with `connections:write`. Keep the `xapp-` token on the machine that owns this app.
3. Under **OAuth & Permissions → Bot Token Scopes**, add `chat:write` and the history scope for your channel from the table below. For attachments also add `files:read` and `files:write` on both apps.
4. Under **Event Subscriptions**, enable events, add the matching **bot event** below and save. Socket Mode handles delivery without a public request URL.
5. Install each app to the workspace and copy its **Bot User OAuth Token** (`xoxb-`). Reinstall after changing scopes. In the Slack channel, add both apps via **Integrations → Add apps** or `/invite @app-name`. Copy the **channel ID** from channel details.

| Channel used for discovery | Bot history scope | Bot event |
| --- | --- | --- |
| Private | `groups:history` | [`message.groups`](https://docs.slack.dev/reference/events/message.groups/) |
| Public | `channels:history` | [`message.channels`](https://docs.slack.dev/reference/events/message.channels/) |

## 2. Interactive setup (recommended)

Choose one method per machine. Follow the prompts below or skip to [manual JSON configuration](#3-manual-json-configuration).

Run **`cross-ping slack setup`** in a terminal. The commands below use the npm alias `crossping`. For the native binary, use `cross-ping` instead.

[![Run setup on both machines. Discover peers in a dedicated channel or specify fixed peers. Review, save and test a reply.](images/slack-setup.svg)](images/slack-setup.svg)

1. Enter this app’s **App Token** and **Bot User OAuth Token** at the hidden prompts. Never paste them into a command, chat or log. To use `SLACK_APP_TOKEN` or `SLACK_BOT_TOKEN` instead, set it in the environment and enter `/env` for that prompt. The worker and any host starting it must inherit the variable.
2. Press Enter for discovery. Enter the same dedicated channel ID on both machines and choose distinct aliases such as `laptop` and `server`. Skip fixed peers for discovery alone.
3. Choose whether to start the worker automatically on future agent sessions. Review the channel, aliases and credential sources. Type **y** at **Save configuration** to save. Enter at this final prompt cancels.
4. Setup creates a private `slack.json` in `CROSS_PING_HOME` (default `~/.cross-ping`, or `%USERPROFILE%\.cross-ping` on Windows). Typed tokens are stored there in plain text. Environment values are never copied into it. Use a private local NTFS directory on Windows.

**Change or cancel.** Rerun setup. Enter keeps existing values, including file credentials that take precedence over the environment. Enter a replacement token or use `/env` to remove the file value. Use `/clear` for an automatic discovery alias. Ctrl-C before saving leaves the original configuration intact. If setup reports a conflicting edit or unfamiliar fields, check the file version and rerun with a compatible CLI. Setup does not test the connection or restart a running worker. After saving, check `crossping slack status` and stop an existing worker with `crossping slack stop` before starting it again.

### Specify peers explicitly (optional)

For fixed pairing, answer **n** to discovery and enter the **other** machine’s unique lowercase alias, shared channel ID, bot ID (`B…`) and bot user ID (`U…` or `W…`). The other operator can obtain the IDs locally with [Slack auth.test](https://docs.slack.dev/reference/methods/auth.test/) using their bot token. Exchange only the IDs. New peers are Cross Ping adapters. Existing fixed peers keep their bridge setting unless removed.

If the configuration is a symbolic link, setup leaves both the link and its target untouched. Continue managing it manually or use a separate private `CROSS_PING_HOME`.

## 3. Manual JSON configuration

**Optional.** If you saved the configuration with the wizard, skip to [verification](#4-verify-both-directions). You can leave the file as it is.

For manual setup, create or edit `~/.cross-ping/slack.json` on each machine (`%USERPROFILE%\.cross-ping\slack.json` on Windows). If you set `CROSS_PING_HOME`, put `slack.json` in that directory instead.

Save as UTF-8 without a BOM. Credentials in this file are plain text. Keep it out of source control and never share it. On macOS and Linux, your account must own the file and its mode must be `0600` (use `chmod 600 ~/.cross-ping/slack.json` for the default path). On Windows, use a private local NTFS directory that other ordinary users cannot read.

**Discovery.** Replace `app_token` and `bot_token` with this app’s App Token and Bot User OAuth Token. Use the same dedicated channel ID on both machines and a different `discovery.name` for each, such as `laptop` and `server`.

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

**Fixed pairing.** To connect only to specified peers, use this example instead. The tokens still belong to this machine’s app. In `agents`, enter the other machine’s lowercase alias, the shared channel ID and the other app’s `bot_id` and `user_id`. The other operator can get both IDs with [Slack auth.test](https://docs.slack.dev/reference/methods/auth.test/) using their own bot token. Exchange only the IDs. Set `bridge` to `true` for a peer running Cross Ping.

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

**Environment variables.** Each nonempty file value takes precedence. Omit or leave `app_token` or `bot_token` empty to read `SLACK_APP_TOKEN` or `SLACK_BOT_TOKEN`, respectively. The worker and any host starting it automatically must inherit those variables.

The examples use `"enabled": false` for manual startup. Set it to `true` to allow new agent sessions to start the worker automatically. After editing a running worker’s configuration, run `crossping slack stop` before starting it again below.

## 4. Verify both directions

Both methods require Cross Ping to be enabled on each machine. If you haven’t installed the local host integrations yet, run `crossping enable` first.

1. On each machine run `crossping slack start`, then `crossping slack status`. Wait for `connected (pid …)`. Open a new supported agent session on each machine so its local registration is available.
2. Run `crossping list` and copy the other machine's full `host/name [ref]` address. If several local sessions are running, copy your sending session's local `name [ref]` as well.
3. Send a short message. Substitute actual addresses for both examples:

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' 'Can you see this message?'
   ```

4. Have the recipient collect it with `check_inbox` if needed. For the return message, copy the **full reply address from the received envelope**, including `#thread_ts`. Run `crossping status` to inspect recent receipts. For a bridge peer, `accepted` means the peer bridge accepted the message. The receiving session's `delivered` receipt confirms local pickup.

For a file, add `--attach <path>` before the recipient. A session can send from its registered working directory or forward a received attachment. To share an ordinary absolute path outside that directory, use the agent's `share_files` tool and review the host approval prompt. The batch limit is eight files and 32 MiB total. [Attachment handling](guide.md#use-a-received-attachment)

## Operation and troubleshooting

| Symptom or task | What to check |
| --- | --- |
| Worker starts and then stops | Stop any running worker, then use `crossping slack run` in the foreground to see the diagnostic. Check the local token pair, app installation and scope changes. |
| Connected but no remote session | On both machines verify the channel ID, membership of both apps, history scope and event subscription. Keep a registered agent session open on the other machine; allow time for its roster to refresh. |
| Text works but files fail | Verify both file scopes on both apps and reinstall each changed app. Check the receipt reason and size limit. |
| Connection interrupted | The worker retries. Watch `crossping slack status` for a return to `connected`. Check the original receipt before resending: `unconfirmed` means the message might have arrived. Use the original envelope address to continue its thread. |
| Stop until manually restarted | Turn off automatic startup in the wizard or set `enabled` to `false` in the file, then run `crossping slack stop`. With `true`, a later SessionStart can start the worker again. Manual start still requires global `crossping enable`. |
