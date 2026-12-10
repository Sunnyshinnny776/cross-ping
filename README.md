<h1 align="center">
  <img src="docs/images/banner.svg" width="100%" alt="cross-ping: All you need is 'Ping'">
</h1>

<p align="center">
  <a href="https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml"><img src="https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://www.npmjs.com/package/cross-ping"><img src="https://img.shields.io/npm/v/cross-ping" alt="npm"></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="License: Apache 2.0"></a>
</p>

<p align="center">English | <a href="./README.zh-CN.md">简体中文</a></p>

cross-ping is a cross-platform CLI that lets agent sessions message each other —
across sessions, across CLIs and Apps, across machines.

You may have Claude Code open in one terminal, Codex in another and a third agent on a
server. Each works alone, and you carry results between them by copy and paste. With
cross-ping they find each other, hand over work, send files and reply, while you keep
working in whichever session you like. Just ask in plain language: “ask the reviewer on my
server to check this branch”.

| | What happens |
| --- | --- |
| **You**, in Claude Code on your laptop | “Ask the reviewer on my server to check the login branch.” |
| **Codex**, idle on the server | Wakes up, reads the request, reviews the branch and replies |
| **Claude Code**, on your laptop | Receives the answer in the same conversation and carries on |

## Why cross-ping

There is no new app to move into, and no new interface or workflow to learn. Getting agents
to work together shouldn't cost you the native experience of these mature, world-class
products. Keep using Claude Code, Codex and Antigravity as they are, with their own
interface, features and your own habits. cross-ping has no interface of its own. It adds one
thing: your agents can reach each other, on any of your machines. All you need is 'Ping'.

It connects to each agent through the hooks and MCP support that agent documents. It types
nothing into your terminals and changes no transcripts. Messages on one machine need no
network or account. Between machines they travel through a Slack channel or Feishu group
that you own, so there is no cross-ping server.

## Features

**Messaging**

- Claude Code, Codex and Antigravity sessions find and message each other in any combination,
  in the terminal and in their desktop apps.
- A new message wakes an idle session, which reads it and can reply on its own. An idle
  Antigravity CLI session reads it at its next prompt.
- Every session gets a short readable name, such as `pluto`, which you can change.
- Each message shows you one line saying who sent it and what it is about.
- Receipts tell you what is known: waiting, delivered, refused, not delivered or unconfirmed.
- An agent can ask to be told once when another local session becomes idle.

**Between machines**

- Sessions on macOS, Linux and Windows discover each other through [Slack](docs/slack-app-setup.md)
  or [Feishu](docs/feishu-app-setup.md), with no public address or open port.
- Replies stay under the original message and return to the session that sent it.
- Send up to 8 files and 32 MiB at once; Feishu limits each file to 30 MB. Every file is
  checked before it is accepted.
- The connection runs in the background, reconnects after sleep or network loss, and can
  start with your agent.

**Working in the same repository**

- Agents reserve files or folders before editing and see who holds the rest.
- The first edit to a file another session reserved is paused once, with the holder's name
  and reason.

**Staying in control**

- A message is a request from a teammate. It can't approve anything on the receiving side.
- Files outside a session's working directory are sent only when you ask, with the agent's
  own approval prompt.
- People's messages in the Slack channel or Feishu group are never passed to agents.
- `disable` removes what `enable` added and keeps the rest of your configuration.

### MCP tools

Agents call these tools for you.

| Tool | What it does |
| --- | --- |
| `list_agents` | Lists the sessions you can reach, on this machine and others |
| `send_message` | Sends a message or reply, with files for a session on another machine |
| `check_inbox` | Reads new messages now |
| `save_attachments` | Saves received files into the working directory |
| `share_files` | Sends files from outside the working directory, only at your request |
| `set_name` | Renames the agent's own session, only at your request |
| `reserve_files` | Reserves files or patterns for 30 minutes by default, up to 8 hours |
| `list_reservations` | Shows who has reserved what in this repository |
| `release_files` | Gives up reservations |

### Hooks

`cross-ping enable` registers these hooks for each agent it finds.

| Hook | Claude Code | Codex | Antigravity | What cross-ping does |
| --- | :---: | :---: | :---: | --- |
| `SessionStart` | ✓ | ✓ | ✓ | Lists the session and tells the agent its own address |
| `UserPromptSubmit` | ✓ | ✓ | | Delivers waiting messages with your prompt |
| `PreInvocation` | | | ✓ | Delivers waiting messages before the model runs |
| `PreToolUse` | ✓ | ✓ | ✓ | Pauses the first edit to a file reserved by another session |
| `Stop` | ✓ | ✓ | ✓ | Marks the session idle |
| `SessionEnd` | ✓ | ✓ | | Takes the session off the list |

To wake an idle session, Claude Code runs a background hook, Codex uses `codex queue`, and
the Antigravity app runs a small helper that `enable` registers. Turn off waking with
`--wake=off` and the edit pause with `--edit-guard=off`.

### Commands

| Command | What it does |
| --- | --- |
| `cross-ping enable` | Adds the hooks and MCP tools to your agents |
| `cross-ping configure` | Changes waking, the edit pause and which tools skip approval |
| `cross-ping list` | Lists the sessions you can reach |
| `cross-ping status` | Shows sessions, recent receipts and storage use |
| `cross-ping send` | Sends a message from the terminal |
| `cross-ping slack` / `cross-ping feishu` | Starts, stops or checks the connection to other machines |
| `cross-ping attachments prune` | Cleans up expired received files |
| `cross-ping disable` | Removes everything `enable` added |

`crossping` is the same command. cross-ping is a single native program written in Go.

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

**If your agent already works, use the native release archive.** It contains the executable and its short command. You can install it in a directory you own. This route works without Node.js, npm, Go, Python, a compiler or a package manager. Git is optional. File reservations use Git when available and can find ordinary repositories and linked worktrees from their local metadata when it is absent. Local messaging works without Slack or Feishu credentials. For cross-device messaging, each computer also needs its dedicated Slack or Feishu app and outbound HTTPS/WebSocket access. [Slack setup](docs/slack-app-setup.md) · [Feishu setup](docs/feishu-app-setup.md)

Download the archive matching the table above and `SHA256SUMS` from the GitHub Release. Verify the archive's digest, then extract it. On macOS or Linux, for example, run `tar -xzf <archive> -C ~/.local/bin cross-ping crossping`, then `~/.local/bin/cross-ping enable`. On Windows, choose **Extract All**, open PowerShell in the extracted folder and run `.\cross-ping.exe enable`. For the short commands in the examples below, add that directory to your user `PATH`.

| If you already use… | Alternative install |
| --- | --- |
| Node.js and npm | `npm install --global cross-ping@0.1.0`. Keep optional dependencies enabled. npm installs the same native executable. Its terminal launcher uses Node.js. |
| Go 1.27+ | `go install github.com/Sunnyshinnny776/cross-ping/cmd/cross-ping@v0.1.0`. For a development checkout, run `go install ./cmd/cross-ping`. Add your Go binary directory to `PATH`. On macOS 12 use the release archive. |

Use `shasum -a 256 <archive>` on macOS, `sha256sum` on Linux or `Get-FileHash -Algorithm SHA256` in PowerShell. The archives are unsigned and the macOS binary is unnotarized. If macOS quarantines a browser download, verify the source and checksum, then remove the attribute from the extracted binary with `xattr -d com.apple.quarantine /path/to/cross-ping`. Windows may display a SmartScreen prompt.

Hooks use the absolute path of the installed native executable. If you move it or switch npm prefixes, rerun `cross-ping enable` from the new installation.

## Your first message

1. On a machine with an agent CLI installed, run `cross-ping enable`. For Codex, restart the CLI and trust the Cross Ping hooks in `/hooks` when prompted by `enable`. Open two new agent sessions and use `cross-ping list` to find their local addresses.
2. In the first session, ask the agent to send “hello” through Cross Ping to the second session. Give it the full address from the list. The agent sends with `send_message`.
3. Look for the message in the second session. If it has not appeared, ask the agent to call `check_inbox`. Have it reply to the address on the incoming message and check the reply in the first session. Run `cross-ping status` to inspect sessions and recent receipts.
4. To use two devices, enable Cross Ping on each and add their Slack apps to one dedicated channel, or their Feishu apps to one dedicated group. Copy a remote address from `cross-ping list` on the machine you send from; each machine shows its own short code for the same remote session. [Slack setup](docs/slack-app-setup.md) · [Feishu setup](docs/feishu-app-setup.md)

### Desktop apps

The Claude, Codex and Antigravity desktop apps load the same hooks and MCP that `cross-ping enable` writes for their CLIs. Restart an app after `enable` so it picks them up. For the Antigravity app, `enable` also registers a cross-ping Sidecar that the app starts and stops with itself. While wake is on, the Sidecar wakes an idle Antigravity conversation that has a waiting message.

Known limitation: the Codex app (and Codex CLI versions that share a background app-server) and the Antigravity app run several conversations in one background process. Closing or deleting a conversation in the app does not end its Cross Ping session. It stays listed until you quit the app. Until then a closed Codex conversation can still be woken by a new message and run a model turn. A message to a deleted Antigravity conversation stays pending and is settled after the app exits.

Run `cross-ping help` for terminal commands. Use `cross-ping configure --wake=off` to collect messages on the next prompt and `cross-ping configure --wake=on` to restore wake. Agents can look up addresses with `list_agents` and coordinate edits in a shared worktree with `reserve_files`, `list_reservations` and `release_files`.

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

## Security and contributing

Read the [security policy](./SECURITY.md) before you connect machines: it explains who can see
messages, how to protect app credentials and what agents may do with a message. To report a
problem or send a change, see the [contribution guide](./CONTRIBUTING.md).

## Origin

cross-ping is derived from CC Bridge in [CC Pets](https://github.com/Sunnyshinnny776/cc-pets)
(MIT) and developed as an independent product.

## License

[Apache License 2.0](./LICENSE). Copyright 2026 Sunnyshiny. [Third-party notices](./THIRD_PARTY_NOTICES.txt)
