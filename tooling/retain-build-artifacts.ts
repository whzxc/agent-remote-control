import type { ReleaseState } from './release-support.ts';
import { readdir, readFile, rm, stat } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export async function retainBuildArtifacts(root: string, apply = false) {
  const report = { retained: [] as string[], removed: [] as string[] };
  const list = (directory: string) =>
    readdir(directory, { withFileTypes: true }).catch((error) => {
      if (error.code === 'ENOENT') return [];
      throw error;
    });
  const desktop = path.join(root, 'dist/desktop');
  for (const platform of ['darwin-arm64', 'windows-amd64']) {
    const packages = [];
    for (const entry of await list(desktop)) {
      if (!entry.isDirectory() || !/^\d+\.\d+\.\d+$/.test(entry.name)) continue;
      const directory = path.join(desktop, entry.name, platform);
      const image = await list(directory);
      if (
        !image.some(
          (file) =>
            file.isFile() &&
            /\.(dmg|exe)$/.test(file.name) &&
            (file.name.endsWith('.dmg') || file.name.endsWith('-setup.exe')),
        )
      )
        continue;
      packages.push({ directory, modified: (await stat(directory)).mtimeMs });
    }
    packages.sort((a, b) => b.modified - a.modified);
    report.retained.push(...packages.slice(0, 2).map((value) => value.directory));
    for (const { directory } of packages.slice(2)) {
      if (apply) await rm(directory, { recursive: true });
      report.removed.push(directory);
    }
  }
  const directory = path.join(root, 'release-artifacts');
  const groups = new Map<string, { folder: string; state: ReleaseState; modified: number }[]>();
  for (const entry of await list(directory)) {
    if (!entry.isDirectory() || !entry.name.startsWith('v')) continue;
    const folder = path.join(directory, entry.name);
    let state: ReleaseState;
    try {
      state = JSON.parse(await readFile(path.join(folder, 'release-state.json'), 'utf8'));
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ENOENT') continue;
      throw error;
    }
    if (!state.complete) continue;
    for (const platform of state.platforms) {
      const group = groups.get(platform) || [];
      group.push({ folder, state, modified: (await stat(path.join(folder, 'release-state.json'))).mtimeMs });
      groups.set(platform, group);
    }
  }
  const keep = new Set<string>();
  const completed = new Map<string, ReleaseState>();
  for (const group of groups.values()) {
    group.sort((a, b) => b.modified - a.modified);
    for (const item of group.slice(0, 2)) keep.add(item.folder);
    for (const item of group) completed.set(item.folder, item.state);
  }
  report.retained.push(...keep);
  for (const [folder, state] of completed) {
    if (keep.has(folder)) continue;
    for (const asset of state.assets) {
      if (path.basename(asset.name) !== asset.name) throw new Error(`Invalid artifact name: ${asset.name}`);
      if (!/\.(dmg|exe|tar\.gz)(\.sig)?$/.test(asset.name)) continue;
      const file = path.join(folder, asset.name);
      if (!(await list(folder)).some((entry) => entry.isFile() && entry.name === asset.name)) continue;
      if (apply) await rm(file);
      report.removed.push(file);
    }
  }
  return report;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const { parseArgs } = await import('node:util');
  const { values } = parseArgs({ options: { apply: { type: 'boolean', default: false } } });
  console.log(
    JSON.stringify(await retainBuildArtifacts(fileURLToPath(new URL('../', import.meta.url)), values.apply), null, 2),
  );
}
