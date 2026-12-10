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

## 2. Configure each machine

Run `crossping enable` on each machine to install the local host integrations. In the Cross Ping home, create `slack.json` as UTF-8 without a byte-order mark. The default is `~/.cross-ping/slack.json` on macOS/Linux or `%USERPROFILE%\.cross-ping\slack.json` on Windows. If you set `CROSS_PING_HOME`, put the file there.

Use the same channel ID on both machines. Give the second device a different discovery name, such as `server`. This example uses environment variables for the tokens:

```json
{
  "enabled": true,
  "discovery": {
    "channel": "C0123456789",
    "name": "laptop"
  }
}
```

Supply `SLACK_APP_TOKEN` and `SLACK_BOT_TOKEN` to the process that starts the worker. For automatic startup the agent host must inherit them too. Alternatively, set the top-level JSON strings `app_token` and `bot_token` in this private file. Each nonempty JSON value takes precedence over its corresponding environment variable. Keep each machine's token pair together and out of source control, chat and logs.

On macOS/Linux, create the file with `umask 077` and check that it belongs to your user with mode `0600` (`chmod 600 ~/.cross-ping/slack.json` for the default path). On Windows, keep it in your private Cross Ping directory on local NTFS and verify that other ordinary accounts have no read access.

### Specify peers explicitly (optional)

For a fixed pair, you can replace `discovery` with `agents`. Configure each device with the **other app’s** channel, bot ID and bot user ID. The other operator can obtain both IDs locally with Slack’s `auth.test` using their own bot token. Exchange the IDs only. Use a unique alias per peer. [Slack auth.test](https://docs.slack.dev/reference/methods/auth.test/)

```json
{
  "enabled": true,
  "agents": [
    {"name": "server", "channel": "C0123456789", "bot_id": "B0123456789", "user_id": "U0123456789", "bridge": true}
  ]
}
```

Keep `bridge` set to `true`: it marks the peer as another Cross Ping adapter.

## 3. Verify both directions

1. On each machine run `crossping slack start`, then `crossping slack status`. Wait for `connected (pid …)`. Open a new supported agent session on each machine so its local registration is available.
2. Run `crossping list` and copy the other machine's full `host/name [ref]` address. If several local sessions are running, copy your sending session's local `name [ref]` as well.
3. Send a short message. Substitute actual addresses for both examples:

   ```sh
   crossping send --from 'writer [a1b2c3]' 'server/reviewer [d4e5f6]' 'Can you see this message?'
   ```

4. Have the recipient collect it with `check_inbox` if needed. For the return message, copy the **full reply address from the received envelope**, including `#thread_ts`. Run `crossping status` to inspect recent receipts. For a bridge peer, `accepted` means the peer bridge accepted the message. The receiving session's `delivered` receipt confirms local pickup.

For a file, add `--attach <path>` before the recipient. A session can send from its registered working directory or forward a received attachment. To share an ordinary absolute path outside that directory, use the agent's `share_files` tool and review the host approval prompt. The batch limit is eight files and 32 MiB total. [Attachment handling](../README.md#use-a-received-attachment)

## Operation and troubleshooting

| Symptom or task | What to check |
| --- | --- |
| Worker starts and then stops | Stop any running worker, then use `crossping slack run` in the foreground to see the diagnostic. Check the local token pair, app installation and scope changes. |
| Connected but no remote session | On both machines verify the channel ID, membership of both apps, history scope and event subscription. Keep a registered agent session open on the other machine; allow time for its roster to refresh. |
| Text works but files fail | Verify both file scopes on both apps and reinstall each changed app. Check the receipt reason and size limit. |
| Connection interrupted | The worker retries. Watch `crossping slack status` for a return to `connected`. Check the original receipt before resending: `unconfirmed` means the message might have arrived. Use the original envelope address to continue its thread. |
| Stop until manually restarted | Set `enabled` to `false` in `slack.json`, then run `crossping slack stop`. With `true`, a later SessionStart can start the worker again. Manual start still requires global `crossping enable`. |
