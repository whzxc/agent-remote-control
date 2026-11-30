---
owners:
  - internal/core/desktop_recovery*.go
  - internal/core/desktop_daemon_*.go
  - internal/core/desktop_handback*.go
  - internal/core/control.go
  - ui/components/DesktopRecoveryNotice.tsx
status: Approved
---
Desktop preparation precedes all native writes for a new macOS or Windows Desktop dispatch. A local restart decision applies to one process creation identity. An independent launch preserves the current Desktop and shares the native Codex home. Recovery results are published on the original receipt.

On macOS task navigation follows the verified daemon and native thread. After a terminal turn, Core releases its subscriptions for idle members of the task subtree without pending interactions. Process exit still triggers handback reconciliation. Writer-lock observations determine handback, and active tasks can reopen on the same daemon.
