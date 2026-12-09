import { mkdir, readFile, writeFile, readdir } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { parseArgs, type ParseArgsOptionsConfig } from 'node:util';
import type { ScenarioContext, ScenarioFixture, ScenarioRow } from './ui-types.ts';
import path from 'node:path';
import { representedTopologyRoots } from './topology.ts';
import { requireMainCheckout } from '../coding-lane.ts';
import { pruneUiRuns } from './ui-retention.ts';
import { selectScenarios, caseKey, reusableCases, uiFingerprint } from './ui-plan.ts';

const root = fileURLToPath(new URL('../../', import.meta.url));
const defaultOutput = 'output/acceptance/ui';
const options = {
  help: { type: 'boolean', short: 'h', description: 'Show this help and exit' },
  'lane-fixtures': { type: 'boolean', description: 'Allow an assigned lane to run fixtures on a non-default port' },
  port: { type: 'string', valueName: 'port', default: '5187', description: 'Set the fixture server port' },
  scenario: {
    type: 'string',
    valueName: 'pattern[,pattern...]',
    fallback: 'smoke suite',
    description: 'Select scenarios by name or prefix followed by *',
  },
  all: { type: 'boolean', description: 'Run all scenarios' },
  'task-dock': { type: 'boolean', description: 'Select task-dock-layout when --scenario is omitted' },
  theme: {
    type: 'string',
    valueName: 'light|dark|both',
    fallback: 'fixture theme, or both with screenshots or when required',
    description: 'Select themes',
  },
  screenshots: { type: 'boolean', default: false, description: 'Capture and compare screenshots' },
  'no-screenshots': { type: 'boolean', description: 'Disable screenshots even with --screenshots' },
  out: {
    type: 'string',
    valueName: 'directory',
    fallback: `${defaultOutput} under the checkout`,
    description: 'Set the output directory',
  },
  fresh: { type: 'boolean', description: 'Ignore cached passes' },
  'keep-going': { type: 'boolean', description: 'Collect failures across all selected cases' },
  'setup-only': { type: 'boolean', description: 'Limit selected scenarios to setup fixtures' },
  webkit: { type: 'boolean', description: 'Use WebKit instead of Chromium' },
} as const satisfies Record<string, DescribedOption>;
type DescribedOption = ParseArgsOptionsConfig[string] & { description: string; valueName?: string; fallback?: string };
const usage = [
  'Usage: npm run accept:ui -- [options]',
  '',
  ...Object.entries<DescribedOption>(options).map(([name, option]) => {
    const flag = `${option.short ? `-${option.short}, ` : ''}--${name}${option.valueName ? `=<${option.valueName}>` : ''}`;
    const defaultValue = option.default ?? option.fallback ?? false;
    return `  ${flag.padEnd(34)}${option.description} (default: ${String(defaultValue)})`;
  }),
].join('\n');
let flags;
try {
  ({ values: flags } = parseArgs({ options }));
} catch (error) {
  console.error(`${error instanceof Error ? error.message : String(error)}\n\n${usage}`);
  process.exit(1);
}
if (flags.help) {
  console.log(usage);
  process.exit(0);
}
if (!flags['lane-fixtures']) requireMainCheckout();

const base = path.resolve(flags.out ?? path.join(root, defaultOutput));
const screenshots = !!flags.screenshots && !flags['no-screenshots'];
const scenarioFilter = flags.scenario ?? (flags['task-dock'] ? 'task-dock-layout' : undefined);
const all = flags.all;
const smoke = !all && !scenarioFilter;
const fresh = flags.fresh;
const keepGoing = flags['keep-going'];
const requestedTheme = flags.theme;
if (requestedTheme && requestedTheme !== 'light' && requestedTheme !== 'dark' && requestedTheme !== 'both')
  throw new Error('--theme must be light, dark or both');
const port = Number(flags.port);
const setupOnly = flags['setup-only'];
const engine = flags.webkit ? 'webkit' : 'chromium';
const [
  { runScenarioChecks, requiresBothThemes },
  { chromium, webkit },
  { createServer },
  { PNG },
  { default: pixelmatch },
] = await Promise.all([
  import('./families/index.ts'),
  import('playwright'),
  import('vite-plus'),
  import('pngjs'),
  import('pixelmatch'),
]);
await mkdir(base, { recursive: true });
const previous = await pruneUiRuns(base, engine, screenshots);
const out = path.join(
  base,
  `${new Date().toISOString().replaceAll(':', '-')}-${engine}${screenshots ? '' : '-layout'}`,
);
await mkdir(out);
const scenarios = selectScenarios(
  (await readdir(path.join(root, 'tooling/acceptance/scenarios'))).filter((file) => file.endsWith('.json')),
  { all, filter: scenarioFilter },
);
if (!scenarios.length) throw new Error('No matching acceptance scenario');
const report = {
  engine,
  screenshots,
  previous: screenshots ? (previous ?? null) : null,
  viewports: [
    { width: 640, height: 800 },
    { width: 1280, height: 800 },
    { width: 1920, height: 1080 },
  ],
  scenarios: [] as ScenarioRow[],
  reused: [] as string[],
  failures: [] as string[],
};
const cacheFile = path.join(base, `.${engine}-passed.json`);
let cache: Parameters<typeof reusableCases>[0];
try {
  cache = JSON.parse(await readFile(cacheFile, 'utf8'));
} catch (error) {
  if ((error as NodeJS.ErrnoException).code !== 'ENOENT' && !(error instanceof SyntaxError)) throw error;
}
let fingerprint, passed;
console.log(
  `UI acceptance: ${smoke ? 'smoke' : all ? 'all' : 'selected'}; ${scenarios.length} scenarios; ${screenshots ? 'screenshots' : 'layout'}; ${keepGoing ? 'collect failures' : 'stop on first failure'}.`,
);
process.env.ARC_BUILD_VERSION = '0.0.0';
const server = await createServer({
  mode: 'fixtures',
  cacheDir: path.join(root, 'node_modules/.vite-acceptance'),
  configFile: path.join(root, 'vite.config.ts'),
  server: { port, strictPort: true },
});
let browser;
try {
  await server.listen();
  browser = await { chromium, webkit }[engine].launch();
  const runtime = { browser: browser.version(), node: process.version, platform: process.platform, arch: process.arch };
  fingerprint = await uiFingerprint(root, runtime);
  passed = reusableCases(cache, fingerprint, fresh);
  scenarioLoop: for (const file of scenarios) {
    const data: ScenarioFixture = JSON.parse(
      await readFile(path.join(root, 'tooling/acceptance/scenarios', file), 'utf8'),
    );
    const setup = !!((data.sourceSetup && data.sourceSetup.step !== 'welcome') || data.connectionSetup);
    if (setupOnly && !setup) continue;
    const themes: ScenarioFixture['theme'][] =
      requestedTheme === 'light' || requestedTheme === 'dark'
        ? [requestedTheme]
        : screenshots || requestedTheme === 'both' || requiresBothThemes(data)
          ? (['light', 'dark'] as const).slice()
          : [data.theme ?? 'light'];
    for (const [themeIndex, theme] of themes.entries()) {
      const fixture = { ...data, theme };
      const viewports = fixture.viewports ?? (smoke ? [{ width: 1280, height: 800 }] : report.viewports);
      for (const { width, height } of viewports) {
        const name = file.slice(0, -5),
          key = caseKey({ name, theme, width, height });
        const passKey = `${key}:${themeIndex === 0 ? 'behavior' : 'visual'}`;
        if (!screenshots && passed.has(passKey)) {
          report.reused.push(key);
          continue;
        }
        console.log(`UI check: ${key}`);
        const page = await browser.newPage({
          viewport: { width, height },
          deviceScaleFactor: 1,
          colorScheme: theme,
          reducedMotion: fixture.historyDelayMs || fixture.slowDock ? 'no-preference' : 'reduce',
          locale: 'en-US',
          timezoneId: fixture.timezone ?? (name.startsWith('portrait-topology-') ? 'Asia/Shanghai' : undefined),
        });
        const errors: string[] = [];
        page.on('pageerror', (e) => errors.push(e.message));
        await page.route('**/api/**', (route) => {
          errors.push(`Unexpected live API: ${route.request().url()}`);
          return route.abort();
        });
        await page.addInitScript((clock) => {
          const original = Date;
          const fixed = original.parse(clock);
          globalThis.Date = class extends original {
            constructor(...args: unknown[]) {
              super(fixed);
              if (args.length) return Reflect.construct(original, args, new.target);
            }
            static now() {
              return fixed;
            }
          } as typeof Date;
        }, fixture.clock ?? '2026-01-01T00:00:00Z');
        const row: ScenarioRow = {
          name,
          theme,
          width,
          height,
          key,
          errors,
          baseline: screenshots ? 'missing' : 'disabled',
          changedPixels: null,
          changedRatio: null,
        };
        const context: ScenarioContext = {
          page,
          fixture,
          name,
          width,
          height,
          key,
          row,
          root,
          out,
          screenshots,
          errors,
          setup,
          behavior: themeIndex === 0,
        };
        try {
          if (fixture.layoutFixture) {
            context.server = server;
            context.fixtureURL = `http://127.0.0.1:${port}/${name}.html`;
            await runScenarioChecks('layout', context);
            if (!context.model) throw new Error(`Missing layout fixture result for ${name}.`);
          } else {
            await runScenarioChecks('beforeNavigate', context);
            await page.goto(
              `http://127.0.0.1:${port}/${fixture.browser ? 'browser.html' : ''}?scenario=${encodeURIComponent(name)}${fixture.browser ? '&key=arc_fixture_browser_key' : ''}&theme=${theme}`,
            );
            await page.waitForFunction(
              (name) =>
                document.documentElement.dataset.scenarioError ||
                document.documentElement.dataset.scenarioReady === name,
              name,
              { timeout: 15000 },
            );
            await page.evaluate(async () => {
              await new Promise(requestAnimationFrame);
              await new Promise(requestAnimationFrame);
              const dialogs = [...document.querySelectorAll('.layer-dialog')].filter(
                (node) => getComputedStyle(node).visibility !== 'hidden',
              );
              const panels = [...document.querySelectorAll('.layer-panel')];
              const expected = Math.max(0, dialogs.length - (panels.length ? 0 : 1));
              if (dialogs.length && document.querySelectorAll('.layer-scrim').length !== expected)
                throw new Error('Only nested dialogs may show a scrim.');
            });
            await runScenarioChecks('prepare', context);
            const model = await page.evaluate(() => window.__ARC_VIEW_MODEL__());
            if (!model.scenario?.ready) throw new Error(model.scenario?.error || 'Fixture task detail is not ready');
            if (!fixture.page && model.homepage?.mode !== 'tasks' && !model.topology)
              throw new Error('No rendered topology exported');
            const actualAgents = representedTopologyRoots(model.topology, 1);
            if (
              !fixture.page &&
              model.homepage?.mode !== 'tasks' &&
              fixture.agents.some((a) => !actualAgents.includes(a))
            )
              throw new Error('Fixture agents were not rendered');
            const representedTasks =
              model.homepage?.tasks.length ?? model.topology?.tasks.reduce((sum, task) => sum + (task.count ?? 1), 0);
            if (
              !fixture.page &&
              !fixture.panel &&
              representedTasks !== fixture.tasks.length + (fixture.homepage?.remoteTaskCount ?? 0)
            )
              throw new Error(`Task count mismatch: ${representedTasks}/${fixture.tasks.length}`);
            if (fixture.panel?.kind === 'agent' && model.panels.agent?.agent !== fixture.panel.id)
              throw new Error('Agent panel not opened');
            if (fixture.panel?.kind === 'source' && model.panels.source !== fixture.panel.id)
              throw new Error('Source panel not opened');
            context.model = model;
            await runScenarioChecks('verify', context);

            context.model = await page.evaluate(() => window.__ARC_VIEW_MODEL__());
          }
          await writeFile(path.join(out, `${key}.json`), JSON.stringify(context.model, null, 2));
          if (screenshots) {
            const buffer = await page.screenshot({ path: path.join(out, `${key}.png`), animations: 'disabled' });
            if (previous) {
              let baseline;
              try {
                baseline = await readFile(path.join(base, previous, `${key}.png`));
              } catch {}
              if (baseline) {
                const before = PNG.sync.read(baseline),
                  after = PNG.sync.read(buffer);
                await writeFile(path.join(out, `${key}-before.png`), baseline);
                if (before.width === after.width && before.height === after.height) {
                  const diff = new PNG({ width: after.width, height: after.height });
                  row.changedPixels = pixelmatch(before.data, after.data, diff.data, after.width, after.height, {
                    threshold: 0.1,
                  });
                  row.changedRatio = row.changedPixels / (after.width * after.height);
                  row.baseline = row.changedPixels ? 'changed' : 'unchanged';
                  await writeFile(path.join(out, `${key}-diff.png`), PNG.sync.write(diff));
                } else row.baseline = 'dimensions-changed';
              }
            }
          }
          if (!fixture.layoutFixture) await runScenarioChecks('afterCapture', context);
        } catch (error) {
          errors.push((error instanceof Error ? error.stack : undefined) ?? String(error));
          if (screenshots)
            await page.screenshot({ path: path.join(out, `${key}-error.png`), animations: 'disabled' }).catch(() => {});
        }
        if (errors.length) {
          report.failures.push(key);
          console.error(`${key}: ${errors.join('; ')}`);
        }
        report.scenarios.push(row);
        await page.close();
        if (errors.length) passed.delete(passKey);
        else passed.add(passKey);
        if (errors.length && !keepGoing) break scenarioLoop;
      }
    }
  }
  if (fingerprint !== (await uiFingerprint(root, runtime)))
    throw new Error('UI inputs changed during acceptance. Rerun the affected scenarios.');
  await writeFile(cacheFile, JSON.stringify({ fingerprint, passed: [...passed] }) + '\n');
} finally {
  await browser?.close();
  await server.close();
}
const escape = (s: unknown) =>
  String(s).replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' } as Record<string, string>)[c],
  );
await writeFile(path.join(out, 'report.json'), JSON.stringify(report, null, 2));
await writeFile(
  path.join(out, 'index.html'),
  `<!doctype html><meta charset="utf-8"><title>ARC UI acceptance</title><style>body{font:14px system-ui;background:#eee;color:#222;margin:24px}section{background:white;padding:16px;margin:16px 0;border-radius:12px}figure{margin:0}img{width:100%;border:1px solid #ccc} .images{display:grid;grid-template-columns:repeat(auto-fit,minmax(280px,1fr));gap:12px}.changed{border-left:6px solid #d88b00}code{white-space:pre-wrap}</style><h1>ARC UI acceptance · ${engine}</h1><p>Previous: ${escape(report.previous ?? (screenshots ? 'none — first run has no baseline' : 'screenshots disabled'))} · executed: ${report.scenarios.length} · reused: ${report.reused.length} · failures: ${report.failures.length}</p>${report.scenarios.map((r) => `<section class="${r.baseline.includes('changed') && r.baseline !== 'unchanged' ? 'changed' : ''}"><h2>${escape(r.key)} · ${r.baseline} ${r.changedPixels ?? ''}</h2>${r.errors.length ? `<code>${escape(r.errors.join('\n'))}</code>` : ''}${screenshots ? `<div class="images">${r.baseline !== 'missing' ? `<figure><figcaption>Previous</figcaption><img src="${r.key}-before.png"></figure>` : ''}<figure><figcaption>Current</figcaption><a href="${r.key}.png"><img src="${r.key}.png"></a></figure>${r.changedPixels !== null ? `<figure><figcaption>Pixel diff (${(r.changedRatio! * 100).toFixed(3)}%)</figcaption><img src="${r.key}-diff.png"></figure>` : ''}</div>` : '<p>Screenshots disabled; layout measurements are in report.json.</p>'}<a href="${r.key}.json">View model</a></section>`).join('')}`,
);
console.log(
  JSON.stringify({
    ok: !report.failures.length,
    executed: report.scenarios.length,
    reused: report.reused.length,
    directory: out,
    report: path.join(out, 'index.html'),
    failures: report.failures,
  }),
);
process.exitCode = report.failures.length ? 1 : 0;
