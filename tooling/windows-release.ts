import { spawn, execFileSync, type SpawnOptions } from 'node:child_process';
import { readFile, writeFile, rm } from 'node:fs/promises';
import path from 'node:path';
import {
  fileDigest,
  dependencyEnv,
  type InstallerReceipt,
  type PlatformBuild,
  type StageTimer,
} from './release-support.ts';
import { installDependencies } from './build-cache.ts';
import { buildOnlyEnv, archiveReceipt, verifier } from './release-signing.ts';
import { collectDesktop, installerName, signLegacyPayload } from './release-desktop.ts';
import { desktopExecutable } from './dev-identity.ts';

export function runCommand(file: string, args: string[], options: SpawnOptions = {}) {
  return new Promise<void>((resolve, reject) => {
    const child = spawn(file, args, { stdio: 'inherit', ...options });
    child.once('error', reject);
    child.once('close', (code, signal) =>
      code === 0 ? resolve() : reject(new Error(`${file} exited ${code ?? signal}`)),
    );
  });
}

export function validateWindowsReceipt(
  receipt: InstallerReceipt,
  { version, sourceSha, digest }: { version: string; sourceSha: string; digest: string },
) {
  if (
    !/^[a-f0-9]{40}$/.test(sourceSha) ||
    receipt.version !== version ||
    receipt.sourceSha !== sourceSha ||
    receipt.arch !== 'x86_64' ||
    receipt.file !== `agent-remote-control_${version}_x64-setup.exe` ||
    receipt.sha256 !== digest.replace(/^sha256:/, '')
  )
    throw new Error('Windows receipt version/SHA/architecture/checksum mismatch');
}

const capture = (file: string, args: readonly string[]) =>
  execFileSync(file, args, { encoding: 'utf8', maxBuffer: 16 * 1024 ** 2 }).trim();

export function checkLocalWindowsTools(env = process.env) {
  const makensis = env.ARC_MAKENSIS || 'makensis';
  try {
    execFileSync(makensis, ['-VERSION'], { env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
  } catch (error) {
    throw new Error(
      `Windows cross-packaging requires NSIS (${makensis}); install with "brew install makensis". (${error instanceof Error ? error.message : String(error)})`,
    );
  }
}

export async function prepareLocalSource(
  name: string,
  sourceSha: string,
  env: NodeJS.ProcessEnv,
  timer: StageTimer,
  stageName: string,
) {
  const source = path.resolve('release-artifacts', name);
  await timer.run(stageName, async () => {
    try {
      await readFile(path.join(source, '.git/HEAD'));
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOENT') throw error;
      await runCommand('git', ['clone', '--no-hardlinks', '.', source]);
    }
    await Promise.all(
      ['desktop/gen', 'desktop/runtime'].map((rel) => rm(path.join(source, rel), { recursive: true, force: true })),
    );
    if (capture('git', ['-C', source, 'status', '--porcelain'])) throw new Error(`${name} release checkout is dirty`);
    await runCommand('git', ['-C', source, 'fetch', path.resolve('.'), sourceSha]);
    if (capture('git', ['-C', source, 'rev-parse', 'HEAD']) !== sourceSha) {
      await runCommand('git', ['-C', source, 'checkout', '--detach', sourceSha]);
    }
    await Promise.all(
      ['desktop/gen', 'desktop/runtime'].map((rel) => rm(path.join(source, rel), { recursive: true, force: true })),
    );
    await installDependencies(source, () => runCommand('npm', ['ci'], { cwd: source, env: dependencyEnv(env) }));
  });
  return source;
}

export async function buildWindows({ sourceSha, version, output, env, timer }: PlatformBuild) {
  const source = await prepareLocalSource('.windows-source', sourceSha, env, timer, 'Windows checkout/dependencies');
  const parent = path.join(source, 'dist/windows-release');
  const target = 'windows-amd64';
  const input = path.join(parent, target);
  await runCommand(
    process.execPath,
    ['tooling/desktop-build.ts', '--release', '--target', 'windows/amd64', '--output', parent],
    { cwd: source, env: { ...buildOnlyEnv(env), ARC_BUILD_VERSION: version, ARC_RELEASE_PLATFORM: 'windows' } },
  );
  await timer.run('Windows staging verification', async () => {
    console.log(
      verifier(
        'verify-windows',
        version,
        [path.join(input, desktopExecutable + '.exe'), path.join(input, 'bin', 'arc.exe')],
        { publicOnly: true, env },
      ),
    );
    const archive = await collectDesktop({ target, version, input, output });
    const file = installerName(target, version);
    const digest = await fileDigest(path.join(output, file));
    const receipt = {
      version,
      sourceSha,
      arch: 'x86_64',
      file,
      sha256: digest.slice(7),
      archive: await archiveReceipt(archive),
    };
    validateWindowsReceipt(receipt, { version, sourceSha, digest });
    await signLegacyPayload({
      target,
      version,
      output,
      base: `https://github.com/whzxc/agent-remote-control/releases/download/v${version}`,
      env,
    });
    if (
      capture('git', ['-C', source, 'status', '--porcelain']) ||
      capture('git', ['-C', source, 'rev-parse', 'HEAD']) !== sourceSha
    ) {
      throw new Error('Windows build changed source');
    }
    await writeFile(path.join(output, 'windows-receipt.json'), JSON.stringify(receipt, null, 2) + '\n');
  });
}

export async function buildMac({ sourceSha, output, env, timer }: Omit<PlatformBuild, 'version'>) {
  const source = await prepareLocalSource('.macos-source', sourceSha, env, timer, 'macOS checkout/dependencies');
  const parent = path.join(source, 'dist/desktop-release');
  await runCommand(
    process.execPath,
    ['tooling/desktop-build.ts', '--release', '--target', 'darwin/arm64', '--output', parent],
    { cwd: source, env: { ...buildOnlyEnv(env), ARC_RELEASE_PLATFORM: 'mac' } },
  );
  await timer.run('macOS staging verification', async () => {
    const version = env.ARC_BUILD_VERSION!,
      target = 'darwin-arm64';
    await collectDesktop({ target, version, input: path.join(parent, target), output });
    await signLegacyPayload({
      target,
      version,
      output,
      base: `https://github.com/whzxc/agent-remote-control/releases/download/v${version}`,
      env,
    });
    if (
      capture('git', ['-C', source, 'status', '--porcelain']) ||
      capture('git', ['-C', source, 'rev-parse', 'HEAD']) !== sourceSha
    )
      throw new Error('macOS build changed source');
    await writeFile(
      path.join(output, 'macos-receipt.json'),
      JSON.stringify({ version, sourceSha, arch: 'aarch64' }) + '\n',
    );
  });
}
