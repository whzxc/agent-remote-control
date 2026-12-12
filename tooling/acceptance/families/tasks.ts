import type { ScenarioCheck } from '../ui-types.ts';
import { readFile } from 'node:fs/promises';
import path from 'node:path';
import { chooseSpec, escapeRegex } from './shared.ts';
export const checks: ScenarioCheck[] = [
  {
    stage: 'verify',
    order: 24,
    visual: false,
    async run({ page, name }) {
      if (name !== 'source-panel-live-preview') return;
      const source = page.locator('.source-dispatch-list');
      const active = source.getByRole('article', { name: 'Active synthetic dispatch', exact: true });
      await active.getByText('Synthetic running answer', { exact: true }).waitFor({ timeout: 10000 });
      const older = source.getByRole('article', { name: 'Earlier completed dispatch 1', exact: true });
      await older.scrollIntoViewIfNeeded();
      await older.getByText('Synthetic answer for fixture-turn-0-1', { exact: true }).waitFor({ timeout: 10000 });
      const reads = () =>
        page.evaluate(async () => {
          const { scenarioResponse } = (await import(
            String('/scenarios.ts')
          )) as typeof import('arc-fixture:scenarios.ts');
          return scenarioResponse('fixture/live-preview-reads', 'POST') as boolean[];
        });
      const clickCard = async (card: typeof active) => {
        await card.scrollIntoViewIfNeeded();
        await card.click({ position: { x: 24, y: 24 } });
      };
      const detail = page.locator('.task-timeline');
      await reads();
      await clickCard(active);
      await detail.getByText('Synthetic running answer', { exact: true }).waitFor({ timeout: 10000 });
      const initial = await reads();
      if (!initial.includes(true)) throw new Error('Selected live turn did not request recent preview');
      if ((await detail.locator('.task-turn').count()) !== 1)
        throw new Error('Live preview unexpectedly expanded older turns');
      await page.evaluate(async () => {
        const { scenarioResponse } = (await import(
          String('/scenarios.ts')
        )) as typeof import('arc-fixture:scenarios.ts');
        scenarioResponse('fixture/live-preview-update', 'POST');
      });
      await detail.getByText('Synthetic live update sentinel', { exact: true }).waitFor({ timeout: 12000 });
      const back = async () => {
        await page.locator('.task-back-button').click({ timeout: 8000 });
        if (!(await source.isVisible())) {
          await page.keyboard.press('Escape');
          await page.getByRole('dialog').waitFor({ state: 'hidden', timeout: 8000 });
          await page.locator('[data-source-node="fixture-source"] button').first().click({ timeout: 8000 });
        }
        await source.waitFor({ timeout: 8000 });
      };
      for (const turn of [1, 2]) {
        await back();
        const card = source.getByRole('article', { name: `Earlier completed dispatch ${turn}`, exact: true });
        await clickCard(card);
        await detail
          .getByText(`Synthetic answer for fixture-turn-0-${turn}`, { exact: true })
          .waitFor({ timeout: 10000 });
        await back();
        await clickCard(active);
        await detail.getByText('Synthetic live update sentinel', { exact: true }).waitFor({ timeout: 10000 });
      }
    },
  },
  {
    stage: 'verify',
    order: 25,
    visual: false,
    async run({ page, name }) {
      if (name !== 'source-panel-turn-preview') return;
      const source = page.locator('.source-dispatch-list');
      const latest = source.getByRole('article', { name: 'Latest completed dispatch', exact: true });
      await latest.getByText('Synthetic answer for fixture-turn-0-17', { exact: true }).waitFor({ timeout: 10000 });
      for (let turn = 1; turn <= 4; turn++) {
        const card = source.getByRole('article', { name: `Earlier completed dispatch ${turn}`, exact: true });
        await card.scrollIntoViewIfNeeded({ timeout: 8000 });
        await card
          .getByText(`Synthetic answer for fixture-turn-0-${turn}`, { exact: true })
          .waitFor({ timeout: 10000 });
      }
    },
  },
  {
    stage: 'verify',
    order: 26,
    async run({ page, fixture, name, root }) {
      if (!name.startsWith('task-owner-backend-')) return;
      const messages = JSON.parse(await readFile(path.join(root, 'ui/locales', fixture.language + '.json'), 'utf8'));
      const route = fixture.tasks[0].ownership!.dispatchBackend;
      const text =
        messages['detail.backend.' + route.backend] +
        (route.reason ? ' · ' + messages['detail.backend.unreachable'] : '');
      await page.getByRole('dialog').getByText(text, { exact: true }).waitFor();
    },
  },
  {
    stage: 'verify',
    order: 27,
    visual: false,
    async run(context) {
      const { page, fixture, name, root } = context;
      let { model } = context;
      try {
        if (name === 'antigravity-task') {
          const messages = JSON.parse(
            await readFile(path.join(root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
          );
          const task = fixture.tasks[0];
          const panel = page.getByRole('dialog', { name: task.title, exact: true });
          await panel.getByRole('status').filter({ hasText: messages['detail.state.done'] }).waitFor();
          await panel
            .locator('p:visible')
            .filter({ hasText: task.entries!.find((entry) => entry.phase === 'final_answer')!.text })
            .first()
            .waitFor();
          const work = [messages['detail.workedFor'].split('{')[0], messages['detail.worked']]
            .map(escapeRegex)
            .join('|');
          await panel.getByRole('button', { name: new RegExp(`^(${work})`) }).click();
          for (const entry of task.entries!.filter((entry) => entry.type === 'error')) {
            await panel.getByText(entry.text, { exact: true }).waitFor();
          }
          await panel.getByRole('status').filter({ hasText: messages['detail.state.done'] }).waitFor();
        }
      } finally {
        context.model = model;
      }
    },
  },
  {
    stage: 'verify',
    order: 28,
    visual: true,
    async run(context) {
      const { page, fixture, name, key, root, out, screenshots } = context;
      let { model } = context;
      try {
        if (name === 'task-states' || name === 'task-review-unavailable' || name === 'dispatch-states') {
          const messages = JSON.parse(
            await readFile(path.join(root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
          );
          if (name === 'task-review-unavailable') {
            const panel = page.getByRole('dialog', { name: fixture.tasks[0].title, exact: true });
            await panel.getByRole('status').filter({ hasText: messages['detail.state.done'] }).waitFor();
            const reviewFailure = panel.getByRole('alert');
            await reviewFailure.waitFor();
            if (!(await reviewFailure.innerText()).includes(messages['detail.reviewUnavailable']))
              throw new Error('Review read failure was not reported');
            await reviewFailure.getByRole('button', { name: messages.retry, exact: true }).click();
            await reviewFailure.waitFor();
            await reviewFailure.getByRole('button', { name: messages.retry, exact: true }).waitFor();
            await panel.getByRole('status').filter({ hasText: messages['detail.state.done'] }).waitFor();
            const view = await page.evaluate(() => window.__ARC_VIEW_MODEL__());
            if (view.taskDetail?.state && view.taskDetail.state !== 'done')
              throw new Error('Review availability changed execution state');
          }
          if (name === 'task-states') {
            const panel = page.getByRole('dialog', { name: 'Codex', exact: true });
            const expected = ['running', 'needsYou', 'done', 'failed', 'interrupted', 'done'];
            for (const [index, state] of expected.entries()) {
              const button = panel.getByRole('button', {
                name: `${messages['homepage.openDetail']}: ${fixture.tasks[index].title}`,
                exact: true,
              });
              await button.waitFor();
              const description = await button.getAttribute('aria-description');
              if (description !== messages[`detail.state.${state}`])
                throw new Error(`Missing ${state} execution description`);
              if (state === 'failed' || state === 'interrupted') {
                const card = panel.getByRole('article', { name: fixture.tasks[index].title, exact: true });
                await card
                  .getByRole('status')
                  .filter({ hasText: messages[`detail.state.${state}`] })
                  .waitFor();
              }
            }
          }
          if (name === 'dispatch-states') {
            const source = page.getByRole('dialog', { name: 'Claude', exact: true });
            const heading = source.getByRole('banner').getByRole('heading', { name: 'Claude', exact: true });
            const earlier = source.getByRole('button', { name: /Earlier completed dispatch/ });
            await earlier.waitFor();
            if ((await earlier.getAttribute('aria-description')) !== messages['detail.state.done'])
              throw new Error('Earlier dispatch inherited the state of a later turn');
            const running = source.getByRole('article', { name: 'Current running dispatch', exact: true });
            await running.getByRole('region', { name: messages['homepage.recentSteps'] }).waitFor();
            await source
              .getByRole('article', { name: 'Submission awaiting-approval', exact: true })
              .getByRole('status')
              .filter({ hasText: messages['sourcePanel.awaitingApproval'] })
              .waitFor();
            await source
              .getByRole('article', { name: 'Submission reserved', exact: true })
              .getByRole('status')
              .filter({ hasText: messages['desktopRecovery.preparing'] })
              .waitFor();
            await source
              .getByRole('article', { name: 'Prepare Desktop for dispatch', exact: true })
              .getByRole('status')
              .filter({ hasText: messages['desktopRecovery.waiting'] })
              .waitFor();
            const independent = source.getByRole('button', {
              name: messages['desktopRecovery.independentAction'],
              exact: true,
            });
            await independent.click();
            await independent.waitFor({ state: 'hidden' });
            await source
              .getByRole('article', { name: 'Submission failed', exact: true })
              .getByRole('alert')
              .filter({ hasText: /Codex Desktop.*v99/ })
              .waitFor();
            const top = await heading.boundingBox();
            await earlier.scrollIntoViewIfNeeded();
            const after = await heading.boundingBox();
            if (!top || !after || Math.abs(top.y - after.y) > 1)
              throw new Error('The source header moved while scrolling dispatch history.');
            await earlier.click();
            await page.getByRole('status').filter({ hasText: messages['detail.state.done'] }).waitFor();
            await page
              .getByRole('banner')
              .getByText(messages['detail.selectedTurn'].replace('{count}', '1'), { exact: true })
              .waitFor();
          }
          if (screenshots) await page.screenshot({ path: path.join(out, `${key}-states.png`), animations: 'disabled' });
        }
      } finally {
        context.model = model;
      }
    },
  },
  {
    stage: 'verify',
    order: 29,
    visual: false,
    async run(context) {
      const { page, fixture, row } = context;
      let { model } = context;
      try {
        if (fixture.metadataOnlyHistory) {
          const started = performance.now();
          const localeMessage = JSON.parse(
            await readFile(path.join(context.root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
          )['homepage.openDetail'];
          for (const count of [20, 40, 60]) {
            const row = page.getByRole('button', {
              name: `${localeMessage}: Review project change ${count}`,
              exact: true,
            });
            await row.waitFor();
            await row.scrollIntoViewIfNeeded();
          }
          row.historyPaginationMs = Math.round(performance.now() - started);
          await page
            .getByRole('button', { name: `${localeMessage}: Review project change 1`, exact: true })
            .scrollIntoViewIfNeeded();
        }
      } finally {
        context.model = model;
      }
    },
  },
  {
    stage: 'verify',
    order: 30,
    visual: false,
    async run(context) {
      const { page, fixture, name, root } = context;
      let { model } = context;
      try {
        if (name === 'dispatch-spec') {
          const messages = JSON.parse(
            await readFile(path.join(root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
          );
          for (const [index, task] of fixture.tasks.entries()) {
            await page
              .getByRole('article', { name: task.title, exact: true })
              .getByRole('button', { name: `${messages['homepage.openDetail']}: ${task.title}`, exact: true })
              .click();
            const dialog = page.getByRole('dialog', { name: task.title, exact: true });
            if (index === 0)
              await dialog
                .getByRole('img', {
                  name: new RegExp(
                    `Example Three.*${messages['dispatchSpec.effort.medium']}.*${messages['activity.fast']}`,
                  ),
                })
                .first()
                .waitFor();
            else if (index === 1) {
              await dialog
                .getByRole('img', { name: new RegExp(`Example Five.*${messages['dispatchSpec.effort.high']}`) })
                .first()
                .waitFor();
              if (await dialog.getByRole('img', { name: new RegExp(messages['activity.fast']) }).count())
                throw new Error('Default service tier displayed Fast');
            } else
              await dialog
                .getByRole('img', { name: new RegExp(task.spec!.effort!) })
                .first()
                .waitFor();
            await page.keyboard.press('Escape');
            await dialog.waitFor({ state: 'hidden' });
          }
        }
      } finally {
        context.model = model;
      }
    },
  },
  {
    stage: 'verify',
    order: 33,
    visual: true,
    async run(context) {
      const { page, fixture, root } = context;
      let { model } = context;
      try {
        if (fixture.taskRelationships) {
          const { verifyTaskRelationships } = await import('../task-relationships.ts');
          const messages = JSON.parse(
            await readFile(path.join(root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
          );
          await verifyTaskRelationships(page, fixture, messages);
        }
      } finally {
        context.model = model;
      }
    },
  },
  {
    stage: 'verify',
    order: 34,
    visual: false,
    async run(context) {
      const { page, fixture, name, row, root } = context;
      let { model } = context;
      try {
        if (fixture.detailTask !== undefined) {
          const task = fixture.tasks[fixture.detailTask!];
          if (name === 'timeline-recent') {
            const messages = JSON.parse(
              await readFile(path.join(root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
            );
            const reply = task.finalAnswer!.split('\n')[0];
            const detail = page.getByRole('dialog', { name: task.title, exact: true });
            const latest = detail.getByRole('paragraph').filter({ hasText: new RegExp(`^${escapeRegex(reply)}$`) });
            await latest.waitFor();
            const older = detail.getByRole('button', { name: new RegExp(escapeRegex(reply)) });
            if (await older.count()) throw new Error('Older turns loaded before the recent reply was shown');
            await detail.getByLabel(messages['timeline.title'], { exact: true }).press('Home');
            await older.waitFor();
            await latest.waitFor();
          }
          if (task.parent !== undefined) {
            const messages = JSON.parse(
              await readFile(path.join(root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
            );
            const detail = page.getByRole('dialog', { name: task.title, exact: true });
            if (await page.locator('.activity-slot').getByRole('button').count())
              throw new Error('The replaced task queue remains accessible behind the detail panel');
            const parent = fixture.tasks[task.parent];
            await detail
              .getByRole('button', { name: `${messages['homepage.openDetail']}: ${parent.title}`, exact: true })
              .click();
            await page.getByRole('dialog', { name: parent.title, exact: true }).waitFor();
            await page.keyboard.press('Escape');
            await page.getByRole('dialog').waitFor({ state: 'hidden' });
            await page.getByRole('radio', { name: messages['homepage.tasks'], exact: true }).click();
            const card = page.getByRole('article', { name: task.title, exact: true });
            if (!(await card.count()))
              await page
                .getByRole('button', { name: new RegExp(`^${escapeRegex(messages['homepage.recent'])}`) })
                .click();
            await card
              .getByRole('button', { name: `${messages['homepage.openDetail']}: ${task.title}`, exact: true })
              .click();
            await detail.waitFor();
          }
          row.taskAccessibility = await page
            .getByRole('dialog', { name: fixture.tasks[fixture.detailTask!].title, exact: true })
            .ariaSnapshot();
        }
      } finally {
        context.model = model;
      }
    },
  },
  {
    stage: 'verify',
    order: 35,
    visual: false,
    async run(context) {
      const { page, fixture, root } = context;
      let { model } = context;
      try {
        if (fixture.taskModelChoice) {
          const messages = JSON.parse(
            await readFile(path.join(root, 'ui/locales', `${fixture.language}.json`), 'utf8'),
          );
          await page.getByRole('button', { name: messages['taskDispatch.title'], exact: true }).click();
          const dialog = page.getByRole('dialog', { name: messages['taskDispatch.title'], exact: true });
          await dialog.getByRole('button', { name: messages['dispatchDefaults.spec'], exact: true }).click();
          await chooseSpec(page, messages, 'GPT-6.1 Sol', messages['dispatchSpec.effort.max']);
          await page.keyboard.press('Escape');
          await page
            .getByRole('dialog', { name: messages['dispatchDefaults.spec'], exact: true })
            .waitFor({ state: 'hidden' });
          await page.waitForFunction(
            (label) => document.activeElement?.getAttribute('aria-label') === label,
            messages['dispatchDefaults.spec'],
          );
          await page.keyboard.press('Escape');
          await page.getByRole('dialog', { name: fixture.tasks[fixture.detailTask!].title, exact: true }).waitFor();
          await page.getByRole('button', { name: messages['taskDispatch.title'], exact: true }).click();
          await dialog
            .getByRole('button', { name: messages['dispatchDefaults.spec'], exact: true })
            .getByRole('img', {
              name: new RegExp(`GPT-6\\.1 Sol.*${escapeRegex(messages['dispatchSpec.effort.max'])}`),
            })
            .waitFor();
          await page.keyboard.press('Escape');
        }
      } finally {
        context.model = model;
      }
    },
  },
];
