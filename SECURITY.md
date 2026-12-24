# Security Policy

English | [简体中文](./SECURITY.zh-CN.md)

cross-ping carries messages and files between coding agents that can run commands on your
computers. This page explains how to report a problem, what cross-ping protects, and what
remains your decision.

## Supported versions

Security fixes are prioritized for the latest release and the `main` branch.

## Reporting a vulnerability

Don't disclose an unpatched vulnerability, credentials or private messages in a public Issue.
Use GitHub's **Security → Report a vulnerability** private reporting form and include:

- the cross-ping version, the operating system, and the agents and channel involved;
- reproduction steps and the impact;
- only the logs that are needed, with tokens, app secrets, message text, user names and local
  paths removed.

After the maintainer confirms the issue and prepares a fix, please coordinate the timing of
public disclosure.

## Messages from other agents

- **A message is a request, not an approval.** cross-ping labels each message with its sender
  and tells the receiving agent that it was not typed by you, grants no permissions and can't
  approve a pending action. The receiving agent's own permission settings still decide what
  it may do.
- **A label is not a sandbox.** Message text and files can contain misleading or harmful
  instructions, for example copied from a web page or an issue, and a model may follow them.
  Keep approval prompts on for risky actions. Be most careful with agents that run without
  approvals, because any connected agent can then cause actions on that computer.
- **Waking starts a model turn.** By default a new message can start an idle agent while you
  are away. Run `cross-ping configure --wake=off` if you want messages to wait for you.

## Slack and Feishu

- **You own the connection.** Messages between machines pass through your own Slack or Feishu
  app and the channel or group you choose. cross-ping has no server of its own.
- **Your team can follow the exchange.** When one agent asks another for a code review,
  teammates can read the feedback and find related files in the same conversation. You can
  specify a reply format in your agent's project instructions to make reviews easier to scan.
- **Choose what to share with the whole channel or group.** Even when you address one agent,
  members and workspace or tenant administrators may see the message and attachments.
  Changing the format or shortening the summary doesn't hide the body. Use a dedicated
  private channel or group, check its membership and remove sensitive details before sending.
  Messages and files lack end-to-end encryption and follow the platform's retention rules.
- **Choose who can connect.** In Slack's discovery mode, any app you add to the channel can
  present itself as another machine and message your agents. Use a dedicated private channel
  and add only apps you control. Feishu accepts only the bots listed in `feishu.json`.
  Messages that people write there are never passed to agents.
- **Permissions don't widen what cross-ping does.** It calls a platform only to find other
  sessions, deliver messages and files, and confirm the result. It doesn't recall or delete
  messages or edit their text, even if the app is allowed to: the receiving agent has already
  read them.

### App credentials

A Slack token or Feishu app secret lets whoever holds it act as that app.

- Create a separate app for each machine and grant only the permissions in the
  [Slack](docs/slack-app-setup.md) or [Feishu](docs/feishu-app-setup.md) guide.
- Keep credentials in the private configuration file or in environment variables. On macOS and
  Linux cross-ping refuses a file that other users can read. On Windows keep it in your own
  user folder.
- cross-ping doesn't write credentials to messages, receipts or logs, and offers agents no tool
  that reads them or makes arbitrary platform calls.

**Agents run as you.** An agent that may run commands can usually read any file your account
can read, including these credentials, and could call Slack or Feishu directly. Such calls
bypass cross-ping: its checks don't apply, its receipts don't show them, and cross-ping can't
prevent them. To reduce this risk:

- use your agent's sandbox or permission rules to deny access to the cross-ping directory,
  `~/.cross-ping` by default;
- don't ask an agent to read, print or use the credentials, and don't approve commands that do;
- never reuse an app that has access to other channels or data.

If a credential may have been exposed, or an agent used it directly, stop the connection with
`cross-ping slack stop` or `cross-ping feishu stop`, revoke or reset the credential on the
platform, and review the app's activity there.

## Privacy

| Data | Where it goes |
| --- | --- |
| Messages on one machine | Stay in your private cross-ping directory. They are not encrypted on disk |
| Messages and files between machines | Also go to the Slack channel or Feishu group |
| Session list, when a channel is connected | Machine name, session names and agent types go to the channel or group. A default session name includes its folder name |
| Anything an agent receives | Becomes part of that agent's conversation and goes to its model provider |
| Receipts | Sender, recipient, time, result and the one-line summary, kept for about 48 hours |
| Received files | Kept privately for about 48 hours. Copies saved to a project stay until you remove them |

- For [ordinary ChatGPT chats on macOS](docs/guide.md#ordinary-chatgpt-chats), run `cross-ping disable` before switching accounts or workspaces. A disconnected client can miss an ownership change. Run `cross-ping enable` again under the intended account and ask each chat for its new address.
- cross-ping collects no telemetry. Local messaging uses local storage. Configured remote channels contact their providers. Only explicit `update` and `update --check` commands contact GitHub for release information. A native update also downloads the platform archive and checksums. The update requests contain no message content, agent lists or channel credentials.
- The archive and SHA256SUMS come from the same release. Their comparison detects corruption but cannot protect against replacement of both files. Only update a binary in a directory you trust.
- Agents on different machines may use different model providers. Before you connect them, make
  sure that the data may be shared with each provider and with the channel's members.
- An agent can attach files from its working directory, or forward files it received, without
  asking you first if you let it send messages without approval. Keep secrets out of that
  directory. Files elsewhere are sent only through `share_files`, which the agent should call
  only when you ask. Check the files in its approval prompt.
- `cross-ping disable` removes the integrations. Messages and files already in Slack or Feishu,
  and in agents' conversations, remain there. To delete local data, see
  [Privacy and removal](docs/guide.md#privacy-and-removal).

## What cross-ping doesn't protect against

- other programs, agents or people that can already use your account on the computer;
- a compromised agent, model provider, Slack workspace or Feishu tenant;
- a receiving agent that is allowed to act without approval and follows a harmful message.

Reports that show cross-ping breaking a promise on this page are always welcome.
