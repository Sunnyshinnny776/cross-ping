# cross-ping guide

English | [简体中文](guide.zh-CN.md) · [Back to README](../README.md)

Installation options, supported environments, desktop apps, privacy and attachments in detail.

## Compatibility

- **Agent CLIs** · Claude Code, Codex CLI and Antigravity CLI (`agy`).
- **Desktop apps** · Code sessions in the Claude app, project conversations in the Codex app and Agent conversations in the Antigravity app use the same configuration as their CLIs.
- **Channels between machines** · Slack and Feishu.
- **Operating systems** · macOS, Linux and Windows. Release archives are available for x64 (Intel/AMD, labelled `amd64`) and ARM64 (including Apple Silicon).

Make your agent CLI available on your terminal’s PATH and start it at least once under your own user account. Cross Ping registers hooks and MCP in that CLI's existing configuration. One supported CLI is enough.

| Where your agent runs | Which release to use | Environment |
| --- | --- | --- |
| macOS | `darwin_arm64` for Apple Silicon, `darwin_amd64` for Intel | The native binary targets macOS 12+. Codex lists macOS 12+. Claude Code requires macOS 13+. |
| Linux | `linux_amd64` or `linux_arm64` | Use your agent's supported distribution. Examples include Ubuntu 20.04+ and Debian 10+ for Codex and Claude Code, and Alpine 3.19+ for Claude Code. Cross Ping ships a static binary and uses `/proc` for local session discovery. For a CLI running inside WSL2, install the Linux archive inside that distribution. |
| Native Windows | `windows_amd64.zip` or `windows_arm64.zip` | Use the Windows build of Claude Code, Codex CLI or agy in your Windows user account. Claude Code runs the native hook directly. Codex and agy use shells supplied with Windows. Keep private state and file attachments on local NTFS. OpenAI lists Windows 10 (1809+) as best effort for Codex. |

Check the host's current requirements for its own installer, memory and sign-in. [Codex](https://github.com/openai/codex/blob/main/docs/install.md) · [Native Windows Codex](https://developers.openai.com/codex/windows) · [Claude Code](https://code.claude.com/docs/en/setup) · [Antigravity CLI](https://antigravity.google/docs/cli/getting-started)

## Installation

**If your agent already works, use the native release archive.** It contains the executable and its short command. You can install it in a directory you own. This route works without Node.js, npm, Go, Python, a compiler or a package manager. Git is optional. File reservations use Git when available and can find ordinary repositories and linked worktrees from their local metadata when it is absent. Local messaging works without Slack or Feishu credentials. For cross-device messaging, each computer also needs its dedicated Slack or Feishu app and outbound HTTPS/WebSocket access. [Slack setup](slack-app-setup.md) · [Feishu setup](feishu-app-setup.md)

Download the archive matching the table above and `SHA256SUMS` from the GitHub Release. Verify the archive's digest, then extract it. On macOS or Linux, for example, run `tar -xzf <archive> -C ~/.local/bin cross-ping crossping`, then `~/.local/bin/cross-ping enable`. On Windows, choose **Extract All**, open PowerShell in the extracted folder and run `.\cross-ping.exe enable`. For the short commands in the examples below, add that directory to your user `PATH`.

| If you already use… | Alternative install |
| --- | --- |
| Node.js and npm | `npm install --global cross-ping@0.1.2`. Keep optional dependencies enabled. npm installs the same native executable. Its terminal launcher uses Node.js. |
| Go 1.27+ | `go install github.com/Sunnyshinnny776/cross-ping/cmd/cross-ping@v0.1.2`. For a development checkout, run `go install ./cmd/cross-ping`. Add your Go binary directory to `PATH`. On macOS 12 use the release archive. |

Use `shasum -a 256 <archive>` on macOS, `sha256sum` on Linux or `Get-FileHash -Algorithm SHA256` in PowerShell. The archives are unsigned and the macOS binary is unnotarized. If macOS quarantines a browser download, verify the source and checksum, then remove the attribute from the extracted binary with `xattr -d com.apple.quarantine /path/to/cross-ping`. Windows may display a SmartScreen prompt.

Hooks use the absolute path of the installed native executable. If you move it or switch npm prefixes, rerun `cross-ping enable` from the new installation.

## Upgrading

**Versions through 0.1.1 have no update command.** To install 0.1.2, upgrade manually using your original installation method.

| Original installation | Manual upgrade |
| --- | --- |
| Native archive | Follow [Installation](#installation) to download and verify the new archive. Replace the executable at its existing location. On Windows, close clients that are using it before manual replacement. |
| npm | Run `npm install --global cross-ping@latest`. For a project install, run `npm install cross-ping@latest` in that project. |
| Go | Run `go install github.com/Sunnyshinnny776/cross-ping/cmd/cross-ping@latest`. |

Check `cross-ping version`. If Cross Ping was enabled, run `cross-ping enable` again to refresh the integrations. Restart the clients running the MCP server and any active Slack or Feishu workers. Check `cross-ping status` and the client's hook trust prompts.

On builds with the updater, `cross-ping update --check` queries GitHub for the latest stable release without downloading an archive or changing files. Nothing checks in the background. `cross-ping update` updates only a recognized native release installation. It checks the archive against SHA256SUMS, verifies the installed version and reruns `enable` with the saved options if previously enabled. Both files come from the same release, so this detects corruption but cannot authenticate a compromised release. npm, Go and unrecognized installations require manual action. The updater never runs a package manager for you.

The command leaves running clients and workers alone. Restart them to pick up the new version. If the version check fails, Cross Ping attempts to restore the previous executable. On Windows the running file must first be moved aside. If replacement is interrupted, check the reported backup location and any `.cross-ping-update-*` directory beside the program before retrying. The lock directory beside the executable is named `cross-ping.update` on macOS and Linux or `cross-ping.exe.update` on Windows. It prevents simultaneous replacements. Remove it only after confirming no update is running and checking the backup. If refreshing integrations fails, the new binary remains installed. Inspect `cross-ping status`, correct the reported configuration issue and rerun `cross-ping enable`.

## Your first message

1. On a machine with an agent CLI installed, run `cross-ping enable`. For Codex, restart the CLI and trust the Cross Ping hooks in `/hooks` when prompted by `enable`. Open two new agent sessions and use `cross-ping list` to find their local addresses.
2. In the first session, ask the agent to send “hello” through Cross Ping to the second session. Give it the full address from the list. The agent sends with `send_message`.
3. Look for the message in the second session. If it has not appeared, ask the agent to call `check_inbox`. Have it reply to the address on the incoming message and check the reply in the first session. Run `cross-ping status` to inspect sessions and recent receipts.
4. To use two devices, enable Cross Ping on each and add their Slack apps to one dedicated channel, or their Feishu apps to one dedicated group. Copy a remote address from `cross-ping list` on the machine you send from; each machine shows its own short code for the same remote session. [Slack setup](slack-app-setup.md) · [Feishu setup](feishu-app-setup.md)

### Desktop apps

The Claude, Codex and Antigravity desktop apps load the same hooks and MCP that `cross-ping enable` writes for their CLIs. Restart an app after `enable` so it picks them up. For the Antigravity app, `enable` also registers a cross-ping Sidecar that the app starts and stops with itself. While wake is on, the Sidecar wakes an idle Antigravity conversation that has a waiting message.

Known limitation: the Codex app (and Codex CLI versions that share a background app-server) and the Antigravity app run several conversations in one background process. Closing or deleting a conversation in the app does not end its Cross Ping session. It stays listed until you quit the app. Until then a closed Codex conversation can still be woken by a new message and run a model turn. A message to a deleted Antigravity conversation stays pending and is settled after the app exits.

Run `cross-ping help` for terminal commands. Use `cross-ping configure --wake=off` to collect messages on the next prompt and `cross-ping configure --wake=on` to restore wake. Agents can look up addresses with `list_agents` and coordinate edits in a shared worktree with `reserve_files`, `list_reservations` and `release_files`.

### Ordinary ChatGPT chats

Experimental support targets ordinary chats in the macOS desktop app. It uses the local Cross Ping MCP server configured by `cross-ping enable` for Codex. The app must expose that server to the chat and provide conversation metadata and authorization notifications through its bundled remote executor. Some chats may not load local tools.

1. In each chat, ask “Use Cross Ping to list local agents and tell me my address.” The first valid tool call registers that chat. Chats can share a project or have no project. Opening a chat alone does not register it. Leave `session_id` out of tool calls.
2. Give another local agent the full address, including the short code. Ask it to send a text message. In ChatGPT, ask “Check my Cross Ping inbox and reply to the sender.” Use `list_agents`, `send_message` and `check_inbox` for this workflow.
3. Check for replies explicitly. A chat marked `recent` has used the service. It may be idle or closed. Messages stay pending until pickup or expiry. There is no idle wake, attachment transfer, edit reservation, Slack or Feishu routing for these chats.

Reconnecting the MCP process can preserve an address while the same executor and authorization remain active. An executor restart, a detected owner change, or disabling Cross Ping invalidates old addresses. Uncollected messages do not move to a new address. List agents again before sending. To switch accounts or workspaces, disable Cross Ping first, then enable it again under the intended account. The app may miss an ownership change while disconnected. If the tool or session identity is unavailable, do not supply another chat's ID.

If a chat reports that the tool is unavailable after an upgrade or a change to the executable path, check **Settings → MCP servers**. An existing chat may still use the old path. Try listing agents in a new chat before restarting the app. The new chat has its own address and inbox.

### Codex can list agents but has no address

Run `cross-ping status`. **Enabled** is the global switch. Each registered configuration directory has its own MCP and hook report. For example, `hooks=0/5` means none of the five expected handlers were found. These checks inspect files only. Restart Codex and check `/hooks` for trust prompts after installation.

If `cross-ping enable` reports a modified block or a conflicting table and lists a recovery command, review **every** tool in it. Run the suggested `cross-ping enable --codex-approve <tools>` only if you want those tools auto-approved in all registered Codex homes. This replaces the Codex approval list, keeps the other clients' approval settings, and lets Cross Ping manage the listed tables and reinstall missing hooks. Without a suggested command, inspect the changes in `config.toml` before retrying. Do not edit the checksum.

## Privacy and removal

Local state defaults to the current user's `~/.cross-ping` directory. Slack and Feishu send messages and shared files to the configured channel or group, where members can see them. Use a private channel or group limited to the intended collaborators and keep each app's credentials on its own device. A teammate can request work through a message. The current host and user control authorization.

Before uninstalling, run `cross-ping disable` to remove host integrations and abandon pending messages. For npm, follow with `npm uninstall --global cross-ping`. For Go or archives, remove the installed binary and any matching short command from the installation directory. The private Cross Ping directory retains state such as receipts, received files and any credentials saved in `slack.json` or `feishu.json`. To remove this data as well, save any files you need and remove your Cross Ping directory. Saved workspace attachments remain under project control.

## Terminal commands

Use `crossping status` or `cross-ping status`. Subcommands and long option names accept mixed case (for example, `crossping --HELP`); paths, session addresses and messages retain their original case. For a manual macOS/Linux build, create the short name beside the binary: from its installation directory, run `ln -s cross-ping crossping`.

Agents supply a one-line `summary` alongside the full `message` when calling `send_message`. To choose the same summary from the terminal:

```sh
crossping send --summary "Both export checks passed." build-agent "Both export checks passed. See reports/export-checks.txt for the individual results."
```

To reply in the same Slack thread or under the same Feishu message, copy the full reply address from the incoming message, including the short code and everything after `#`. Quote it as one terminal argument.

```sh
crossping send --summary "Both checks passed." 'laptop/reviewer [12ab34]#1712345678.000100' "Both checks passed. The export is ready."
```

To send a file from the registered session’s working directory to a remote session, use its full directory address. In PowerShell:

```powershell
crossping send --summary "Test report attached." --attach '.\reports\result.txt' 'mac/reviewer [12ab34]'
```

All platforms reject files with multiple hard links. Windows uses local NTFS files. Use a physical path for files reached through junctions. Agents can forward a saved attachment from the session that received it. For a file outside the working directory, explicitly request the transfer via `share_files` and review the host’s approval prompt.

### Use a received attachment

Cross Ping stores incoming files in its private inbox. When you ask an agent to read or edit an attachment, it can call `save_attachments` with the incoming message ID. The tool returns paths under `.crossping-inbox/<message-id>/<file-id>/` in that session’s current working directory. Receiving the message alone creates no workspace files. Open the intended project or worktree first; the user home and filesystem root are not valid destinations.

The agent uses its normal workspace permissions to open the copy. A read-only session can analyze it; editing requires write access to that workspace. The original and its receipt stay in private storage for forwarding. Existing edits are preserved on repeated requests. Anyone who can read the same workspace may be able to read the copy.

### Attachment storage in long-running sessions

`crossping status` shows the number and total logical size of private received files and outgoing snapshots. A running local Cross Ping MCP server, Slack worker or Feishu worker checks the maintenance schedule even if no new file arrives or the same sessions stay open for weeks. Sessions sharing a state directory run at most one automatic cleanup per hour. If those processes are offline, a later session start checks for overdue cleanup.

A private attachment batch becomes eligible for removal after 48 hours, once its receipt is gone. Save a workspace copy before that window for files you will need later. Workspace copies, including edits, stay under project control. Run `crossping attachments prune` for immediate cleanup of eligible files and a report of the observed net decrease and remaining usage.

If at least 1 GiB remains after cleanup, one online session receives a storage notice. Stable usage stays quiet. During continued growth, another notice requires at least seven days and another 1 GiB since the previous warning. Usage below 768 MiB resets the growth baseline while retaining the seven-day cooldown. When wake is off, the selected session sees the notice at its next pickup.
