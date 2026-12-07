# Agent Remote Control（ARC）

**在 Claude、ChatGPT 或 Gemini 里规划，交给本机的 Codex、Antigravity 或 DeepSeek Harness 执行。ARC 把两端接成闭环。**

[English](README.md) | **简体中文**

https://github.com/user-attachments/assets/bc58f15f-4d6e-4a0c-a78f-a7661e1ccf33

*30 秒介绍视频 · 支持声音播放。*

[下载 ARC](https://github.com/whzxc/agent-remote-control/releases) · [快速上手](docs/zh-CN/getting-started.md) · [文档](#文档)

## 协作闭环（Loop）

在网页、手机或桌面应用的控制源里讨论和规划。控制源通过 ARC 读取项目当前的文件、Git 状态和任务，再把明确的一轮工作派给你电脑上的 Agent。Agent 完成、失败或需要输入时，结果会回到发起任务的对话。配置好通知的对话由 ARC 唤醒，其他控制源会回查。控制源审查改动，再派发下一轮。Claude Code 云端会话 → Codex 是典型的闭环。通知验证后，Claude 可在派发后结束当轮，收到 ARC 通知再回来继续。

<details>
<summary>查看 ARC 应用界面</summary>

![ARC 首页：Claude、ChatGPT 和 Gemini 连接到 Codex、Antigravity 和 DeepSeek Harness](docs/images/home-overview.png)

</details>

## 控制源

| 控制源 | 接入方式 | 如何接回结果 |
| --- | --- | --- |
| Claude | claude.ai 上的 Claude Code 通过远程链接接入（网页、手机、桌面），本机也可接入 Claude Code 或 Claude Desktop | 通知验证后，ARC 唤醒发起任务的 Claude Code 云端会话 |
| ChatGPT | Chat 或 Work 通过远程链接或 OpenAI Secure Tunnel 接入，取决于可用权限 | Work 可订阅任务事件，Chat 通过有时限的等待回查 |
| Gemini | 在入口可用时，通过 Gemini 自定义应用和 OAuth 远程链接接入 | Gemini 应用会回查结果。同一台电脑上的 Antigravity 可作为独立控制源接入，通知验证后，ARC 会唤醒对应会话 |

Grok、Notion、Slack、Cursor、GitHub Copilot、Raycast、Microsoft Copilot 和自定义 MCP 客户端使用各自支持的传输和认证方式接入，在连接权限范围内共享 ARC 的项目和任务空间。

[Claude](docs/zh-CN/guides/claude.md) · [ChatGPT](docs/zh-CN/guides/chatgpt.md) · [Gemini 和其他客户端](docs/zh-CN/guides/other-clients.md)

## 本机 Agents

| Agent | 集成方式 |
| --- | --- |
| Codex | 原生：macOS 和 Windows 上的 Codex Desktop，或 ARC 后台 App Server（也支持无桌面环境的 Linux） |
| Antigravity | 原生：`agy` CLI 流式返回结果，或通过 Antigravity Desktop 执行并回查原生会话 |
| DeepSeek Harness | ACP：独立安装的 `dsh` CLI，或随桌面应用附带的 CLI |

Pi 也可一起使用，此外还有 19 个内置 ACP Agent，包括 Claude Code、Gemini CLI、Cursor Agent、OpenCode、Kimi 和 Qwen。ARC 复用各 Agent 的原生安装和登录。[本机 Agents（英文）](docs/reference/agents.md)

## 日常协作

- **派发策略**提供各 Agent 的模型与推理强度条件、派发包和历史结果。[派发包](docs/zh-CN/concepts.md)
- **审查**可对已结束的轮次记录通过或返工，并可记录问题数量和备注。[审查操作（英文）](docs/reference/cli.md#local-code-profile)
- **Agent Board**集中显示共享资源上的通知和阻塞项。Agent 也可以交换协作消息。[Agent Board](docs/zh-CN/guides/event-center.md)
- **Device Link**（实验性功能）配对运行 ARC 的电脑，可向已授权设备上的 Agent 派发任务。[连接指南](docs/zh-CN/guides/connections.md)
- **用量环**在首页拓扑中显示 Codex、Claude Code、Antigravity 等可读取的用量。[用量（英文）](docs/reference/subscriptions.md)
- **MCP hub**（实验性功能）将配置过的 MCP 服务器共享给已连接的控制源。[MCP hub](docs/zh-CN/guides/mcp-hub.md)

## 开始使用

在 macOS 13.0 或更新版本的 Apple Silicon Mac 或 Windows x64 上[安装 ARC](docs/zh-CN/installation.md)。打开应用并登录 Codex，然后选择在哪里使用。无桌面环境的 Linux 用法见 [Linux 指南（英文）](docs/reference/linux.md)。

- **本机模式：**添加「Claude Code」或「Claude Desktop」连接，安装配置后重启 Claude。
- **创建中继：**选择「添加连接 → 创建我的中继」，登录 Cloudflare 并等待远程链接就绪。
- **共享中继：**选择「添加连接 → 粘贴中继链接」，粘贴邀请链接。部署者可在 Cloudflare 后台查看经过中继的流量，请只加入你信任的人。

### 添加控制源：三步

1. 选择 Claude、ChatGPT、Gemini 或其他控制源，选定兼容的连接后复制远程链接。
2. 按面板内的路径，在控制源设置里添加该链接。
3. 使用 OAuth 时，回到 ARC，核对浏览器与批准卡片上的四位配对码，再批准。

连接完成后，复制试用提示，让 Codex 回复「连接成功」。[逐步上手](docs/zh-CN/getting-started.md)。可在**添加连接**中选择自有地址或 OpenAI Secure Tunnel。

**本机 Agent：**安装 Antigravity、DeepSeek Harness 或其他 Agent，并在原生程序中登录。在 ARC 中刷新 Agent 发现、启用 Agent，再通过 `guide` 查看可用的 `agent_*` op。

需要本机 Agent 协助安装或配置：

> 在这台电脑上配置 Agent Remote Control，按照 https://raw.githubusercontent.com/whzxc/agent-remote-control/main/skills/arc-setup/SKILL.md 操作。

## 文档

- **开始：**[上手](docs/zh-CN/getting-started.md) · [概念](docs/zh-CN/concepts.md) · [自动配置](docs/zh-CN/auto-setup.md)
- **连接：**[Claude](docs/zh-CN/guides/claude.md) · [ChatGPT](docs/zh-CN/guides/chatgpt.md) · [Gemini 和其他客户端](docs/zh-CN/guides/other-clients.md) · [HTTPS 提供商](docs/zh-CN/guides/connections.md)
- **使用：**[常见问题](docs/zh-CN/faq.md) · [安装、更新、卸载](docs/zh-CN/installation.md) · [Agent Board](docs/zh-CN/guides/event-center.md) · [MCP hub](docs/zh-CN/guides/mcp-hub.md)
- **案例：**[为什么做 ARC](docs/zh-CN/story.md) · [恢复 Codex 客户端登录](docs/zh-CN/stories/codex-client-login-recovery.md)
- **参考（英文）：**[工具](docs/reference/tools.md) · [Agents](docs/reference/agents.md) · [CLI](docs/reference/cli.md) · [OAuth](docs/reference/oauth.md) · [订阅额度](docs/reference/subscriptions.md) · [Linux](docs/reference/linux.md)
- **维护：**[开发规范（英文）](AGENTS.md)

本机 ChatGPT Desktop 面板由独立的 [Usage](https://github.com/whzxc/chatgpt-usage-plugin) 和 [Kanban](https://github.com/whzxc/chatgpt-kanban-plugin) 插件仓库维护。

## 许可证

[MIT](LICENSE)。
