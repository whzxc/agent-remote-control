import type { ScenarioCheck, ScenarioContext, ScenarioFixture } from '../ui-types.ts';
import { readdir } from 'node:fs/promises';

type Family = { checks?: ScenarioCheck[]; bothThemes?: (fixture: ScenarioFixture) => boolean };

const modules: Family[] = await Promise.all(
  (await readdir(new URL('.', import.meta.url)))
    .filter((name) => name.endsWith('.ts') && !name.endsWith('.d.ts') && !['index.ts', 'shared.ts'].includes(name))
    .sort()
    .map((name) => import(new URL(name, import.meta.url).href)),
);
const checks = modules.flatMap((module) => module.checks ?? []).sort((a, b) => a.order - b.order);

export const requiresBothThemes = (fixture: ScenarioFixture) => modules.some((module) => module.bothThemes?.(fixture));
export async function runScenarioChecks(stage: ScenarioCheck['stage'], context: ScenarioContext) {
  for (const check of checks) {
    if (check.stage === stage && (context.behavior || check.visual)) await check.run(context);
  }
}
