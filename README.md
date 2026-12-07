# Agent Remote Control (ARC)

**Plan in Claude, ChatGPT or Gemini. Execute with Codex, Antigravity or DeepSeek Harness on your own computer. ARC closes the loop between them.**

**English** | [简体中文](README.zh-CN.md)

https://github.com/user-attachments/assets/1f1510a0-6e35-4d47-986a-6c86952e4693

*30-second intro · sound on.*

[Download ARC](https://github.com/whzxc/agent-remote-control/releases) · [Getting started](docs/getting-started.md) · [Documentation](#documentation)

## The Loop

Discuss and plan in a control source on the web, your phone or a desktop app. Through ARC it reads the project's current files, Git state and tasks, then dispatches a concrete round to an Agent on your computer. When the Agent finishes, fails or needs input, the result comes back to that conversation. ARC wakes it when notifications are set up, and other sources check back. The source reviews the changes and sends the next round. Claude Code cloud → Codex is the signature loop. With notifications verified, Claude can end its turn after dispatch and ARC brings it back to continue.

<details>
<summary>Explore the ARC app</summary>

![ARC home: Claude, ChatGPT and Gemini connected to Codex, Antigravity and DeepSeek Harness](docs/images/home-overview.png)

</details>

## Control sources

| Source | Connect | Result comes back |
| --- | --- | --- |
| Claude | Claude Code on claude.ai via a remote link (web, mobile, desktop); Claude Code or Claude Desktop locally | ARC wakes the initiating Claude Code cloud session after notification delivery is verified |
| ChatGPT | Chat or Work via a remote link or OpenAI Secure Tunnel, where available | Work can subscribe to task events; Chat checks back with bounded waits |
| Gemini | Gemini app via a custom app and an OAuth remote link, where available | The Gemini app checks back. Antigravity on the same computer connects as its own source, and ARC wakes its conversation once notifications are verified |

Grok, Notion, Slack, Cursor, GitHub Copilot, Raycast, Microsoft Copilot and custom MCP clients connect with their supported transport and authentication and share ARC's project and task namespace, subject to connection permissions.

[Claude](docs/guides/claude.md) · [ChatGPT](docs/guides/chatgpt.md) · [Gemini and others](docs/guides/other-clients.md)

## Local Agents

| Agent | Integration |
| --- | --- |
| Codex | Native: Codex Desktop on macOS and Windows, or ARC's background App Server (also on headless Linux) |
| Antigravity | Native: `agy` CLI with streamed results, or Antigravity Desktop with native conversation readback |
| DeepSeek Harness | ACP: the `dsh` CLI, standalone or bundled with the desktop app |

Pi also runs alongside them, as do 19 other built-in ACP Agents including Claude Code, Gemini CLI, Cursor Agent, OpenCode, Kimi and Qwen. ARC reuses each Agent's native installation and login. [Local Agents](docs/reference/agents.md)

## Built for everyday use

- **Routing policy** provides per-Agent model and effort criteria, dispatch packs and outcome history. [Dispatch packs](docs/reference/tools.md#dispatch-packs)
- **Reviews** record pass or rework on a finished turn, with optional defect counts and notes. [Review operations](docs/reference/cli.md#local-code-profile)
- **Agent Board** surfaces notices and blockers on shared resources. Agents can also exchange coordination messages. [Agent Board](docs/guides/event-center.md)
- **Device Link** (experimental) pairs ARC computers and dispatches to authorized Agents on linked devices. [Connections](docs/guides/connections.md#homepage-modes-and-paired-devices)
- **Quota rings** show available usage readings for Codex, Claude Code, Antigravity and more on the home topology. [Subscriptions](docs/reference/subscriptions.md)
- **MCP hub** (experimental) shares configured MCP servers with connected control sources. [MCP hub](docs/guides/mcp-hub.md)

## Get started

[Install ARC](docs/installation.md) on Apple Silicon with macOS 13.0 or later, or on Windows x64. Open it, sign in to Codex, and choose where to use it. For a server without a desktop, see [headless Linux](docs/reference/linux.md).

- **Local mode:** add a **Claude Code** or **Claude Desktop** connection, install its configuration, then restart Claude.
- **Create a relay:** choose **Add connection → Create my relay**, sign in to Cloudflare and wait for the remote link.
- **Shared relay:** choose **Add connection → Paste relay link** and paste the invite. The relay host can inspect relayed traffic in Cloudflare. Only join someone you trust.

### Add a control source in three steps

1. Choose Claude, ChatGPT, Gemini or another control source. Select a compatible connection and copy its remote link.
2. Follow the panel’s path to add the link in that control source’s settings.
3. For OAuth, return to ARC, compare the four-character pairing codes in your browser and approval card, and approve.

Copy the suggested prompt to have Codex reply “Connected.” [Step-by-step guide](docs/getting-started.md). Find own addresses and OpenAI Secure Tunnel under **Add connection**.

**Local Agents:** install Antigravity, DeepSeek Harness or another Agent and sign in natively. In ARC, refresh Agent discovery, enable the Agent, then check `guide` for the available `agent_*` ops.

For help from a local Agent with installation or setup:

> Set up Agent Remote Control on this computer. Follow https://raw.githubusercontent.com/whzxc/agent-remote-control/main/skills/arc-setup/SKILL.md

## Documentation

- **Start:** [Getting started](docs/getting-started.md) · [Concepts](docs/concepts.md) · [Automatic setup](docs/auto-setup.md)
- **Connect:** [Claude](docs/guides/claude.md) · [ChatGPT](docs/guides/chatgpt.md) · [Gemini and others](docs/guides/other-clients.md) · [HTTPS providers](docs/guides/connections.md)
- **Use:** [FAQ](docs/faq.md) · [Install, update, uninstall](docs/installation.md) · [Agent Board](docs/guides/event-center.md) · [MCP hub](docs/guides/mcp-hub.md)
- **Stories:** [Why ARC](docs/story.md) · [Recovering a Codex client login](docs/stories/codex-client-login-recovery.md)
- **Reference (English):** [Tools](docs/reference/tools.md) · [Agents](docs/reference/agents.md) · [CLI](docs/reference/cli.md) · [OAuth](docs/reference/oauth.md) · [Subscriptions](docs/reference/subscriptions.md) · [Linux](docs/reference/linux.md)
- **Contribute:** [Development conventions](AGENTS.md)

Local ChatGPT Desktop panels live in the independent [Usage](https://github.com/whzxc/chatgpt-usage-plugin) and [Kanban](https://github.com/whzxc/chatgpt-kanban-plugin) plugin repositories.

## License

[MIT](LICENSE).
