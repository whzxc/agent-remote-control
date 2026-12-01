---
owners:
  - internal/core/claude_notify.go
  - internal/core/claude_notify_observer.go
  - internal/core/claude_notify_scheduler.go
  - internal/core/claude_notify_mcp_events.go
  - internal/core/control_observation.go
status: Reviewed
---
Known gap on Observer: merging observations orders them by arrival instead of by evidence time, so a stale read can overwrite newer state. The notification delivery diagram shows the effect.

Native progress uses the latest response item, streaming delta or changed token counters. A running turn becomes stalled after three minutes without activity, from startup or mid-turn. In-progress tools and command executions suspend this diagnostic. Tool completion restarts the inactivity interval. Unchanged token counts provide supporting evidence.

The observer derives Codex asynchronous questions from Desktop IPC or App Server turn items and matches answers by native question identity. An unanswered question can remain deliverable after its originating turn ends. `codex_pending` refreshes the addressed thread and `codex_respond` confirms the answer against native state.
