# Development conventions

MUST means a requirement. SHOULD means the default unless a concrete task-specific reason justifies an exception. MAY means an option.

Keep this file within 12,000 Unicode characters. Replace or move text to its owner instead of appending; `npm run check` enforces the budget.

- Claude Code CLI dispatch requires explicit user authorization for the task or a defined scope. Review roles, design workflows, skills, MAP entries and dispatch-policy exceptions do not grant it. Continue with the current authorized agent when absent.
- Apply Home's code-as-source rules to internal prose, diagrams, and comments.
- Use the MIT license. Maintain public source and desktop artifacts on GitHub. Do not publish a public npm package.
- Commit and push directly when needed without separate authorization, respecting explicit holds or review requests. Release tags, uploads, and public Releases require user authorization.
- Unqualified release requests select macOS ARM64 and Windows x64 only; include Linux only when explicitly requested (`--platforms mac,windows,linux` or `--platforms linux`). Platforms cross-build locally on Apple Silicon using Go (`CGO_ENABLED=0`), MyGo, and local NSIS (`makensis`). Production macOS builds MUST use the fixed self-signed cert in `tooling/macos-signing.mjs` (never ad-hoc, another Team, or a regenerated key). Prepare bilingual `release-notes/<version>.json` (`features`/`improvements`/`fixes`/`actions`) before release, keep `latest.json` for legacy Tauri clients alongside MyGo feeds, and never overwrite a public version or edit `release-state.json`.
- Agent runtimes MUST own canonical sessions, transcripts and history indexes in native storage. ARC MUST NOT store them in ARC state or partition them by account (applies to Codex, Claude Code, Pi and all Agents). ARC may retain credentials, account/task associations, dispatch receipts, approval state and bounded derived scheduling observations. Credential separation MUST NOT alter session stores; login, refresh and startup MUST NOT implicitly migrate or delete native session data.
- Codex uses the user's single native primary home (`CODEX_HOME`, or `~/.codex`), via Codex Desktop or one detached ARC App Server. Account selection and load balancing across Codex accounts belong to an optional local gateway (such as Magpie), not ARC. ARC MUST remain fully functional without any local gateway.
- Support macOS/Windows desktops and headless Linux x86_64/aarch64. Business code MUST NOT depend on other projects or personal environments. Go owns Core, front door, and CLI; `cmd/arc` MUST build with `CGO_ENABLED=0` and MUST NOT import MyGo. MyGo packages Desktop; Node/npm are build tools only. ARC owns local Tunnel Client setup and lifecycle using official Tunnel identities and servers.
- Keep existing on-disk state readable/writable in place (paths, JSON/TOML/SQLite formats, Unix 0700/0600 modes, Windows ACLs). Use `internal/canonjson` for wire/persisted JSON and JSON-derived hashes, IDs, cursors, and digests. Updates/restarts MUST preserve running Agent tasks via detached Codex App Servers and `arc task-host`. One-time state migrations are allowed; delete old files after migration with no obsolete aliases, shims or compat layers.
- Execution Agents MUST NOT own notification delivery; never append notification steps to task prompts. Self-test dispatches MUST use `purpose:"self-test"` and `notify:null` unless testing an explicit dedicated target.
- Use worktrees only for an explicitly assigned lane via `npm run wt` (`create`/`land`/`remove`); never touch another task's lane or symlink `node_modules`. While lanes are active, code only in assigned lanes and run `git show --stat HEAD` after each lane commit to confirm scope. Run installed apps, `npm run dev`, `dev:isolated`, `accept:ui` (except `--lane-fixtures` on a non-default port), and releases serially in `main`. Land one lane at a time and remove it in the same task after landing.
- Control-source MCP tools are frozen as `guide`, `query`, and `act`. Do not rename, remove, or change their parameter structures, including optional additions. Expose capability changes through catalog ops and guide; do not add MCP tools or old-tool aliases. Ops may be replaced/removed directly; errors MUST guide clients to the current contract.
- The MCP event surface is frozen as `notification` with subscription parameters `{op, args}`. Do not rename it or change its outer structure, including optional additions. Disclose event ops/args through guide; server validates, authorizes, and filters by op. Retain no old event names or compat aliases.
- Read external data using current native login and upstream responses. Do not add account, credential-expiry, or content-sensitivity checks, or reject/rewrite reads from local inference. Keep checks for ARC's MCP OAuth, ingress authorization, task association, and resource boundaries.
- ARC has no test suites; do not add test files or cases without explicit user authorization. `npm run check` MUST pass before committing (static checks only; starts no Core, browser or network service).
- When changing a static check or feature, MUST run the changed checks over all governed inputs and affected acceptance using current fixtures and artifacts.
- When changing a lifecycle or recovery path, MUST exercise transitions from every reachable state, including interruptions, and verify recovery completes.
- `tooling/frozen-mcp-surface.json` fingerprints frozen MCP tools and events; `npm run check` compares it with the catalog. Changing it or relaxing a check requires explicit user authorization.
- UI/UX acceptance MUST use browser fixtures only (`npm run accept:ui`); add missing fixtures instead of falling back to a running app. Reserve `dev:isolated` for behavior fixtures cannot simulate (native windows, focus, updater, real Agent dispatch/notifications). Before pushing UI changes, `npm run check` and affected `accept:ui` families MUST pass. Normal releases run cached UI smoke checks; use `--all` only for explicitly requested broad UI audits. Keep tool outputs in default `output/` and place ad hoc task evidence outside the checkout.
- Acceptance MUST never modify host system settings; use `app_env` overrides (and clear them afterwards) or report a gap. Acceptance MUST default to background; focus-dependent steps try `screen` with `front=auto` first, use `front=always` only after a bounded wait or when avoiding focus is costly, and MUST report why.
- Commit messages MUST use a concise single-line English Conventional Commit subject (`type(scope): description`; types: `feat`, `fix`, `docs`, `refactor`, `build`, `ci`, `chore`, `perf`, `revert`; `!` for breaking). Omit the body by default; add a 1–4 line body ONLY for a non-obvious decision, rejected alternative, or external constraint not inferable from the diff (never change lists, file summaries, or verification logs). Do not rewrite history. Required trailers follow one blank line.
- Keep personal paths, project names, accounts, secrets, Tunnel identities, quota details, and real task content out of the repo. Personal dispatch criteria belong in local state.

## Language and terminology

- Model-facing and maintainer text MUST be English only (guides, topics, catalog/schema descriptions, hints, errors, notifications, skills, and this file). Keep no Chinese copies.
- Product UI, promotional docs, and end-user onboarding remain localized. Preserve Chinese user input and upstream evidence verbatim.
- Define `MUST`, `SHOULD`, and `MAY` once at the top of each guide response, use one rule per sentence, and keep Layer 1 default `guide()` within 4,000 serialized bytes. Keep guide terms consistent: `turn`, `task`, `thread`, `revisit`, `segmented wait`, `reachability`, `control source`, `dispatch`, `review`, `effort`, `receipt`, `ingress`, `notification`, `doorbell`, `glyph`, `quota pool`, `observed duration`, `terminal`.

## UI design

- `design/` TSX owns visuals. `design/implementation.json` owns bindings. Keep the ADG Tokens board's one-line `:root` group comments in `design/tokens.css`.
- Art direction lives in `design/direction.md`. Follow the toolkit's Direction exploration for new directions: `design/studies/`, then expressive tokens and signature moments. Keep everyday changes within the current direction.
- [ADG asset rules](https://github.com/whzxc/agent-design-gallery/blob/main/docs/asset-rules.md) override local guidance. Follow the [toolkit](https://github.com/whzxc/agent-design-gallery/blob/main/docs/design-toolkit.md) and use global `adg` per `adg.config.mjs`. `adg check` MUST pass before committing.
- Layout/behavior changes MAY go straight to code. Sync owning TSX after user acceptance in the same task. Delete or rebind removed/replaced counterparts in the same commit.
- Before production changes to new directions or redesigns, SHOULD propose frames per the toolkit's Review handoff. Keep proposals until implemented and bound. Treat `adg compare` differences as review notes.
- People open and resolve annotations. Agents read `adg annotations --json`, edit mapped sources, run `adg check` and report. Review frame changes with `adg diff --base=<start> --impacted`.

## UI implementation

- React renders; `@base-ui/react` Coss UI primitives in `ui/components/kit/` own focus, keyboard, dismissal, portals and modals.
- Place primitives in `ui/components/kit/` and shared shells in `ui/components/ui/` (>=2 feature consumers); share stateless `*View.tsx` with `design/`. Feature CSS MUST use runtime paint tokens (`npm run check:ui-styles`).
- Check existing components and design counterparts before adding visuals. Use Coss UI controls (`SegmentedControl`, `Select`, `Tabs`, `RadioGroup`/`RadioCard`, Lucide icons) and `Dialog` with native `form` and `Field`/`Input`, preserving validation and focus.
- Preserve the homepage ARC mark, earcup connections, topology, per-trigger tooltips, shared hover highlights, reduced motion, keyboard navigation, layered Escape and focus restoration. Node panels default to M in the centered host; hub toggles stay simple and tactile.
- Use shared `Dialog` and `Panel` shells with `ui/state/layers.ts`: nonmodal panels (max 1 open, M=560px/XL=960px, 76px vertical inset), modal dialogs (max 2 stacked without unmounting parent, M=560px, 48px desktop/20px browser inset), trigger-anchored transients, and top-center toasts. Fit content height up to viewport cap without trigger-relative panel/dialog placement; outside presses close clean layers (consuming pointer clicks) or show in-layer discard/running-work footers (focusing Keep editing/Keep open) for dirty/busy layers; restore trigger focus on close.
- When changing stacked overlays, MUST verify focus returns to the active trigger and keyboard and pointer input reach only the intended layer after each close.
- Experimental switches MUST only enable/disable features. Enabled features with config or interaction MUST expose their entry in the shared bottom-left capsule, never inside Experimental or separate floating launchers.
- Privacy mode (`Sensitive` / `SensitiveInput`) MUST never put raw sensitive values in hidden DOM, titles, accessibility labels, input values, or data attributes.

## Documentation layers

- Promotional: keep `README.md` and `README.zh-CN.md` short and centered on Claude + Codex Loop and ChatGPT Chat + Codex.
- Onboarding and guides: `docs/{getting-started,concepts,auto-setup,faq,installation,story}.md` and `docs/guides/` have English primaries and matching Chinese copies under `docs/zh-CN/`. Keep them synchronized.
- Reference: `docs/reference/` is English only (tools, Agents, CLI, OAuth, Linux, subscriptions). `cli guide` embeds `docs/reference/cli.md`.
- Organize user guides by task, lead with actions, and collect real limitations under Limits. Current source, `cli help`, and `cli guide` are authoritative; path changes MUST update internal links, app/CLI URLs, and README Agent prompts.
