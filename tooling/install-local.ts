import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { existsSync, readFileSync, mkdtempSync, renameSync, rmSync, mkdirSync, realpathSync } from 'node:fs';
import { createInterface } from 'node:readline';
import { backupRoot, pruneInstallBackups } from './install-backups.ts';
import path from 'node:path';
import {
  developmentConfig,
  developmentEnvironment,
  desktopIdentifier,
  desktopName,
  desktopExecutable,
} from './dev-identity.ts';

function hashBinary(file: string) {
  return createHash('sha256').update(readFileSync(file)).digest('hex');
}

export async function installLocal(candidateArg: string, testDestination: string | undefined) {
  const testInstall = Boolean(testDestination);
  const candidate = path.resolve(candidateArg);
  const destination = testDestination
    ? path.resolve(testDestination)
    : path.join('/Applications', desktopName + '.app');
  const targetHome = realpathSync(path.dirname(destination));
  const target = path.join(targetHome, path.basename(destination));
  if (!target.endsWith('.app') || !candidate.endsWith('.app') || realpathSync(candidate) === target)
    throw new Error('Choose a separate candidate .app bundle.');
  const env = testInstall ? developmentEnvironment(targetHome) : process.env;
  const run = (file: string, args: string[]) => execFileSync(file, args, { encoding: 'utf8', timeout: 30_000, env });
  const identifier = run('/usr/libexec/PlistBuddy', [
    '-c',
    'Print :CFBundleIdentifier',
    path.join(candidate, 'Contents/Info.plist'),
  ]).trim();
  if (testInstall ? identifier !== developmentConfig(env).identifier : identifier !== desktopIdentifier) {
    throw new Error('Use a package matching the selected installation identity.');
  }
  run(process.execPath, [
    path.join(import.meta.dirname, 'check-package.ts'),
    candidate,
    ...(testInstall ? ['--adhoc'] : []),
  ]);
  const backups = testInstall ? path.join(targetHome, 'install-backups') : backupRoot;
  const cli = path.join(target, 'Contents/Resources/bin/arc');
  const read = (...args: string[]) => JSON.parse(run(cli, ['cli', ...args])).result;
  const staging = mkdtempSync(path.join(targetHome, '.arc-install-'));
  let release, directory;
  let quitRequested = false;
  let retainRecovery = false;
  try {
    const staged = path.join(staging, desktopName + '.app');
    run('/usr/bin/ditto', [candidate, staged]);
    run('/usr/bin/codesign', ['--verify', '--deep', '--strict', staged]);
    const resources = path.join(staged, 'Contents/Resources/bin');
    const version = run(path.join(resources, 'arc'), ['--version']).trim();
    const { build: sourceRevision } = JSON.parse(readFileSync(path.join(resources, 'build-metadata.json'), 'utf8'));
    const coreBuild = hashBinary(path.join(resources, 'arc'));
    const desktopBuild = hashBinary(path.join(staged, 'Contents/MacOS', desktopExecutable));
    const preparation = spawn(path.join(resources, 'arc'), ['front-door-prepare', '--hold'], {
      env,
      stdio: ['pipe', 'pipe', 'inherit'],
    });
    const preparedExit = new Promise((resolve) => preparation.once('close', resolve));
    const lines = createInterface({ input: preparation.stdout })[Symbol.asyncIterator]();
    preparation.stdin.on('error', () => {});
    const waitFor = async (expected: string | undefined) => {
      const timer = setTimeout(() => preparation.kill(), 35_000);
      try {
        if ((await lines.next()).value !== expected) {
          throw new Error(`Front-door preparation did not report ${expected}. See the helper output.`);
        }
      } finally {
        clearTimeout(timer);
      }
    };
    release = async () => {
      if (!preparation.stdin.writableEnded) preparation.stdin.end();
      await preparedExit;
    };
    const previous = path.join(staging, 'previous.bundle');
    await once(preparation, 'spawn');
    await waitFor('locked');
    const installed = existsSync(target);
    if (testInstall && installed) {
      const existing = run('/usr/libexec/PlistBuddy', [
        '-c',
        'Print :CFBundleIdentifier',
        path.join(target, 'Contents/Info.plist'),
      ]).trim();
      if (existing !== identifier || realpathSync(target) !== target)
        throw new Error('The test destination already contains a different application.');
    }
    mkdirSync(backups, { recursive: true });
    directory = mkdtempSync(path.join(backups, '.pending-'));
    if (installed) {
      const archive = path.join(directory, 'previous-app.zip');
      run('/usr/bin/ditto', ['-c', '-k', '--keepParent', target, archive]);
      console.log(`Backup: ${archive}`);
    }
    if (!testInstall) {
      const oldDesktop = read('app', 'status');
      const oldCore = read('call', 'health');
      if (!oldDesktop.executable.startsWith(target + '/Contents/'))
        throw new Error('The running Desktop must be the installed target.');
      quitRequested = true;
      read('app', 'quit');
      const pids = [oldDesktop.pid, oldCore.pid];
      for (const pid of pids) {
        try {
          process.kill(pid, 'SIGTERM');
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
        }
      }
      const alive = (pid: number) => {
        try {
          process.kill(pid, 0);
          return true;
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code === 'ESRCH') return false;
          throw error;
        }
      };
      const deadline = Date.now() + 10_000;
      while (pids.some(alive)) {
        if (Date.now() > deadline) throw new Error('Installed processes did not exit.');
        await new Promise((resolve) => setTimeout(resolve, 100));
      }
    }
    preparation.stdin.write('1');
    await waitFor('ready');
    if (installed) {
      renameSync(target, previous);
      retainRecovery = true;
    }
    try {
      renameSync(staged, target);
    } catch (error) {
      if (installed) {
        renameSync(previous, target);
        retainRecovery = false;
      }
      throw error;
    }
    await release();
    let core, desktop;
    if (!testInstall) {
      run('/usr/bin/open', ['-g', target]);
      const healthDeadline = Date.now() + 30_000;
      while (true) {
        try {
          core = read('call', 'health');
          desktop = read('app', 'status');
          if (core?.state === 'ready' && core.build === coreBuild && desktop?.build === desktopBuild) break;
        } catch {}
        if (Date.now() > healthDeadline)
          throw new Error(
            'Desktop and Core did not report the installed build; retain the pending backup for recovery.',
          );
        await new Promise((resolve) => setTimeout(resolve, 200));
      }
    }
    console.log(`Installed: ${target}`);
    let backup;
    if (installed) {
      const completed = path.join(backups, `installed-${Date.now()}`);
      renameSync(directory, completed);
      backup = path.join(completed, 'previous-app.zip');
      console.log(`Backup retained: ${backup}`);
    }
    retainRecovery = false;
    if (!testInstall) console.log(JSON.stringify(pruneInstallBackups()));
    return { state: 'installed', target, version, sourceRevision, coreBuild, core, desktop, backup };
  } catch (error) {
    await release?.();
    if (quitRequested && existsSync(target)) run('/usr/bin/open', ['-g', target]);
    throw error;
  } finally {
    if (!retainRecovery) {
      try {
        if (directory) rmSync(directory, { recursive: true, force: true });
      } finally {
        rmSync(staging, { recursive: true, force: true });
      }
    }
  }
}
