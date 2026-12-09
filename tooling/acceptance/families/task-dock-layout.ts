import type { Locator } from 'playwright';
import type { ScenarioCheck } from '../ui-types.ts';
import assert from 'node:assert/strict';
import copy from '../../../ui/locales/en.json' with { type: 'json' };

export const checks: ScenarioCheck[] = [
  {
    stage: 'layout',
    order: 10,
    visual: true,
    async run(context) {
      if (context.name !== 'task-dock-layout') return;
      const { page, fixtureURL: url, server, root, errors } = context;
      const viewport = page.viewportSize();
      assert.ok(server && url && viewport);
      const entry = `/@fs/${root.replaceAll('\\', '/')}/tooling/acceptance/fixtures/task-dock-layout.tsx`;
      const html = await server.transformIndexHtml(
        new URL(url).pathname,
        `<!doctype html><meta charset="utf-8"><style>.dock-layout-panel { width: min(var(--fixture-panel-width), calc(100vw - 2 * var(--layer-side-margin))) !important; }</style><div id="fixture"></div><script type="module" src="${entry}"></script>`,
      );
      await page.route(url, (route) => route.fulfill({ contentType: 'text/html', body: html }));
      page.setDefaultTimeout(3000);
      const layouts = [];
      let scenario = '';
      const inside = async (child: Locator, parent: Locator) => {
        const [a, b] = await Promise.all([child.boundingBox(), parent.boundingBox()]);
        assert.ok(a && b);
        assert.ok(
          a.x >= b.x && a.y >= b.y && a.x + a.width <= b.x + b.width && a.y + a.height <= b.y + b.height,
          JSON.stringify({ scenario, child: a, parent: b }),
        );
      };
      for (const width of [420, 320]) {
        for (const options of [2, 12, -12]) {
          scenario = JSON.stringify({ viewport, width, options });
          await page.goto(url);
          await page.waitForFunction(() => typeof window.mountTaskDock === 'function');
          assert.deepEqual(errors, []);
          const mount = (count: number) =>
            page.evaluate(
              ({ width, count }) => {
                window.mountTaskDock(width, count);
              },
              { width, count },
            );
          await mount(0);
          const panel = page.getByRole('dialog', { name: 'Task layout fixture', exact: true, includeHidden: true });
          const timeline = page.getByLabel(copy['timeline.title'], { exact: true });
          await timeline.waitFor();
          const initial = await timeline.boundingBox();
          assert.ok(initial);
          await mount(options);
          const bodyWidth = await page.locator('.task-detail-layer').evaluate((node) => node.clientWidth);
          const narrow = bodyWidth <= 360;
          assert.equal(
            narrow,
            width === 320 || viewport.width <= 360,
            `${scenario}: task body ${bodyWidth}px, panel ${(await panel.boundingBox())?.width}px`,
          );
          if (narrow) await page.getByRole('button', { name: new RegExp(`${copy['detail.openRequest']}$`) }).click();
          const surface = narrow ? page.getByRole('dialog', { name: copy['detail.needsYou'], exact: true }) : timeline;
          const dock = page.getByRole('region', { name: copy['detail.needsYou'], exact: true });
          const submit = (narrow ? surface : dock).getByRole('button', {
            name: copy[options < 0 ? 'detail.approve' : 'detail.sendAnswer'],
            exact: true,
          });
          const routing = (narrow ? surface : dock).getByRole('status');
          try {
            await submit.waitFor();
          } catch (error) {
            throw new Error(
              `${scenario}: ${error instanceof Error ? error.message : String(error)}\n${await page.locator('body').ariaSnapshot()}`,
              {
                cause: error,
              },
            );
          }
          await routing.waitFor();
          if (narrow) {
            await inside(surface.locator('[data-slot="dialog-body"]'), surface);
            await inside(routing, surface);
          } else {
            await inside(submit, dock);
            await inside(routing, dock);
          }
          const scrollTarget =
            options < 0 ? dock.getByText(/Preview line 1:/) : dock.getByRole('radio', { name: /Route 1\b/ });
          if (options > 0) {
            const snapshot = await dock.ariaSnapshot();
            assert.equal((snapshot.match(/^\s*- radio\b/gm) ?? []).length, options);
            assert.equal(await dock.getByRole('radio', { name: '', exact: true }).count(), 0);
          }
          if (options > 0) await scrollTarget.click();
          assert.equal(await submit.isEnabled(), true);
          const scrolled = await scrollTarget.evaluate((element, approval) => {
            const content = element.closest('.task-input-sheet')
              ? element.closest('[data-slot="dialog-body"]')
              : element.closest(approval ? '.task-request-preview' : '.task-question-options');
            if (!content) throw new Error('Missing request content scroller.');
            content.scrollTop = 0;
            content.scrollTop = content.scrollHeight - content.clientHeight;
            return content.scrollTop > 0;
          }, options < 0);
          if (Math.abs(options) > 2) assert.ok(scrolled, scenario);
          if (narrow) {
            await inside(submit, surface);
            await inside(routing, surface);
          } else {
            await submit.scrollIntoViewIfNeeded();
            await inside(submit, timeline);
            await routing.scrollIntoViewIfNeeded();
            await inside(routing, timeline);
            const remaining = await timeline.boundingBox();
            assert.ok(remaining && remaining.height > 0, scenario);
            await inside(timeline, panel);
          }
          const bounds = await surface.boundingBox();
          assert.ok(bounds && bounds.y >= 0 && bounds.y + bounds.height <= viewport.height, scenario);
          layouts.push({ width, options, narrow, scrolled, bounds });
        }
      }
      context.model = { layouts };
    },
  },
];
