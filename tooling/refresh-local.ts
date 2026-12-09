import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { closeSync, existsSync, mkdirSync, openSync, renameSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import { requireMainCheckout } from './coding-lane.ts';
import { buildDesktop } from './desktop-build.ts';
import { desktopName, developmentConfig, developmentEnvironment } from './dev-identity.ts';
import { runHeavyBuild } from './heavy-build.ts';
import { installLocal } from './install-local.ts';

const { values, positionals } = parseArgs({
  options: { background: { type: 'string' }, 'test-destination': { type: 'string' } },
  allowPositionals: true,
});
const [app] = positionals;
const { background, 'test-destination': testDestination } = values;
if (
  process.platform !== 'darwin' ||
  process.arch !== 'arm64' ||
  positionals.length > 1 ||
  [background, testDestination].some((value) => value !== undefined && !path.isAbsolute(value))
) {
  throw new Error(
    'Usage on Apple Silicon macOS: npm run desktop:refresh -- [candidate.app] [--background /absolute/new-directory] [--test-destination /absolute/arc-godev-home/Name.app]',
  );
}
requireMainCheckout();
const testEnvironment = testDestination ? developmentEnvironment(path.dirname(testDestination)) : undefined;
const script = fileURLToPath(import.meta.url);

function writeReceipt(file: string, result: unknown) {
  writeFileSync(file + '.tmp', JSON.stringify(result) + '\n', { mode: 0o600 });
  renameSync(file + '.tmp', file);
}

if (background) {
  mkdirSync(background, { mode: 0o700 });
  const log = path.join(background, 'refresh.log');
  const receipt = path.join(background, 'result.json');
  const fd = openSync(log, 'wx', 0o600);
  try {
    const args = [
      script,
      ...(testDestination ? ['--test-destination', testDestination] : []),
      ...(app ? ['--', app] : []),
    ];
    const child = spawn(process.execPath, args, {
      detached: true,
      env: { ...process.env, ARC_REFRESH_RECEIPT: receipt },
      stdio: ['ignore', fd, fd],
    });
    await once(child, 'spawn');
    child.unref();
    console.log(JSON.stringify({ state: 'started', pid: child.pid, log, receipt }));
  } finally {
    closeSync(fd);
  }
} else {
  const receipt = process.env.ARC_REFRESH_RECEIPT;
  try {
    if (process.env.ARC_HEAVY_BUILD_HELD !== '1') {
      process.exitCode = runHeavyBuild();
      if (process.exitCode && receipt && !existsSync(receipt)) {
        writeReceipt(receipt, { state: 'failed', exitCode: process.exitCode });
      }
    } else {
      const name = testEnvironment ? developmentConfig(testEnvironment).productName : desktopName;
      const candidate =
        app ??
        path.join(
          await buildDesktop({
            debug: true,
            noImage: true,
            development: Boolean(testDestination),
          }),
          name + '.app',
        );
      const result = await installLocal(candidate, testDestination);
      if (receipt) writeReceipt(receipt, result);
      console.log(JSON.stringify(result));
    }
  } catch (error) {
    if (receipt)
      writeReceipt(receipt, { state: 'failed', error: error instanceof Error ? error.message : String(error) });
    throw error;
  }
}
