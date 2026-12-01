# Desktop updates

MUST means a requirement. SHOULD means the default. MAY means an option.

The frontend uses the ARC desktop bridge. Core supplies the configured HTTP client. Desktop downloads and verifies the MyGo archive, then gives MyGo a source backed by the verified local file. Typed events deliver progress directly to the renderer.

## Install

After download, the panel shows **Update and restart**. Clicking it pauses Desktop's Core client and closes Core through the still-running front door or authenticated private Core IPC. After Core exits, it holds the exclusive replacement lock and stops the front door, because the downloaded image may use a different protocol. It then calls MyGo's `Update.Install` with the cached archive and requests a native relaunch. Desktop remains paused while it owns the replacement path. Process exit releases the kernel lock. Normal startup restores connection intent from `desktop-session.json` whenever a new front door attaches. If preparation or installation fails, the lifecycle hook releases replacement ownership and resumes the installed Core, whose startup ensures a front door; the error stays in the panel.

`desktop:refresh` validates and stages the candidate, verifies its signature and archives the installed bundle before shutdown. It requests Desktop quit through the existing running endpoint, terminates Desktop and Core, and waits for both PIDs to exit. Only then does the candidate's `front-door-prepare --hold` acquire replacement ownership and stop an incompatible front door. A compatible front door remains running. The installer replaces the bundle, restores the previous bundle if the rename fails, releases replacement ownership and opens the runnable bundle. Preparation and replacement failures also release ownership and reopen the installed bundle. The installer confirms that restarted Desktop and Core match the candidate fingerprints before it reports success.

Desktop/CLI automatic Core startup and `arc start` reuse a matching running Core through private IPC. They prepare an incompatible front door only when Core ownership is free; an active owner from another build requires its clients to close first. The compatibility check refuses to stop a front door under a live Core. Shared startup ownership prevents launch while an installer holds the replacement path. A live Core separately supervises front-door attachment, retries `ensure()` with a 250 ms to 8 s bounded exponential backoff, and restores remote intent for each new front-door generation.

Updates and restarts MUST preserve running Agent tasks. Codex execution stays in detached profile App Servers; Pi/ACP execution stays in detached task-host processes. Core disconnects from running turns and pending interactions, closes idle transports, and reattaches on startup. Quitting the final Core client uses the same policy. Task-host executables live in content-addressed state directories so installers can replace the application executable on Windows. Installation never waits for tasks, schedules a countdown or submits a continuation. A logged direct-stdio fallback lacks this continuity; see [transport limits](architecture.md#task-host-protocol-v1).

## Ownership

`ui/state/updates.ts` owns the Update resource, progress, check cadence, skip-version preference and basic operation exclusion. It releases superseded and skipped resources with `Update.close()`. Checks and downloads run at startup when due and hourly while the frontend is loaded. The existing main-window lifetime controller wakes an unloaded frontend invisibly at its hourly cadence. Pending updates keep their WebView alive until skipped, installed or Desktop exits.

`cmd/arc-desktop/updates.go` owns the proxy-aware feed fetch, archive cache, signature and size checks, and the Core shutdown and replacement lock. The signed archive remains available for installation when the feed is offline.

The update panel shows the target version, grouped release notes, download progress and a direct restart action once ready. Later closes the panel while the available update remains accessible. The About section keeps the per-version skip action in the update menu. Installation requires the update button. For source builds, see [Desktop artifacts](development.md#desktop-artifacts).

The update panel and Settings › About › Update history load the latest 50 public GitHub releases through the Core's configured network proxy on demand. Successful reads are reused for five minutes in the frontend. History shows releases through the installed version and links to the full GitHub list. The panel groups releases after the installed version through the selected update when the range is available. It can show the selected update's own notes while history is loading or unavailable. Installation uses the downloaded MyGo archive. Markdown is rendered with remote images and raw HTML disabled. Locale selection uses the Chinese announcement when present and otherwise uses English.

## Validation

Run `npm run check` for the frozen MCP surface. Use `npm run accept:ui` with the `updates-*` fixtures for layout, states and install-button behavior. `npm run accept:updates` builds two isolated MyGo versions with a hidden local fixture WebView and a loopback feed. The fixture uses throwaway keys and a tagged development build. It imports the production frontend controller and exercises MyGo, retryable errors, cached installation with the feed offline, Core shutdown and matching Desktop/Core fingerprints after restart. A synthetic ACP task holds a tool call across installation; the runner checks the same host PID, process creation token and Agent PID after restart, then releases the fixture and requires completion. It never replaces the installed production app.

## Installed updater compatibility

Desktop releases publish MyGo feeds and keep `latest.json` for installed 0.9.53 and 0.9.54 clients. Those clients verify the Minisign sidecars and install the signed macOS app archive or Windows NSIS EXE. The production app retains the bundle identifier, product name, executable name, and URL scheme. The installed Desktop uses the platform MyGo feed and public key supplied at build time. [Release maintenance](release.md) owns signing inputs, versioned URLs, and publication.

## Local installation backups

`npm run desktop:refresh` stores macOS recovery bundles in the checkout at `.local/install-backups/macos/`. It retains backups from the current and previous successful installation; older completed backup directories are removed. `.pending-*` directories belong to failed or interrupted installs and remain available for recovery. Runtime state stays in `~/.agent-remote-control`. The temporary `/Applications/.arc-install-*` directory keeps the staged and displaced bundles on the application volume so each rename is atomic. The installer removes it after success.
