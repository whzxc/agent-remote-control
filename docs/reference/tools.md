# Tool Reference Index

[Home](../../README.md) · [Agents](agents.md) · [CLI](cli.md) · [OAuth](oauth.md) · [Subscriptions](subscriptions.md)

The live MCP `guide` tool, `arc cli guide`, and [`shared/core/catalog.json`](../../shared/core/catalog.json) are the single source of truth for ARC's frozen control-source MCP surface (`guide`, `query`, `act`) and `notification` event surface.

## Frozen MCP Surface

- **`guide`**: Returns Layer-1 operating rules (`<= 4,000` bytes) and on-demand topic contracts (`topic` parameter).
- **`query`**: Read-only catalog operations (`{"op": "<op>", "args": {...}}`).
- **`act`**: Mutating/dispatch operations (`{"op": "<op>", "args": {...}, "requestId": "<uuid>"}`) validated against `shared/core/catalog.json` and ingress/permission rules.
- **`notification`**: Frozen event stream with subscription parameters `{op, args}`.

Discover current operation names, parameter schemas, and examples via `guide` or `arc cli guide --list-sections`.

## Dispatch packs

Read pack hashes with `dispatch_policy` and `view:"full"`. Use `dispatch_pack_update` with the current `expectedPackHash`, or `null` to create a pack. Writes allow up to 1,600 prompt and 600 review characters. Stored packs load with up to 4,000 prompt and 800 review characters. The policy query returns one entry in `packWarnings` per pack above the write budget.

## Waiting

Long-running Agent dispatches use bounded segmented waits (`agent_wait` / `codex_wait`) rather than unbounded blocking calls. Each dispatch returns a persistent ARC `taskId`, upstream `sessionId` (and `turnId` for Antigravity, Pi, and ACP), and structured receipts. Continue waiting or call `agent_read` / `codex_read` until a terminal state is confirmed. See `guide` topic `waiting` and [`shared/core/catalog.json`](../../shared/core/catalog.json) for exact timeout bounds and cursor fields.

## Control-source notifications

Notification delivery is owned by ARC, never by execution Agents. Use `query notify_status` to inspect buckets, backlog, recent batches, and thread ownership, and `act notify_control` to mute/unmute a thread, switch to hourly digests, rebind/unbind targets, or trip/reset a target breaker. All controls are reversible and scoped to existing connection authority. See `guide` topic `notifications`.

## File transfers

File transfer operations enforce workspace/resource boundaries, overwrite guards, SHA-256 content hashes, and byte-range reads/writes without escaping authorized roots. See `guide` topic `files` and `arc cli guide` for exact request fields and limits.

## Device link

Device link operations forward authorized commands between linked ARC hosts with structured receipts, per-device authorization checks, and bounded timeouts. See `guide` topic `device_link` and [CLI](cli.md#device-link).

## Task detail actions

Task detail inspection and follow-up actions (`latest`, diffs, logs, continuation) share the same operation contracts across control sources and `arc cli control`. See `guide` topic `tasks` and [`shared/core/catalog.json`](../../shared/core/catalog.json).

## Pending request routing

Pending approval/permission requests (ACP option selection, Pi extension interactions, Codex command/file approvals) are listed via `*_pending` queries and answered via `*_respond` actions using the exact pending request ID and option/decision payload. Stale or already-resolved requests fail deterministically without side effects. See `guide` topic `approvals`.

## Source conversations

Source conversation queries inspect native Agent session stores read-only across supported runtimes without mutating or migrating upstream storage. Filter arguments, pagination cursors, and bounded previews are defined in `guide` topic `conversations` and [`shared/core/catalog.json`](../../shared/core/catalog.json).

## Antigravity notification targets

Antigravity headless dispatches report terminal status only on the upstream `result` event; notification targets bind to the configured control source or explicit channel target per connection policy. Self-test dispatches use `purpose: "self-test"` and `notify: null`. See [Subscriptions](subscriptions.md) and `guide` topic `notifications`.
