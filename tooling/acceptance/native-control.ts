import { toolResult } from '../mcp-result.ts';
import { assertNextCalls } from './continuations.ts';
import { promisify } from 'node:util';
import { existsSync } from 'node:fs';
import { execFile, execFileSync, spawn } from 'node:child_process';
import { copyFile, mkdtemp, mkdir, rename, rm, stat, utimes, writeFile } from 'node:fs/promises';
import { randomUUID } from 'node:crypto';
import { createInterface } from 'node:readline';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const project = fileURLToPath(new URL('../../', import.meta.url));

export function testCoreBinary(target = process.env.ARC_TEST_TARGET_DIR || path.resolve(project, 'dist/native-tests')) {
  return process.env.ARC_TEST_BINARY || path.join(target, process.platform === 'win32' ? 'arc.exe' : 'arc');
}

function buildTestBinary(output: string, entry: string, tags: string[] = []) {
  if (
    !existsSync(path.join(project, 'internal/core/browser_dist/browser.html')) ||
    !existsSync(path.join(project, 'internal/core/browser_dist/theme-init.js'))
  ) {
    execFileSync(process.execPath, ['tooling/prepare-desktop.ts'], { cwd: project, stdio: 'inherit' });
  }
  execFileSync('go', ['build', '-tags', ['arcbrowser', ...tags].join(','), '-o', output, entry], {
    cwd: project,
    env: { ...process.env, CGO_ENABLED: '0' },
    stdio: 'inherit',
  });
}

export function prepareFixtureBinary(target: string) {
  if (process.env.ARC_TEST_FIXTURE_BINARY) return process.env.ARC_TEST_FIXTURE_BINARY;
  const destination = path.join(target, process.platform === 'win32' ? 'contract-fixture.exe' : 'contract-fixture');
  buildTestBinary(destination, './cmd/contract-fixture', ['arcfixture']);
  return destination;
}

export async function prepareCoreBinary(target: string) {
  const executable = `arc${process.platform === 'win32' ? '.exe' : ''}`;
  const source = testCoreBinary(target);
  if (!process.env.ARC_TEST_BINARY) {
    buildTestBinary(source, './cmd/arc');
  }
  const binDirectory = path.join(target, 'debug', 'bin');
  const destination = path.join(binDirectory, executable);
  const sourceStat = await stat(source);
  const matchesSource = async () => {
    try {
      const destinationStat = await stat(destination);
      return destinationStat.size === sourceStat.size && destinationStat.mtime.getTime() === sourceStat.mtime.getTime();
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ENOENT') return false;
      throw error;
    }
  };
  if (await matchesSource()) return;
  await mkdir(binDirectory, { recursive: true });
  const temporary = path.join(binDirectory, `.${executable}.${process.pid}.${randomUUID()}.tmp`);
  try {
    await copyFile(source, temporary);
    await utimes(temporary, sourceStat.atime, sourceStat.mtime);
    try {
      await rename(temporary, destination);
    } catch (error) {
      if (!(await matchesSource())) throw error;
    }
  } finally {
    await rm(temporary, { force: true });
  }
}

export async function nativeControl(script: string, extraEnv: Record<string, string> = {}) {
  const directory = await mkdtemp(path.join(tmpdir(), 'arc-control-'));
  if (extraEnv.ARC_DEV_INSTANCE_ID) {
    await mkdir(path.join(directory, 'state'));
    await writeFile(
      path.join(directory, 'state/acceptance-instance.json'),
      JSON.stringify({ instanceId: extraEnv.ARC_DEV_INSTANCE_ID }),
    );
  }
  const fixture = path.join(directory, 'server.mjs');
  await writeFile(fixture, script);
  const target = process.env.ARC_TEST_TARGET_DIR || path.resolve('dist/native-tests');
  const executable = prepareFixtureBinary(target);
  await prepareCoreBinary(target);
  const launch = async () => {
    const processHandle = spawn(executable, ['http'], {
      env: {
        ...process.env,
        ARC_STATE_DIR: path.join(directory, 'state'),
        CODEX_HOME: path.join(directory, 'codex'),
        ARC_FIXTURE_SCRIPT: fixture,
        ARC_FIXTURE_BINARY: process.execPath,
        ...extraEnv,
      },
      stdio: ['pipe', 'pipe', 'inherit'],
    });
    const lines = createInterface({ input: processHandle.stdout });
    const endpoint = JSON.parse((await lines[Symbol.asyncIterator]().next()).value!);
    return { processHandle, lines, endpoint };
  };
  let runtime = await launch();
  const stop = async () => {
    if (runtime.processHandle.exitCode === null && runtime.processHandle.signalCode === null) {
      const exited = new Promise<void>((resolve) => runtime.processHandle.once('exit', () => resolve()));
      runtime.processHandle.stdin.end('\n');
      await exited;
    }
    runtime.lines.close();
  };
  const api = async (route: string, body?: unknown, method = body === undefined ? 'GET' : 'POST') => {
    const response = await fetch(`http://127.0.0.1:${runtime.endpoint.port}/api/${route}`, {
      method,
      headers: { authorization: `Bearer ${runtime.endpoint.token}`, 'content-type': 'application/json' },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    return response.json() as Promise<any>;
  };
  const call = async <T = unknown>(op: string, args: Record<string, unknown> = {}) => {
    const value = await api('cli/control', { op, args });
    const result = toolResult<T>(value);
    assertNextCalls(result);
    return result;
  };
  const sourceResponse = async (
    ingressId: string,
    op: string,
    args: Record<string, unknown> = {},
    tool: 'act' | 'query' = 'act',
  ) => {
    const response = await fetch(`http://127.0.0.1:${runtime.endpoint.port}/mcp/${ingressId}`, {
      method: 'POST',
      headers: { authorization: `Bearer ${runtime.endpoint.token}`, 'content-type': 'application/json' },
      body: JSON.stringify({
        jsonrpc: '2.0',
        id: 1,
        method: 'tools/call',
        params: { name: tool, arguments: { op, args } },
      }),
    });
    const value = (await response.json()) as any;
    assertNextCalls(toolResult(value.result));
    return value;
  };
  const sourceCall = async <T = unknown>(
    ingressId: string,
    op: string,
    args: Record<string, unknown> = {},
    tool: 'act' | 'query' = 'act',
  ) => {
    const value = await sourceResponse(ingressId, op, args, tool);
    return toolResult<T>(value.result);
  };
  type PendingReceipt = { state: string; requestId: string };
  const completed = async <T extends PendingReceipt = PendingReceipt>(
    op: string,
    args: Record<string, unknown> = {},
  ) => {
    let result = await call<T>(op, {
      ...(['codex_create', 'codex_send', 'agent_create', 'agent_send'].includes(op)
        ? { purpose: 'self-test', notify: null }
        : {}),
      ...args,
    });
    const deadline = Date.now() + 10000;
    while (['reserved', 'executing'].includes(result.state)) {
      if (Date.now() > deadline) throw new Error('Fixture receipt did not finish');
      await new Promise((resolve) => setTimeout(resolve, 20));
      result = await call<T>('receipt', { requestId: result.requestId });
    }
    return result;
  };
  const shell = async (command: string) => {
    const env = { ...process.env, ARC_STATE_DIR: path.join(directory, 'state') };
    if (process.platform === 'win32') {
      const quoted = `"${executable.replaceAll('"', '\\"')}"`;
      return promisify(execFile)(
        process.env.ComSpec || 'cmd.exe',
        ['/d', '/s', '/c', command.replace('arc cli', `${quoted} cli`)],
        { env },
      );
    }
    const quoted = "'" + executable.replaceAll("'", "'\\''") + "'";
    return promisify(execFile)('/bin/sh', ['-c', command.replace('arc cli', `${quoted} cli`)], { env });
  };
  const desktopGet = async (route: string) => {
    const { stdout } = await promisify(execFile)(executable, ['desktop-get', route], {
      env: { ...process.env, ARC_STATE_DIR: path.join(directory, 'state') },
    });
    return JSON.parse(stdout);
  };
  return {
    api,
    call,
    sourceCall,
    sourceResponse,
    completed,
    shell,
    desktopGet,
    async restart(prepare?: (directory: string) => Promise<void>) {
      await stop();
      if (prepare) await prepare(path.join(directory, 'state'));
      runtime = await launch();
    },
    async close() {
      await stop();
      await rm(directory, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
    },
  };
}
