import type { Page } from 'playwright';
import type { ScenarioFixture, Messages } from './tooling/acceptance/ui-types.ts';
import { readFileSync } from 'node:fs';
import path from 'node:path';

type Preparation = {
  scenario: string;
  closeHosting?: boolean;
  openDeployment?: boolean;
  children?: boolean;
  expandYesterday?: boolean;
  emptyTask?: boolean;
  modelDialog?: boolean;
  modelPicker?: boolean;
  modelMenu?: boolean;
  axClosed?: boolean;
  requestEntry?: boolean;
  accountAction?: 'edit' | 'remove' | 'add' | 'reauth' | 'waiting' | 'expired';
  side?: -1 | 1;
  task?: string;
};

const prepared: Partial<Record<string, Preparation>> = {
  'hosting-home': { scenario: 'relay-hosting-light', closeHosting: true },
  'hosting-deploy': { scenario: 'relay-hosting-light', openDeployment: true },
  'grouped-task-children': { scenario: 'homepage-task-family', children: true },
  'daily-task-groups-expanded': { scenario: 'homepage-task-daily-overflow', expandYesterday: true },
  'task-detail-empty-body': { scenario: 'homepage-task-family', emptyTask: true },
  'model-dialog': { scenario: 'timeline-multi-turn', modelDialog: true },
  'model-picker': { scenario: 'timeline-multi-turn', modelPicker: true },
  'model-menu': { scenario: 'timeline-multi-turn', modelPicker: true, modelMenu: true },
  'board-ax-closed': { scenario: 'coordination-ax-light', axClosed: true },
  'board-ax-detail': { scenario: 'coordination-ax-light', axClosed: true },
  'approval-permission': { scenario: 'request-sheet-permission', requestEntry: true },
  'approval-question': { scenario: 'request-sheet-question', requestEntry: true },
  'agent-account-edit': { scenario: 'agent-platform-lifecycle', accountAction: 'edit' },
  'agent-account-remove': { scenario: 'agent-platform-lifecycle', accountAction: 'remove' },
  'agent-account-claude-add': { scenario: 'agent-platform-lifecycle', accountAction: 'add' },
  'agent-account-reauth': { scenario: 'agent-platform-lifecycle', accountAction: 'reauth' },
  'agent-account-reauth-waiting': { scenario: 'agent-platform-lifecycle', accountAction: 'waiting' },
  'agent-account-reauth-expired': { scenario: 'agent-platform-lifecycle', accountAction: 'expired' },
  'board-unavailable': { scenario: 'coordination-unavailable' },
  'portrait-topology-sources-folded': { scenario: 'portrait-topology-0', side: -1 },
  'portrait-topology-agents-folded': { scenario: 'portrait-topology-0', side: 1 },
};

export default {
  requires: '>=0.17.18',
  design: 'design',
  check: {
    strictLayers: true,
    lifecycle: true,
    strictMotion: true,
    sourceHygiene: {
      languages: ['javascript', 'typescript', 'go'],
      exclude: ['behavior/**'],
    },
  },
  output: 'output/design',
  kit: {
    engine: 'react',
    paths: {
      '@/': 'ui/',
    },
    roots: ['ui/components/kit', 'ui/components/ui', 'ui/components', 'ui/lib', 'ui'],
    ui: ['ui/components/kit'],
    packages: ['@base-ui/react', 'class-variance-authority', 'clsx', 'tailwind-merge', 'lucide-react', 'motion'],
    css: ['ui/styles/kit.css'],
    tokens: 'tailwind-kit',
  },
  compare: {
    port: 5188,
    viewport: '1280x800',
    async start({ port, root }: { port: number; root: string }) {
      const { createServer } = await import('vite');
      const server = await createServer({
        mode: 'fixtures',
        cacheDir: path.join(root, 'node_modules/.vite-adg'),
        configFile: path.join(root, 'vite.config.ts'),
        server: { port, strictPort: true },
        logLevel: 'error',
      });
      await server.listen();
      return () => server.close();
    },
    fixture(reference: string) {
      const [name, runTheme] = reference.split('@');
      const scenario = prepared[name]?.scenario ?? name;
      const fixture: ScenarioFixture = JSON.parse(
        readFileSync(new URL(`./tooling/acceptance/scenarios/${scenario}.json`, import.meta.url), 'utf8'),
      );
      return {
        url: `/?scenario=${encodeURIComponent(scenario)}&theme=${runTheme ?? fixture.theme ?? 'light'}`,
        theme: (runTheme ?? fixture.theme) === 'dark' ? 'dark' : 'light',
        locale: fixture.language === 'zh-CN' ? 'zh-CN' : 'en-US',
        clock: fixture.clock ?? '2026-01-01T00:00:00Z',
        timezone: fixture.timezone ?? 'Asia/Shanghai',
      };
    },
    async ready(page: Page, reference: string) {
      const [name] = reference.split('@');
      const preparation = prepared[name];
      const scenario = preparation?.scenario ?? name;
      await page.waitForFunction(
        (name) =>
          document.documentElement.dataset.scenarioError || document.documentElement.dataset.scenarioReady === name,
        scenario,
        { timeout: 15000 },
      );
      const error = await page.evaluate(() => document.documentElement.dataset.scenarioError);
      if (error) throw new Error(`ARC fixture ${name}: ${error}`);
      if (preparation?.closeHosting) {
        await page.getByRole('region', { name: 'Relay hosting', exact: true }).press('Escape');
        await page.locator('.layer-panel').waitFor({ state: 'hidden' });
      }
      if (preparation?.openDeployment) {
        await page.getByRole('button', { name: 'Deploy new relay', exact: true }).click();
        await page.getByRole('dialog', { name: 'Deploy new relay' }).waitFor();
      }
      if (preparation?.expandYesterday)
        await page
          .getByRole('region', { name: '昨天', exact: true })
          .getByRole('button', { name: '展开 4 个任务', exact: true })
          .click();
      if (preparation?.children) await page.getByRole('button', { name: /4 个子任务/ }).click();
      if (preparation?.emptyTask)
        await page
          .getByRole('article', { name: '检查新会话的初始状态' })
          .getByRole('button', { name: /打开任务详情:/ })
          .click();
      if (['agent-panel-loading', 'agent-platform-loading', 'source-panel-loading'].includes(name)) {
        await page.getByRole('dialog').getByText('正在加载…', { exact: true }).waitFor();
      }
      if (preparation?.modelPicker || preparation?.modelDialog) {
        await page.getByRole('button', { name: '本任务模型', exact: true }).click();
        await page.locator('.task-dispatch-fields .select-trigger').waitFor();
        if (preparation.modelPicker) await page.locator('.task-dispatch-fields .select-trigger').click();
        if (preparation.modelMenu) {
          await page.getByRole('button', { name: '默认模型: 跟随任务', exact: true }).click();
        }
      }
      if (preparation?.requestEntry) {
        await page.locator('.task-detail-layer').waitFor();
        await page.waitForFunction(() => window.__ARC_VIEW_MODEL__().taskDetail?.timeline, undefined, {
          timeout: 5000,
        });
        await page.locator('.request-entry').getByRole('button', { name: '打开', exact: true }).waitFor();
      }
      if (preparation?.task) {
        const host = scenario === 'approval' ? page : page.locator('.agent-overview-layer');
        await host.getByRole('button', { name: preparation.task, exact: true }).press('Enter');
        await page.locator('.task-detail-layer').waitFor();
        await page.waitForFunction(() => window.__ARC_VIEW_MODEL__().taskDetail?.timeline, undefined, {
          timeout: 5000,
        });
        if (name.startsWith('approval-'))
          await page.locator('.request-entry').getByRole('button', { name: '打开', exact: true }).waitFor();
      }
      if (preparation?.axClosed) {
        const messages: Messages = JSON.parse(
          readFileSync(new URL('./ui/locales/zh-CN.json', import.meta.url), 'utf8'),
        );
        await page.getByRole('button', { name: messages['center.open'], exact: true }).click();
        await page.getByRole('radio', { name: 'AX', exact: true }).click();
        await page
          .getByText(messages['center.ax.open'].replace('{count}', '5'), { exact: true })
          .filter({ visible: true })
          .first()
          .waitFor();
        await page.evaluate(() => document.fonts.ready);
        const dropdown = page.getByRole('combobox', { name: messages['center.ax.filter'], exact: true });
        if (await dropdown.count()) await dropdown.click();
        const closed = messages['center.ax.closed'].replace('{count}', '12');
        await page
          .getByRole('radio', { name: closed, exact: true })
          .or(page.getByRole('option', { name: closed, exact: true }))
          .click();
      }
      const accountAction = preparation?.accountAction;
      if (accountAction === 'edit' || accountAction === 'remove') {
        const card = page.getByRole('region', { name: accountAction === 'edit' ? 'Team' : 'Studio', exact: true });
        await card
          .getByRole('button', { name: accountAction === 'edit' ? '编辑别名' : '移除账号', exact: true })
          .click();
      } else if (accountAction) {
        if (accountAction === 'add') await page.getByRole('button', { name: '添加账号', exact: true }).click();
        else
          await page
            .getByRole('region', { name: 'Studio', exact: true })
            .getByRole('button', { name: '重新登录', exact: true })
            .click();
        const dialog = page.getByRole('dialog', {
          name: accountAction === 'add' ? '添加 Claude Code 账号' : '重新登录 · Studio',
        });
        await dialog.getByRole('combobox', { name: '登录浏览器', exact: true }).click();
        await page.getByRole('option', { name: 'Google Chrome · Profile A', exact: true }).click();
        if (accountAction === 'waiting' || accountAction === 'expired') {
          await dialog.getByRole('button', { name: '开始登录', exact: true }).click();
          const code = dialog.getByRole('textbox', { name: '授权码（浏览器显示时填写）', exact: true });
          await code.waitFor();
          if (accountAction === 'expired') {
            await code.fill('fixture-expired-code');
            await dialog.getByRole('button', { name: '提交授权码', exact: true }).click();
            await dialog.getByText('登录链接已过期', { exact: true }).waitFor();
          }
        }
      }
      if (name === 'board-unavailable') {
        await page.getByRole('button', { name: 'Open board', exact: true }).click();
        await page
          .getByRole('dialog', { name: 'Board', exact: true })
          .getByText(/SCENARIO_BOARD_UNAVAILABLE/)
          .waitFor();
      }
      if (preparation?.side) {
        const side = preparation.side;
        await page
          .getByRole('button', { name: side === -1 ? 'Collapse control sources' : 'Collapse Agents', exact: true })
          .press('Enter');
        await page.waitForFunction(
          (side) => {
            const topology = window.__ARC_VIEW_MODEL__().topology;
            return (
              topology?.orientation === 'portrait' &&
              !topology.orientationPending &&
              topology.nodes.filter((node) => node.side === side && !node.parent && node.position).length === 0
            );
          },
          side,
          { timeout: 5000 },
        );
        await page.evaluate(async () => {
          await new Promise(requestAnimationFrame);
          if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
          await new Promise(requestAnimationFrame);
        });
      }
    },
    block: ['**/api/**'],
  },
};
