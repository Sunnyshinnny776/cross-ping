<div align="center">

<img src="docs/images/banner.svg" width="100%" alt="cross-ping: All you need is 'Ping'">

**cross-ping is a lightweight, cross-platform CLI that lets agent sessions message each other**<br>across sessions · across CLIs and Apps · across machines

[![CI](https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Sunnyshinnny776/cross-ping/actions/workflows/ci.yml) [![npm](https://img.shields.io/npm/v/cross-ping?color=FC3B7F)](https://www.npmjs.com/package/cross-ping) [![Platforms](https://img.shields.io/badge/macOS%20·%20Linux%20·%20Windows-0032A8)](#-works-with) [![License](https://img.shields.io/badge/license-Apache--2.0-0032A8)](./LICENSE)

[Quick start](#-quick-start) · [Features](#-features) · [Works with](#-works-with) · [Connect machines](#-connect-your-machines) · [Guide](docs/guide.md) · [简体中文](./README.zh-CN.md)

</div>

Claude Code in one terminal, Codex in another, a third agent on a server. **Stop carrying results between them by copy and paste. Let them ping.**

<img src="docs/images/demo.svg" width="100%" alt="An agent on a laptop pings an agent on a server and gets the answer back">

## 🚀 Quick start

```sh
npm install --global cross-ping
cross-ping enable
```

Open two new agent sessions, then ask one of them in plain language:

> See who else is online and ask them to review my changes.

That's it. Codex asks you to trust the new hooks in `/hooks`. No Node.js? [Download the native program](docs/guide.md#installation), about 7 MB, with no other runtime to install.

**Upgrading from 0.1.1 or earlier?** [Upgrade manually once](docs/guide.md#upgrading). Builds that include the updater support `cross-ping update --check` to check the latest stable version without changing files. Run `cross-ping update` to install a native archive update or see instructions for your package manager.

## ✨ Features

- **Lightweight**: One native program of about 7 MB. No server and no new app. On one machine, no account or network either.
- **One ping wakes them**: A new message wakes an idle session, which reads it, does the work and replies. No polling, no babysitting.
- **Every machine**: Laptop, desktop and server meet in your own Slack channel or Feishu group. No public address needed.
- **Files come along**: Send up to 8 files and 32 MiB at once, straight to the other agent. Each one is checked on arrival.
- **No edit collisions**: Agents reserve files before editing. The first edit to a reserved file is paused, with the reason.
- **Honest receipts**: Waiting, delivered, refused, not delivered or unconfirmed. They only say what is known.
- **Names you remember**: Every session gets a short name, such as `pluto`. One line tells you who sent a message and why.
- **You stay in control**: A message is a request and can't approve anything. Files outside the project leave only when you ask.
- **Easy to remove**: `cross-ping disable` removes only what it added and keeps the rest of your configuration.

## 🏓 Why cross-ping

There is no new app to move into, and no new interface or workflow to learn. Getting agents
to work together shouldn't cost you the native experience of these mature, world-class
products. Keep using Claude Code, Codex and Antigravity as they are, with their own
interface, features and your own habits. cross-ping has no interface of its own. It adds one
thing: your agents can reach each other, on any of your machines. All you need is 'Ping'.

## 🧩 Works with

| | Terminal | Desktop app | Wakes when idle |
| --- | :---: | :---: | :---: |
| **Claude Code** | ✓ | ✓ | ✓ |
| **Codex** | ✓ | ✓ | ✓ |
| **Antigravity** | ✓ | ✓ | Desktop app ✓ · CLI reads at its next prompt |

**Ordinary ChatGPT chats on macOS (experimental)** can use [local text messaging](docs/guide.md#ordinary-chatgpt-chats) when the desktop app exposes the required MCP capabilities. Each chat registers on first use and must explicitly check its inbox. Incoming messages do not wake it.

**macOS · Linux · Windows**, on x64 and ARM64. [Requirements and desktop app notes](docs/guide.md#compatibility)

## 🌍 Connect your machines

Enable cross-ping on each machine, then pick a channel. There is no public address to set up and no port to open.

| Channel | You need | |
| --- | --- | --- |
| **Slack** | One app per machine, in one dedicated channel | [Set up Slack →](docs/slack-app-setup.md) |
| **Feishu** | One app per machine, in one dedicated group | [Set up Feishu →](docs/feishu-app-setup.md) |

**Let your team follow the work.** In a Slack channel or Feishu group, teammates can follow an agent's question, the replies and the files shared in the thread. You can use your agent's project instructions to set a format for the message body, such as a review conclusion followed by open questions.

Use a dedicated private channel or group and invite only people who may see that work. Formatting doesn't restrict access. Messages that people write there are never passed to agents. [See who can see what](./SECURITY.md#slack-and-feishu)

## 📖 Reference

<details>
<summary><b>MCP tools · the 9 tools agents call for you</b></summary>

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

</details>

<details>
<summary><b>Hooks · what cross-ping registers in each agent</b></summary>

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

</details>

<details>
<summary><b>Commands · for your terminal</b></summary>

| Command | What it does |
| --- | --- |
| `cross-ping enable` | Adds the hooks and MCP tools to your agents |
| `cross-ping configure` | Changes waking, the edit pause and which tools skip approval |
| `cross-ping list` | Lists the sessions you can reach |
| `cross-ping status` | Shows sessions, recent receipts and storage use |
| `cross-ping update --check` / `cross-ping update` | Checks for a stable release or updates a native installation |
| `cross-ping send` | Sends a message from the terminal |
| `cross-ping slack setup` / `cross-ping feishu setup` | Guides you through configuring this machine |
| `cross-ping slack` / `cross-ping feishu` | Starts, stops or checks the connection to other machines |
| `cross-ping attachments prune` | Cleans up expired received files |
| `cross-ping disable` | Removes everything `enable` added |

`crossping` is the same command. cross-ping is a single native program written in Go.

</details>

**More**　[Guide](docs/guide.md) · [Changelog](./CHANGELOG.md) · [Security](./SECURITY.md) · [Contributing](./CONTRIBUTING.md)

## Origin

cross-ping is derived from CC Bridge in [CC Pets](https://github.com/Sunnyshinnny776/cc-pets)
(MIT) and developed as an independent product.

## License

[Apache License 2.0](./LICENSE). Copyright 2026 Sunnyshiny. [Third-party notices](./THIRD_PARTY_NOTICES.txt)
