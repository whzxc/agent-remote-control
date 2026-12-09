# 使用 MCP 中枢

把 MCP 服务添加到 ARC 一次，所有已连接的控制源（例如 Claude 或 ChatGPT）就能通过
现有的 ARC 连接使用它们。

## 开启

打开 设置 → 关于 → 实验性功能，开启 **MCP 中枢**。左下角导航胶囊会出现中枢入口。

## 让 Agent 添加服务

在任意已连接的控制源里直接提出：

> 把我现有的 Codex MCP 服务导入 ARC 的 MCP 中枢，并列出它们的工具。

> 把 https://example.com/mcp 这个 MCP 服务添加到 ARC 的 MCP 中枢，Authorization 请求头使用我的 API Key。

Agent 会调用 `mcp_configure`。导入会读取你的 Codex、Claude、Cursor 或 Antigravity 配置，
中枢里已有的同名服务保持不变。ARC 从 `~/.gemini/config/mcp_config.json` 读取 Antigravity 服务。
Streamable HTTP 地址支持 `serverUrl`、`httpUrl` 或 `url`。旧版 SSE 不受支持。
添加后 ARC 会立即连接，并返回工具列表或失败原因。

## 使用工具

直接描述要做的事。控制源通过 `mcp_tools` 查看中枢工具，再用 `mcp_call` 调用。
同一个服务无需在每个控制源里重复添加。

## 管理服务

中枢页面会显示可用的服务和工具数量。用搜索按名称或描述查找服务或工具。
每张服务卡片显示状态、连接方式、已配置的请求头和环境变量名称，以及 ARC 最近一次检查的时间。
展开工具数量可查看每个工具；**只读** 和 **破坏性** 标记来自服务自身的声明。

用开关停用服务，用重新连接按钮重试，用删除按钮移除服务。服务出错时，卡片会说明可能的原因。
选择 **复制修复提示词**，粘贴给已连接的 Agent 来修正配置。**添加服务** 提供导入、
添加远程服务和添加本地命令的现成提示词。命令、地址或凭据的修改交给 Agent 完成。

## 限制

- 中枢是实验性功能，默认关闭。
- 服务在本机以你的权限运行，只添加你信任的服务。
- 支持 stdio 和 Streamable HTTP，不支持旧版 SSE。
- 仅支持 OAuth 的服务需要显式提供 Authorization 请求头。
- 只读和破坏性标记由各服务自行声明，ARC 不做验证。
- ARC 派发的 Agent 继续使用各自的 MCP 配置。
