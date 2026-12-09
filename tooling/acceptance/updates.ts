import type { ChildProcess, ExecFileOptionsWithStringEncoding } from 'node:child_process';
import type { ServerResponse } from 'node:http';
import { toolResult } from '../mcp-result.ts';
import { requireMainCheckout } from '../coding-lane.ts';
import assert from 'node:assert/strict';
import { createHash, randomBytes } from 'node:crypto';
import { createServer } from 'node:http';
import { execFile, spawn } from 'node:child_process';
import { promisify } from 'node:util';
import { mkdir, mkdtemp, readFile, writeFile, open, realpath } from 'node:fs/promises';
import path from 'node:path';
import { build as buildClient } from 'vite-plus';
import { developmentConfig, developmentEnvironment } from '../dev-identity.ts';
import { coreRequest, processAlive, readCore, stopCore, stopDevelopmentFrontDoor } from '../dev-core.ts';
import { rehearsalSigning, verifier } from '../release-signing.ts';

type TaskHost = { hostProtocol: number; hostPid: number; hostStart: string; agentPid: number; ackedOffset: number };
type UpdateView = { error: string; phase: string; ready: boolean; version?: string; downloaded: number };
type UpdateAction = 'check' | 'download' | 'install';
type AppStatus = { executable: string; pid: number; version: string; build: string };
type CoreHealth = { pid: number; build: string; state: string };
type Transfer = { at: string; error: boolean };
type Case = { name: string; ok: boolean; seconds: number };
type Report = {
  cases: Case[];
  temporary: string;
  stateDir: string;
  version: string;
  runtimeErrors?: string[];
  launchError?: string;
  install?: object;
  task?: object;
  ok?: boolean;
  error?: string;
  transfers?: Transfer[];
  cleanupError?: string;
};

if (process.platform !== 'darwin' || process.arch !== 'arm64')
  throw new Error('Update acceptance requires an Apple Silicon Mac');
const execute = promisify(execFile);
const root = path.resolve(import.meta.dirname, '../..');
process.chdir(root);
const [flag, directory] = process.argv.slice(2);
if (flag && (flag !== '--directory' || !directory || !path.isAbsolute(directory) || process.argv.length !== 4)) {
  throw new Error('Usage: npm run accept:updates [--directory /absolute/evidence]');
}
if (!directory) requireMainCheckout();
const parent = directory || path.join(root, 'output/acceptance');
await mkdir(parent, { recursive: true });
const out = await realpath(await mkdtemp(path.join(parent, 'updates-')));
const temporary = await realpath(await mkdtemp(path.join(out, 'arc-godev-home-')));
const environment = developmentEnvironment(temporary, {
  ...process.env,
  ARC_DEV_INSTANCE_ID: randomBytes(6).toString('hex'),
});
const stateDir = environment.ARC_STATE_DIR;
const identity = developmentConfig(environment);
const target = path.join(temporary, `${identity.productName}.app`);
const agent = 'update-fixture';
const releaseTask = path.join(temporary, 'release-task');
let taskId: string | undefined, fixtureHost: TaskHost | undefined;
await mkdir(path.join(stateDir, 'agents'), { recursive: true });
const agentScript = path.join(temporary, 'agent.mjs');
await writeFile(
  agentScript,
  `
import {createInterface} from 'node:readline';
import {existsSync} from 'node:fs';
const emit = value => process.stdout.write(JSON.stringify(value)+'\\n');
const update = value => emit({method:'session/update',params:{sessionId:'update-session',update:value}});
let timer;
const input=createInterface({input:process.stdin});
input.on('close',()=>{clearInterval(timer);process.exit(0);});
input.on('line',line=>{
 const request=JSON.parse(line);
 if(request.method==='initialize') emit({id:request.id,result:{protocolVersion:1,agentCapabilities:{loadSession:true}}});
 if(request.method==='session/new'||request.method==='session/load') emit({id:request.id,result:{sessionId:'update-session'}});
 if(request.method==='session/prompt') {
  update({sessionUpdate:'tool_call',toolCallId:'held-tool',title:'Fixture tool',kind:'other',status:'in_progress'});
  timer=setInterval(()=>{
   if(!existsSync(${JSON.stringify(releaseTask)})) return;
   clearInterval(timer);
   update({sessionUpdate:'tool_call_update',toolCallId:'held-tool',status:'completed'});
   update({sessionUpdate:'agent_message_chunk',content:{type:'text',text:'UPDATE_TASK_COMPLETED'}});
   emit({id:request.id,result:{stopReason:'end_turn'}});
  },100);
 }
 if(request.method==='session/cancel') {clearInterval(timer);process.exit(0);}
});
`,
);
await writeFile(
  path.join(stateDir, 'agents/manifests.json'),
  JSON.stringify([{ id: agent, command: process.execPath, args: [agentScript], versionArgs: [], protocol: 'acp-v1' }]),
);
await writeFile(path.join(stateDir, 'task-settings.json'), JSON.stringify({ autoOpenCodex: false }));
const manifest = { version: '0.0.1', notes: 'Direct update acceptance', date: new Date().toISOString() };
const name = 'acceptance.app.tar.gz';
let payload: NonSharedBuffer;
let expected: { desktop: string; core: string };
let checkError = false,
  assetError = false,
  child: ChildProcess | undefined;
let observed: UpdateView | undefined,
  instance: string | undefined,
  nextId = 0,
  waiting: ServerResponse | undefined;
const commands: { id: number; action: UpdateAction }[] = [],
  results = new Map<number, { error?: string; view: UpdateView }>();
const clientDirectory = path.join(temporary, 'frontend');
const transfers: Transfer[] = [],
  report: Report = { cases: [], temporary, stateDir, version: manifest.version };
const sleep = (ms: number | undefined) => new Promise((resolve) => setTimeout(resolve, ms));
const server = createServer(async (req, res) => {
  res.setHeader('Access-Control-Allow-Origin', '*');
  if (req.url === '/next') {
    if (commands.length) res.end(JSON.stringify(commands.shift()));
    else {
      waiting = res;
      res.on('close', () => {
        if (waiting === res) waiting = undefined;
      });
    }
    return;
  }
  if (req.method === 'POST') {
    let body = '';
    try {
      for await (const chunk of req) body += chunk;
    } catch (error) {
      if (req.aborted || (error as NodeJS.ErrnoException).code === 'ECONNRESET') return;
      (report.runtimeErrors ??= []).push(String(error));
      if (!res.destroyed) res.end();
      return;
    }
    if (res.destroyed) return;
    let value;
    try {
      value = JSON.parse(body);
    } catch {
      res.writeHead(400);
      res.end();
      return;
    }
    if (req.url === '/hello') {
      instance = value.instance;
      observed = undefined;
    }
    if (req.url === '/state' && value.instance === instance) observed = value.view;
    if (req.url === '/result') results.set(value.id, value);
    if (req.url === '/error' && value.instance === instance) (report.runtimeErrors ??= []).push(value.error);
    res.end('{}');
    return;
  }
  if (req.url === '/update-darwin-arm64.json') {
    res.setHeader('Content-Type', 'application/json');
    res.writeHead(checkError ? 503 : 200);
    res.end(checkError ? '{"error":"fixture unavailable"}' : JSON.stringify(manifest));
  } else if (req.url === '/' + name) {
    transfers.push({ at: new Date().toISOString(), error: assetError });
    if (assetError) {
      res.writeHead(503);
      res.end('fixture unavailable');
      return;
    }
    res.writeHead(200, { 'Content-Type': 'application/octet-stream', 'Content-Length': payload.length });
    let offset = 0;
    const timer = setInterval(() => {
      const end = Math.min(offset + 65536, payload.length);
      res.write(payload.subarray(offset, end));
      offset = end;
      if (offset === payload.length) {
        clearInterval(timer);
        res.end();
      }
    }, 25);
    res.on('close', () => clearInterval(timer));
  } else {
    res.writeHead(404);
    res.end();
  }
});
await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
const address = server.address();
assert.ok(address && typeof address === 'object');
const endpoint = `http://127.0.0.1:${address.port}`;
await buildClient({
  configFile: false,
  logLevel: 'error',
  define: {
    'process.env.NODE_ENV': JSON.stringify('production'),
    __UPDATE_ACCEPTANCE_ENDPOINT__: JSON.stringify(endpoint),
  },
  build: {
    outDir: clientDirectory,
    lib: { entry: path.join(root, 'tooling/acceptance/update-client.ts'), formats: ['es'], fileName: 'client' },
    rolldownOptions: { output: { codeSplitting: false } },
  },
});
await writeFile(path.join(clientDirectory, 'index.html'), '<script type="module" src="./client.js"></script>');

const keys = path.join(out, 'test-keys');
await execute('go', ['run', './tooling/verifier', 'generate-rehearsal-keys', keys]);
const signing = { ...process.env, ...(await rehearsalSigning(keys)) };
function submit(action: UpdateAction) {
  const command = { id: ++nextId, action };
  if (waiting) {
    waiting.end(JSON.stringify(command));
    waiting = undefined;
  } else commands.push(command);
  return command.id;
}
async function run(action: UpdateAction) {
  const id = submit(action);
  const result = await until(async () => results.get(id), Boolean);
  if (result.error) throw new Error(result.error);
  return result.view;
}

async function command(
  args: string[],
  options: ExecFileOptionsWithStringEncoding | Omit<ExecFileOptionsWithStringEncoding, 'encoding'> = {},
) {
  return execute(args[0], args.slice(1), {
    env: environment,
    timeout: 180_000,
    maxBuffer: 16 * 1024 * 1024,
    ...options,
    encoding: 'utf8',
  });
}
async function cli<T>(...args: string[]): Promise<T> {
  const { stdout } = await command([path.join(target, 'Contents/Resources/bin/arc'), 'cli', ...args]);
  const value = JSON.parse(stdout);
  if (!value.ok) throw new Error(JSON.stringify(value.error));
  return value.result;
}
async function control<T>(op: string, args: Record<string, unknown>): Promise<T> {
  const endpoint = JSON.parse(await readFile(path.join(stateDir, 'app/native.json'), 'utf8'));
  const response = await fetch(`http://127.0.0.1:${endpoint.port}/api/cli/control`, {
    method: 'POST',
    headers: { authorization: `Bearer ${endpoint.token}`, 'content-type': 'application/json' },
    body: JSON.stringify({ op, args }),
  });
  const value = await response.json();
  if (value.isError) throw new Error(JSON.stringify(toolResult(value)));
  return toolResult<T>(value);
}
async function task() {
  const view = await control<{ status: string; finalResponse?: string }>('agent_read', { agent, taskId });
  const evidence = JSON.parse(await readFile(path.join(stateDir, 'agents/tasks', taskId + '.json'), 'utf8'));
  const host: TaskHost | undefined = evidence.taskHost;
  if (host) fixtureHost = host;
  return {
    status: view.status,
    finalResponse: view.finalResponse,
    taskHost: host && {
      hostProtocol: host.hostProtocol,
      hostPid: host.hostPid,
      hostStart: host.hostStart,
      agentPid: host.agentPid,
      ackedOffset: host.ackedOffset,
    },
  };
}
async function stopFixtureTask() {
  if (!fixtureHost) return;
  const owned = [];
  const processes: [number, (command: string) => boolean][] = [
    [fixtureHost.agentPid, (command: string) => command.endsWith(' ' + agentScript)],
    [
      fixtureHost.hostPid,
      (command: string) =>
        command.startsWith(path.join(stateDir, 'task-host') + path.sep) && command.endsWith(' task-host'),
    ],
  ];
  for (const [pid, matches] of processes) {
    if (!processAlive(pid)) continue;
    let executable;
    try {
      executable = (await execute('/bin/ps', ['-p', String(pid), '-o', 'command='])).stdout.trim();
    } catch (error) {
      if (!processAlive(pid)) continue;
      throw error;
    }
    if (!matches(executable)) throw new Error('A fixture task PID no longer belongs to the disposable process.');
    try {
      process.kill(pid, 'SIGTERM');
      owned.push(pid);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
    }
  }
  const deadline = Date.now() + 10000;
  while (owned.some(processAlive)) {
    if (Date.now() >= deadline) throw new Error('A disposable task process did not exit.');
    await sleep(100);
  }
}
async function until<T>(
  read: () => Promise<T>,
  accept: (value: T) => unknown,
  timeout = 90_000,
): Promise<NonNullable<T>> {
  const deadline = Date.now() + timeout;
  let last: unknown;
  while (Date.now() < deadline) {
    let value: T;
    if (report.runtimeErrors?.length) throw new Error(report.runtimeErrors.join('\n'));
    try {
      value = await read();
      last = value;
    } catch (error) {
      last = String(error);
      await sleep(150);
      continue;
    }
    if (value != null && accept(value)) return value;
    await sleep(150);
  }
  throw new Error('Acceptance timed out: ' + JSON.stringify(last));
}
async function launch() {
  observed = undefined;
  instance = undefined;
  const log = await open(path.join(out, 'desktop.log'), 'a');
  child = spawn(path.join(target, 'Contents/MacOS/agent-remote-control-desktop'), ['--state-dir', stateDir], {
    env: environment,
    stdio: ['ignore', log.fd, log.fd],
  });
  child.on('error', (error) => {
    report.launchError = String(error);
  });
  child.on('exit', () => void log.close());
  await until(
    () => cli<AppStatus>('app', 'status'),
    (status) => status.executable.startsWith(target),
  );
  await until(async () => observed, Boolean);
}
async function quit() {
  const owner = await readCore(stateDir);
  if (!owner) return;
  const desktop = await coreRequest<AppStatus>(owner, 'app');
  if (!desktop.executable.startsWith(target + '/Contents/'))
    throw new Error('The running Desktop is outside the fixture bundle.');
  instance = undefined;
  await stopCore(owner, undefined);
}
async function regression(name: string, run: () => Promise<void>) {
  const started = Date.now();
  console.log('START ' + name);
  await run();
  report.cases.push({ name, ok: true, seconds: (Date.now() - started) / 1000 });
  console.log('PASS ' + name);
}
async function build(version: string) {
  console.log('START isolated updater build ' + version);
  const output = path.join(out, version);
  const result = await command(
    [
      process.execPath,
      'tooling/desktop-build.ts',
      '--development',
      '--no-image',
      '--update-fixture',
      temporary,
      '--output',
      output,
    ],
    {
      cwd: root,
      env: {
        ...process.env,
        ARC_DEV_INSTANCE_ID: environment.ARC_DEV_INSTANCE_ID,
        ARC_BUILD_VERSION: version,
        ARC_MYGO_UPDATE_BASE: endpoint,
        ARC_MYGO_UPDATE_PUBLIC_KEY: signing.ARC_MYGO_UPDATE_PUBLIC_KEY,
      },
      timeout: 600_000,
    },
  );
  await writeFile(path.join(out, `build-${version}.log`), result.stdout + '\n' + result.stderr);
  return path.join(output, 'darwin-arm64', identity.productName + '.app');
}
try {
  const nextApp = await build('0.0.1');
  const archive = path.join(out, name);
  await command(['tar', '-czf', archive, '-C', path.dirname(nextApp), path.basename(nextApp)], {
    env: { ...environment, COPYFILE_DISABLE: '1' },
  });
  payload = await readFile(archive);
  Object.assign(manifest, {
    url: endpoint + '/' + name,
    size: payload.length,
    signature: verifier('sign-mygo', manifest.version, [archive], { env: signing }),
  });
  const hash = async (file: string) =>
    createHash('sha256')
      .update(await readFile(file))
      .digest('hex');
  expected = {
    desktop: await hash(path.join(nextApp, 'Contents/MacOS/agent-remote-control-desktop')),
    core: await hash(path.join(nextApp, 'Contents/Resources/bin/arc')),
  };
  const app = await build('0.0.0');
  await command(['/usr/bin/ditto', app, target]);
  await launch();
  await regression('automatic and manual checks share the official download', async () => {
    await until(
      async () => observed,
      (status) => {
        if (status?.error) throw new Error(status.error);
        return status?.phase === 'downloading';
      },
    );
    const states = await Promise.all([run('check'), run('check'), run('download')]);
    for (const status of states) {
      assert.equal(status.error, '');
      assert.equal(status.version, manifest.version);
      assert.equal(status.ready, true);
    }
  });
  await regression('failed checks discard the previous offer', async () => {
    checkError = true;
    const status = await run('check');
    assert.ok(status.error);
    assert.equal(status.version, undefined);
    assert.equal(status.ready, false);
    checkError = false;
  });
  await quit();
  await launch();
  await regression('recreated renderer has no stale offer or download handle', async () => {
    assert.ok(observed);
    assert.equal(observed.version, undefined);
    assert.equal(observed.ready, false);
    assert.equal(observed.error, '');
  });
  await regression('official download errors remain retryable on the same Update resource', async () => {
    assetError = true;
    const failed = await run('check');
    assert.ok(failed.error);
    assert.equal(failed.version, manifest.version);
    assert.equal(failed.ready, false);
    assetError = false;
    const ready = await run('download');
    assert.equal(ready.error, '');
    assert.equal(ready.ready, true);
    assert.equal(ready.downloaded, payload.length);
  });
  await regression('downloaded update installs and restarts directly with the feed offline', async () => {
    const created = await control<{ taskId: string }>('agent_create', {
      agent,
      cwd: temporary,
      prompt: 'Hold the fixture tool across update.',
      approval: 'approved',
      purpose: 'self-test',
      notify: null,
      requestId: crypto.randomUUID(),
      waitMs: 1,
    });
    taskId = created.taskId;
    assert.match(taskId, /^[a-f0-9-]{36}$/);
    const active = await until(task, (value) => value.status === 'running' && value.taskHost?.hostPid);
    assert.ok(active.taskHost);
    const activeHost = active.taskHost;
    assert.equal(activeHost.hostProtocol, 1);
    assert.ok(processAlive(activeHost.hostPid) && processAlive(activeHost.agentPid));
    await until(
      () =>
        control<{ events?: { method: string; params?: { params?: { update?: { toolCallId?: string } } } }[] }>(
          'agent_events',
          { agent, taskId },
        ),
      (value) =>
        value.events?.some(
          (row) => row.method === 'session/update' && row.params?.params?.update?.toolCallId === 'held-tool',
        ),
    );
    const before = await cli<AppStatus>('app', 'status'),
      oldCore = await cli<CoreHealth>('call', 'health');
    const endpoint = JSON.parse(await readFile(path.join(stateDir, 'app/native.json'), 'utf8'));
    const lease = await fetch(`http://127.0.0.1:${endpoint.port}/api/runtime/lease`, {
      method: 'POST',
      headers: { authorization: `Bearer ${endpoint.token}`, 'content-type': 'application/json' },
      body: JSON.stringify({ id: crypto.randomUUID(), kind: 'cli', pid: process.pid }),
    });
    assert.equal(lease.ok, true);
    assetError = true;
    checkError = true;
    const started = Date.now();
    instance = undefined;
    submit('install');
    const running = await until(
      () => cli<AppStatus>('app', 'status'),
      (app) => app.version === manifest.version && app.build === expected.desktop,
      30_000,
    );
    const core = await until(
      () => cli<CoreHealth>('call', 'health'),
      (health) => health.build === expected.core && health.state === 'ready',
      15_000,
    );
    assert.notEqual(running.pid, before.pid);
    assert.notEqual(core.pid, oldCore.pid);
    assert.equal(running.executable, path.join(target, 'Contents/MacOS/agent-remote-control-desktop'));
    const restored = await until(
      task,
      (value) => value.status === 'running' && value.taskHost?.hostPid === activeHost.hostPid,
    );
    assert.ok(restored.taskHost);
    assert.equal(restored.taskHost.hostStart, activeHost.hostStart);
    assert.equal(restored.taskHost.agentPid, activeHost.agentPid);
    assert.ok(processAlive(restored.taskHost.hostPid) && processAlive(restored.taskHost.agentPid));
    await writeFile(releaseTask, 'finish');
    const finished = await until(task, (value) => value.status === 'completed');
    assert.equal(finished.finalResponse, 'UPDATE_TASK_COMPLETED');
    assert.ok(finished.taskHost);
    assert.ok(finished.taskHost.ackedOffset > activeHost.ackedOffset);
    report.install = { desktop: running, core, elapsedMs: Date.now() - started };
    report.task = {
      taskId,
      hostPid: restored.taskHost.hostPid,
      hostStart: restored.taskHost.hostStart,
      agentPid: restored.taskHost.agentPid,
      status: finished.status,
      finalResponse: finished.finalResponse,
    };
  });
  report.ok = true;
} catch (error) {
  report.ok = false;
  report.error = String(error);
  throw error;
} finally {
  report.transfers = transfers;
  if (taskId) {
    try {
      await writeFile(releaseTask, 'finish');
      await until(task, (value) => ['completed', 'failed', 'cancelled'].includes(value.status), 5000);
    } catch {}
  }
  if (child) {
    try {
      await quit();
    } catch {}
    if (child.exitCode === null && child.signalCode === null) {
      const runningChild = child;
      const stopped = new Promise((resolve) => runningChild.once('exit', resolve));
      child.kill('SIGTERM');
      await stopped;
    }
  }
  try {
    await stopFixtureTask();
    await stopDevelopmentFrontDoor(stateDir);
  } catch (error) {
    report.ok = false;
    report.cleanupError = String(error);
    process.exitCode = 1;
  }
  server.closeAllConnections();
  await new Promise<void>((resolve) => server.close(() => resolve()));
  await writeFile(path.join(out, 'report.json'), JSON.stringify(report, null, 2) + '\n');
  console.log(JSON.stringify({ ok: report.ok, directory: out, cases: report.cases, error: report.error }));
}
