---
name: arc
description: Dispatch local coding work, observe it, and review the result through Agent Remote Control.
---

# ARC

1. Prefer the bundled local MCP server `agent-remote-control`. Use `guide` for op contracts, `query` for reads, and `act` for changes. If MCP is unavailable, use `arc cli control guide` and `arc cli control <op> --stdin` with the op arguments as JSON. Use the same ARC instance throughout.
2. Read `dispatch_policy` once before selecting an Agent, account, model, effort, or tier. Retain its `criteriaHash` and pass it as `knownCriteriaHash` on later policy reads. Follow the live criteria and packs, the user-authorized scope, and the repository's worktree rules. Use only an assigned lane. Get explicit authorization before dispatching or resuming Claude Code CLI.
3. For push, bind `antigravity_<uuid>` using `notify_control` with `action: "bind"` and the current Antigravity conversation UUID. Run `notification_ack` with the challenge code received in that conversation. Include the returned `antigravity-session` notify object on each dispatch. With push disabled, pass `notify: null` and use bounded waits. Use `inbox_wait` for several outstanding tasks and inspect the task referenced by each event.
4. Read the selected turn and inspect the diff in its assigned lane. Request the summary view for routine reads and waits. Follow `completeEvidence` for full review evidence and open `finalResponseFile` when a local CLI result includes it. Use `arc cli control <op> --output-file <path> --stdin` to export a selected final response. Treat unconfirmed state as unresolved.
5. Send consolidated rework in the same task with `codex_send` or `agent_send`, including the `trigger` required by the live guide. Record the verdict with `codex_review` or `agent_review`. Report repeatable ARC friction through `ax_report` or prepare an issue with `ax_issue_draft`.
