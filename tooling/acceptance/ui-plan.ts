import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import { readFile } from 'node:fs/promises';

export const smokeScenarios = [
  'idle',
  'agent-panel-short',
  'task-states',
  'approval',
  'studio-connections',
  'portrait-topology-accounts',
  'task-timeline-scroll',
  'p3-welcome',
  'updates-settings',
  'relay-hosting-light',
];

export function selectScenarios(files: string[], { all = false, filter }: { all?: boolean; filter?: string } = {}) {
  if (all && filter) throw new Error('Choose --all or --scenario, not both.');
  const patterns = filter ? filter.split(',') : all ? ['*'] : smokeScenarios;
  const selected = new Set<string>();
  for (const pattern of patterns) {
    const matches = files.filter((file: string) =>
      pattern.endsWith('*') ? file.startsWith(pattern.slice(0, -1)) : file === `${pattern}.json`,
    );
    if (!pattern || !matches.length) throw new Error(`No acceptance scenario matches ${JSON.stringify(pattern)}.`);
    for (const file of matches) selected.add(file);
  }
  return [...selected].sort((a, b) => a.localeCompare(b, 'en'));
}

export function caseKey({
  name,
  theme,
  width,
  height,
}: {
  name: string;
  theme: string;
  width: number;
  height: number;
}) {
  return `${name}@${theme}-${width}x${height}`;
}

export function reusableCases(
  cache: { fingerprint: string; passed: string[] } | undefined,
  fingerprint: string,
  fresh = false,
) {
  return new Set(!fresh && cache?.fingerprint === fingerprint ? cache.passed : []);
}

export async function uiFingerprint(
  root: string,
  runtime: { browser: string; node: string; platform: string; arch: string },
) {
  const names = execFileSync(
    'git',
    [
      'ls-files',
      '--cached',
      '--others',
      '--exclude-standard',
      '-z',
      '--',
      'ui',
      'tooling/acceptance',
      'tooling/version.ts',
      'tooling/dev-state.ts',
      'tooling/dev-identity.ts',
      'design/tokens.css',
      'shared/core/ingress-config.json',
      'shared/core/builtins.json',
      'vite.config.ts',
      'package.json',
      'package-lock.json',
    ],
    { cwd: root, encoding: 'utf8' },
  );
  const hash = createHash('sha256').update(JSON.stringify(runtime));
  for (const name of [...new Set(names.split('\0').filter(Boolean))].sort()) {
    hash.update(name).update('\0');
    try {
      hash.update(await readFile(`${root}/${name}`));
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOENT') throw error;
      hash.update('deleted');
    }
    hash.update('\0');
  }
  return hash.digest('hex');
}
