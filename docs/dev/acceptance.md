# Acceptance

[Development](development.md) · [CLI contracts](../reference/cli.md) · [Verification](verification.md)

## Scope: fixtures first

UI/UX acceptance (layout, visual states, copy, light/dark, widths, panel and task interactions) MUST run on browser fixtures only: `npm run accept:ui -- --scenario=<name>` or `dev:ui` with `?scenario=`. It MUST NOT start `dev:isolated`, build packages or touch the installed app. A state without a fixture gets a new or extended fixture; it is not a reason to fall back to a running app. Remaining experience and visual polish is found by the user through real use after delivery, so acceptance favors early delivery over exhaustive runtime checks.

Isolated-instance runtime acceptance is reserved for behavior fixtures cannot simulate: native windows and focus, the replacement/update lifecycle, real Agent dispatch and resume, and notification delivery. Keep it to the scenarios the change affects.

Before a push, UI changes MUST pass `npm run check` and the `accept:ui` fixture families they affect.
`accept:ui` runs a small release smoke set at representative widths by default. Use `--scenario=name,other-name` (or a family prefix ending in `*`) for affected behavior and `--screenshots` for changed visuals. `--all` explicitly selects the full scenario and width matrix. Normal releases run the smoke set automatically.
Browser-only fixtures MAY run in an assigned lane with `--lane-fixtures` on a non-default port.
Run affected scenarios while developing and reuse their passing results. After a failure, fix it and rerun the same scoped command. Execution stops on the first failing case and reuses earlier passes while inputs are unchanged. Use `--keep-going` only when collecting independent failures for an audit.

Layout passes are reused while frontend files, acceptance code, dependencies, browser version, Node version and host platform are unchanged. Fixture builds use development version 0.0.0. Actual working-tree bytes are hashed, so committing or changing release notes preserves passes and source edits invalidate them. Screenshot runs always capture fresh output. `--fresh` reruns layout cases explicitly. The report lists executed and reused cases; a partial run never counts as a complete pass.
Behavior fixture checks run in one theme unless the family asserts theme or color behavior.
Screenshot runs (`--screenshots`) and families that assert theme or color behavior run in both themes.
Use `--theme=light`, `--theme=dark` or `--theme=both` for a scoped diagnostic override.
Theme-only scenario pairs share one JSON fixture.
Fixtures that differ beyond theme remain separate scenarios.
Design captures and direct fixture URLs may select `scenario@light` or `scenario@dark`.
Per-family interaction modules live in `tooling/acceptance/families/`.
The runner discovers their staged checks without per-scenario branches in its main loop.
Select `--scenario=task-dock-layout` to verify actions, routing, scrolling and radio labels for pending questions and approval previews in short panels and narrow sheets.
Run the app, installs and `dev:isolated` only in the main checkout.

## Focus policy

Acceptance MUST default to background operation. Development and isolated desktops start with visible, unfocused windows and do not activate the macOS app. Packaged acceptance fixtures MUST use the existing development bundle identifier, `com.whzxc.agent-remote-control.dev`, so both initial launch and replacement restart stay in the background. Explicit deep links, tray actions, OAuth, and permission flows still focus normally. Installed production startup is unchanged.

Steps that require keyboard shortcuts or focus-dependent behavior MUST first use `screen` with `front=auto`. It yields to user input within the last 60 seconds and restores the previous app after temporary activation. On `FOREGROUND_REQUIRED`, wait for at most three minutes before retrying. If the error persists, or avoiding focus would require many retries or contorted workarounds, use `front=always`. This bypasses the inactivity gate and restores the previous app afterwards. The acceptance report MUST name the step and the reason for using `front=always`. Explicit `raise` requests foreground activation rather than temporary focus.

## Instance environment

Acceptance MUST never modify host system settings. This includes accessibility,
appearance, language, date/time, network, notifications and privacy permissions.
Use `app_env` through the local CLI or the existing `act` tool. If ARC cannot vary
an input at its app/AX layer, report an acceptance gap. Do not open System Settings
or use OS configuration commands to work around the gap.

Overrides work in installed and isolated instances and are off by default. Target
the isolated instance with `cli --state-dir <absolute-directory>` before the command.
Never target the installed instance accidentally. The operation is not a Settings
UI preference and does not write exported preferences.

```sh
arc cli control app_env
printf '%s' '{"action":"set","ttlMs":900000,"reducedMotion":true,"colorScheme":"dark","locale":"zh-CN","windowWidth":320,"taskPanelWidth":320,"presence":"present","clock":{"freeze":true}}' | arc cli control app_env --stdin
printf '%s' '{"modelOnly":true}' | arc cli app snapshot --stdin
printf '%s' '{"action":"set","clock":{"advanceMs":15000}}' | arc cli control app_env --stdin
printf '%s' '{"action":"set","clock":{"speed":10}}' | arc cli control app_env --stdin
printf '%s' '{"action":"clear"}' | arc cli control app_env --stdin
```

`act({op:"app_env",args:{action:"read"}})` reads the same state. `set` merges supplied
fields and renews the real-time TTL: 15 minutes by default, at most one hour. Set
`presence:"absent"` to route immediately or `presence:"follow-system"` to resume
focus/visibility heartbeats. Presence applies to all routable requests in the
selected instance; verified notification paths and first-answer-wins still apply.
Freeze before creating a request when testing the complete countdown. Advancing
is not replay-safe; read back after an uncertain result before another advance.

The renderer observes changes within its 500 ms polling cadence. `app snapshot`
refreshes overrides before reading the model. Wait for `model.layoutSettled` and
inspect `model.env`: every field reports `value` and `source:system|override`.
Here `system` means normal application preference/OS resolution. Widths report
observed logical pixels in `value` and the override in `requested`; a closed task
panel has a null observed width. Viewport constraints can clamp a panel width.
Use a wider window when the task panel itself must measure 320 px. Overrides are
marked by `active`, `expiresAt` and `app_env` diagnostic logs.

Always clear overrides after acceptance. TTL uses real time even when the virtual
clock is frozen. Expired values are ignored and removed on the next read. Width
restoration retains the pre-override baseline across renderer/process restarts so
a temporary width saved by the window-state plugin is restored on the next UI
synchronization. Clear/expiry restores ordinary appearance and language without
changing saved preferences. Leaving an overridden clock cancels its remaining
routing delays; pause is never permission to answer a request.

The virtual clock covers request-routing delays, conversation/timeline/bubble
relative times, quota reset/pace displays, Relay last-seen labels and dispatch
"today" counts. It does not change native Codex time, provider/security expiry,
network polling/retries, updater/replacement lifecycle, persisted activity read
retention, animation durations, tooltip delays or copied-feedback durations.
Timezone/DST boundaries, notification delivery, OS permission prompts, real offline
behavior and native lifecycle timing still require separately authorized conditions or a reported
gap; acceptance never changes host settings to manufacture them.

## UI scenarios

The `studio-connections`, `studio-stopped` and `studio-unavailable` fixtures cover independent remote and Core health, arc hover and keyboard disclosure, scoped recovery, and explicit Core stop and start. `studio-no-connections` covers opening Connections and Add connection after an inconclusive remote check with an empty configuration. Fixture actions preserve the displayed tasks. Review landscape and portrait layouts, focus restoration and reduced motion across the hub health scenarios.

```sh
npm ci
npx playwright install chromium
npm run accept:ui
npm run accept:ui -- --scenario=studio-connections --screenshots
npm run accept:ui -- --all --screenshots
```

The script starts an isolated Vite page. The smoke set covers startup, task states and panels, approvals, connection controls, narrow keyboard focus, timeline scrolling, onboarding and update settings at 1280×800 or fixture-specific widths. Selected scenarios and `--all` check 640×800, 1280×800 and 1920×1080 unless the fixture supplies its own viewports. Stop the existing development service first if it owns port 5187. Scenario mode never connects to real Core. The script rejects all actual management API requests. For WebKit comparison:

```sh
npx playwright install webkit
npm run accept:ui -- --scenario=studio-connections --webkit --screenshots
```

Default layout runs write to `output/acceptance/ui/<timestamp>-<browser>-layout/`, and `--screenshots` runs write to `output/acceptance/ui/<timestamp>-<browser>/`:

- `index.html` summarizes scenarios and, under `--screenshots`, compares current, previous, and pixel-diff images.
- `report.json` records render errors and, under `--screenshots`, missing baselines and changed pixels/ratios.
- `<scenario>@<theme>-<width>x<height>.json` records live derived state; `--screenshots` adds `.png`, `*-before.png`, and `*-diff.png`.

At run start, `accept:ui` keeps at most two layout run directories and two screenshot run directories per browser engine (preserving the newest screenshot run's comparison base) and deletes older ones. Use the default output directories for every acceptance tool. Do not create per-task or per-round directories under `output/` or pass a fresh `--out=` base. Put ad hoc task evidence and command logs outside the checkout, and keep personal paths out of the repository. Render errors, unexpected real API requests, or missing scenario nodes cause nonzero exit. Git ignores baselines and reports.

Scenarios in tooling/acceptance/scenarios/*.json include idle, single-task, parallel-seven, approval, long-multilingual, narrow-tentacles, left-panel, right-panel, light, and dark. Left and right panels are captured separately under the product's single-panel rule. The `p3-*` scenarios cover source setup (including empty, local, and fixed-connection entry), standalone and stacked connection methods/configuration/ready, Welcome, and owned/joined Connection detail in both themes. Fixtures use `sourceSetup`, `connectionSetup`, `remoteLink`, and `relayProgress` to select real renderer states without contacting Core. Copy scenario JSON to change Agents, phases, text, themes, language, and panels without unit tests.

`coordination-ax-light`, `coordination-ax-dark` and `coordination-ax-unavailable`
cover the Board's AX tab: owner pagination, complete open/closed counts, search,
progressive list expansion, disposition/evidence/history detail, clipboard writes,
read retry and layered Escape with focus restoration. Their synthetic AX metadata
uses an explicit `clock` and `timezone` in scenario JSON. These optional fields
override the acceptance runner's fixed clock and browser timezone. Clipboard
readback runs only in Chromium's isolated context with clipboard permissions.

The `brand-agents-*`, `brand-products-*`, and `brand-accounts-*` fixtures cover Agent and provider artwork in both themes, the shared product picker, and second-level account nodes. `maxVisibleAgents` selects a supported homepage count of 4, 6, 8 or 10 before compaction. Folded root members count toward fixture Agent coverage; `topologyAccounts` installs the shared multi-account fixture.

`portrait-topology-accounts` covers a Codex account with two running tasks, folded sibling accounts and capsules on both rails at 640×1000 and 390×844. It checks hidden visual labels, accessible names, pointer and keyboard expansion, and focus restoration.

The `arc-actions-dark` and `arc-actions-light` fixtures cover node, outer-arc and tentacle-area hover, compact opaque theme-colored action glyphs, account-scoped bulk reads, hidden overflow completions and retained active tasks. Fold a profile before marking it read to cover hidden descendants. Reload the same scenario to check that acknowledged completions stay dismissed.

The `topology-tuning-dark` and `topology-tuning-light` fixtures enable the capsule entry for homepage topology controls. Open it to inspect parameter editing, JSON import, internal scrolling, dismissal and focus restoration while the topology remains visible. Experimental settings retain only the enable switch.

The `settings-about-light` and `settings-about-dark` fixtures show the Experimental row inside About. The `experimental-settings` fixture opens its switch list directly. The `relay-hosting-light` and `relay-hosting-dark` fixtures enable the cloud capsule entry and open the hosting workspace. Feature switches control UI visibility; hosting fixtures never deploy or stop real relays.

The `agent-list-codex-*` and `agent-list-claude-*` fixtures supply 240 paged metadata rows with confirmed and unknown outcomes. History detail routes are intentionally unavailable so background timeline prefetch fails fixture readiness.

Task-detail fixtures use sanitized payloads matching `AgentTimeline` / `AgentInteraction` in `ui/types.ts`. Use Core's writer ownership and notification routing projections for ownership and request routing. No fixture contains real task content or provider identities.

| Scenario | Target |
| --- | --- |
| `task-owner-connector` | Confirmed ARC ownership shows a static owner chip. |
| `task-owner-backend-*` | Independent task details identify the private backend or the shared fallback and its reason. |
| `task-owner-desktop` | Confirmed Desktop ownership shows a static owner chip. |
| `task-routing-deferred` | A 15-second countdown with pause and handoff controls. |
| `task-routing-paused` | Paused routing with resume and handoff controls. |
| `task-routing-routed` | Routed status without delay controls. |
| `task-routing-not-routable` | Next-check status without delay controls. |
| `task-turn-failed` | Native failed turn, Retry card, and empty footer. |
| `task-turn-interrupted` | Native cancelled turn, Resume card, and empty footer. |
| `task-long-question` | Long question with 16 described options; options scroll while Submit and routing stay pinned. |
| `task-long-approval` | Long native approval preview; preview scrolls while decision actions and routing stay pinned. |
| `task-wide-markdown` | Completed answer with a ten-column table and a long unwrapped code line; horizontal wheel stays in the hovered content. |

Task dialogs take their accessible name from the visible native task-title heading; returning to the Agent overview restores the Agent name.

At narrow panel widths, open the needs-you banner to inspect the capped request Dialog in either long-input scenario.

Target one fixture with `npm run accept:ui -- --scenario=task-owner-desktop` from main, adding `--screenshots` when inspecting visual changes.
In an assigned lane, use `npm run accept:ui -- --lane-fixtures --port=5287 --scenario=task-owner-desktop`.
The runner uses browser fixtures and omits screenshots unless `--screenshots` is passed. A missing route fails readiness with its method and path in `scenario.missingRoutes` and `data-scenario-error`.

`quota-ring-remaining` and `quota-ring-used` show Codex ahead of time, Cursor even with time, and OpenCode behind time in the two quota display modes.

`agent-panel-short` and `agent-panel-loading` cover a content-sized overview in landscape and portrait. The short fixture also clicks a different node to verify that its overview opens in its fixed slot. The slow fixture verifies fixed slot bounds while the history arrives. `agent-platform-loading` and `source-panel-loading` verify the same transition for an initial account list and dispatch feed.

`task-states` covers all six execution states in the Agent panel. `dispatch-states` covers turn-bound historical results and separate submission states. `task-review-unavailable` keeps a completed execution readable while optional review retrieval fails.

`bubbles-origins` places direct and dispatched Codex tasks together, with running command/file phases and an unread completed task. Open any task to inspect the shared compact execution-spec pill and metadata chips.

For manual inspection, run npm run dev:ui and open `http://127.0.0.1:5187/?scenario=<scenario>`. Only Vite development loads scenarios. Release builds exclude fixture modules. Fixed time and reduced animation support layout comparison. These screenshots are the evidence for UI/UX acceptance; they do not cover real Agent or native-window behavior, which follows the runtime scope above.

## Notification reachability and guides

```sh
node tooling/acceptance/notifications.mjs
```

Acceptance uses temporary state, the MCP fixture, simulated native Agent processes, and a fake local Claude CLI. Every dispatch MUST use purpose:"self-test". It covers new targets, successful sends without acknowledgement, one-time acknowledgement/replay, restart persistence, handshake timeout, delivery failure/recovery, and wait branches for four dispatch receipts. Historical duration uses synthetic records. Timeout checks change only temporary-state deadlines. It checks source-specific schemas, guide indexes, and default dispatch_policy filtering. Output defaults to output/acceptance/notifications/ and accepts an output-directory argument. No real accounts or notification targets are used. Actual cloud receipt and acknowledgement need separate evidence.

## Dispatch decision view

```sh
node tooling/acceptance/dispatch-policy.mjs
```

This isolated MCP scenario checks decision/full views, criteria hash reuse and invalidation, grouped duration medians and outcomes, self-test exclusion, defaults and restrictions, shared quota references, stale timestamps, and inventory filtering. It seeds synthetic history and native responses without dispatching real work. Output defaults to output/acceptance/dispatch-policy/. An optional argument selects another output directory.

## Installed App snapshots

```sh
arc cli app start
arc cli app snapshot
printf '%s' '{"width":1280,"height":800,"panel":{"kind":"agent","id":"codex"}}' | arc cli app snapshot --stdin
```

Without a shim, use the bundled CLI's absolute path. macOS cli install-shim idempotently creates ~/.local/bin/arc and stops rather than overwriting another file. Inspect pathHint for noninteractive-shell PATH. Its zsh command may be copied when needed. Shell configuration is never changed automatically. The check starts `$SHELL -c` with a minimal system PATH to avoid inherited interactive additions. It does not prove a customized SSH environment.

macOS snapshots use WKWebView without Screen Recording permission. Output includes snapshot.png and view-model.json with absolute paths in the result. Omitted --out uses the target state directory's acceptance/<unique-id>/. Windows/Linux desktops can export rendered state but return NOT_SUPPORTED for PNG. Headless Linux has no WebView. layoutSettled is always boolean. Check png.ok and layoutSettled rather than assuming command success proves a complete image.

panel.kind is agent, source, or none. The first two require node id. Window size and panel selection persist in the App. State and screenshots are captured sequentially, so active tasks may change between them.

## Cross-device acceptance

The target needs a macOS App with acceptance commands, working Codex login, and noninteractive SSH access through the selected alias. The script first finds arc in PATH, then checks standard App locations.

```sh
node tooling/acceptance/remote.mjs --host <host>
node tooling/acceptance/remote.mjs --host <host> --project /path/to/project
```

The script starts App-managed Core through app start, reads doctor, dispatches a local-cli read-only self-test that replies only ARC_ACCEPTANCE_OK, waits for creation and terminal receipts, checks records/origin/activity, and captures the App. It starts no independent headless daemon. Target-side cli wait performs bounded waiting without host-side SSH polling loops. Per-request approval:bypass does not change global target settings.

Default output is output/acceptance/remote/<timestamp>/. Each step's CLI JSON, report.json, view-model.json, and snapshot.png share that directory. Failed assertions are defects. Missing CLI capability, connection failures, or tasks too fast to capture activity are evidenceGaps. Exit 0 means complete evidence, 1 means defects, and 2 means evidence gaps only.

Assertions match rendered tasks to the dispatch by threadId/taskId, confirm local-cli origin and layoutSettled:true, and require PNG luminance variance above 1 after compositing on white. Explicit mismatches are defects. Missing data or undecodable PNGs are evidence gaps. Task failure still triggers a screenshot attempt. Tasks and original target screenshots remain available through report IDs and paths.

## Self-test trace retention

Archiving ended self-test threads is optional. Acceptance is complete when the requested checks and evidence are complete; archival is not a completion step. Threads may remain available for later observation, and users may archive them periodically. When archival is chosen for explicitly selected threads, use `codex_archive` and follow its native owner and active-turn recovery guidance. Clear any injected acceptance faults before normal observation, whether or not the thread is archived.

## Control source and waiting

```sh
arc cli control guide
arc cli control guide codex_create
printf '%s' '{"prompt":"Do not call tools. Reply ARC_ACCEPTANCE_OK.","mode":"read-only","purpose":"self-test","notify":null}' | arc cli control codex_create --stdin
printf '%s' '{"threadId":"<thread-id>","turnId":"<turn-id>","until":"terminal"}' | arc cli wait --control --op codex_wait --stdin --until '/conditionMet==true' --timeout 60
arc cli wait --op status --until '/core/desktop/state=="ready"' --timeout 20
```

Multiple --until conditions are ANDed. JSON Pointer supports ==, !=, and exists. String comparison values need JSON double quotes. On timeout, read error.lastResult. Waiting never cancels or redispatches tasks. Read full parameters through cli schema and cli control guide <op>.

## Native updater acceptance

Run `npm run accept:updates` on an Apple Silicon Mac with the package-signing prerequisites. The runner builds two signed hidden disposable versions, serves the candidate through a loopback feed, and runs the older app with a private state directory and a hidden local fixture WebView with a loopback updater endpoint. The fixture imports the production update controller and uses the MyGo Desktop bridge for update commands. It checks signed downloads, failure recovery, installation from cached bytes with the feed offline, application restart and matching Desktop/Core build fingerprints. It never replaces the installed production app. Reports and logs stay under `output/acceptance/updates-*`.

## MCP hub fixtures

`mcp-hub-ready-dark`, `mcp-hub-ready-light`, `mcp-hub-failed-dark`, and `mcp-hub-empty-light` cover server states, summary counts, search, tool disclosure with annotation hints, enable, reconnect, removal confirmation, credential and command failure categories, fix prompts, Add server prompts and the empty-state import prompt.
These fixtures are stateful and never contact downstream services.

For changes to the hub operations, connect a synthetic stdio server in an isolated instance. Use the affected [MCP hub operations](../reference/tools.md) to exercise discovery, calls, refresh, errors, import, enablement or removal.

Browser-only fixtures may run in an explicitly assigned lane with `npm run accept:ui -- --lane-fixtures --port=5287 --scenario='device-*'`.
The port MUST differ from the default preview port. The scenario filter accepts a trailing `*` for a family. Manual fixture preview uses `npm run dev:ui -- --mode fixtures`; fixture mode omits the native management proxy. This path never launches native instances.
