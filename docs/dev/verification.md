# Verification

[Acceptance](acceptance.md) · [Development](development.md)

MUST means a requirement. SHOULD means the default unless a concrete task-specific reason justifies an exception. MAY means an option.

ARC verifies changes with static checks and acceptance. It has no unit, integration, snapshot, approval or mutation suites. Adding `_test.go` files, `node --test` suites, approval snapshots or mutation runs requires explicit user authorization for the task.

## Checks

```sh
npm run check
```

`check` MUST pass before committing and before a release build. It starts no Core, browser or network service and reads no ARC state. It runs:

- TypeScript for `ui/`.
- `go vet` for darwin, linux and windows, each with the default and `arcfixture` tags.
- Go formatting.
- UI style, consumer, motion and token policies (`tooling/check-ui-styles.mjs`).
- The frozen MCP surface: the names, input schemas and annotations of `guide`, `query` and `act`, and the `notification` event envelope, compared with `tooling/frozen-mcp-surface.json`. Every advertised operation input schema MUST compile.
- Document budgets: `AGENTS.md` within 12,000 Unicode characters.

A failing check blocks the commit. Fix the cause. Relaxing a check or editing `tooling/frozen-mcp-surface.json` requires explicit user authorization. Release builds compile every platform target; `adg check` covers design sources.

## Acceptance

[Acceptance](acceptance.md) owns the methods: browser fixtures for UI, isolated instances only for behavior fixtures cannot simulate.

- Every change names its affected scope: the changed behavior plus each feature that shares its code paths, persisted data or interfaces.
- Acceptance exercises that scope through real interfaces: CLI, MCP operations, management operations, `accept:ui` fixtures or the refreshed install.
- A report lists the affected scope, each command or operation run, the observed result and any scope left unverified.
- The dispatching control source accepts dispatched work. An implementation turn's own report is evidence, not acceptance.
- Persisted-state changes are accepted against a copy of existing installed state.
- Platform-specific changes SHOULD be accepted on that platform before release.
