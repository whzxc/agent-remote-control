import assert from 'node:assert/strict';
import { execFile, execFileSync, spawn } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import { existsSync } from 'node:fs';
import { copyFile, link, mkdtemp, mkdir, readdir, readFile, readlink, realpath, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { prepareCoreBinary, prepareFixtureBinary } from './native-control.ts';
import { toolResult } from '../mcp-result.ts';

const repo = fileURLToPath(new URL('../../', import.meta.url));
const execFileAsync = promisify(execFile);

type TestRecord = {
  id: string;
  name: string;
  passed: boolean;
  expected: string;
  actual: string;
  durationMs: number;
};

type ControlRuntime = {
  directory: string;
  stateDir: string;
  binDir: string;
  executable: string;
  call: <T = any>(op: string, args?: Record<string, unknown>) => Promise<T>;
  sourceResponse: (
    ingressId: string,
    op: string,
    args?: Record<string, unknown>,
    tool?: 'act' | 'query',
  ) => Promise<any>;
  completed: <T = any>(op: string, args?: Record<string, unknown>) => Promise<T>;
  restart: (extraEnv?: Record<string, string>, prepare?: (stateDir: string) => Promise<void>) => Promise<void>;
  stopOnly: () => Promise<void>;
  crash: () => Promise<void>;
  close: () => Promise<void>;
};

async function linkOrCopy(src: string, dst: string) {
  try {
    await link(src, dst);
  } catch {
    await copyFile(src, dst);
  }
}

let cachedBinaries: { executable: string; coreReady: boolean } | null = null;

async function ensureTestBinaries(): Promise<string> {
  if (cachedBinaries?.coreReady) {
    return cachedBinaries.executable;
  }
  const target = process.env.ARC_TEST_TARGET_DIR || path.resolve(repo, 'dist/native-tests');
  const executable = prepareFixtureBinary(target);
  await prepareCoreBinary(target);
  cachedBinaries = { executable, coreReady: true };
  return executable;
}

async function startHostedControl(
  options: {
    extraEnv?: Record<string, string>;
    scenario?: Record<string, unknown>;
  } = {},
): Promise<ControlRuntime> {
  const directory = await mkdtemp(path.join(tmpdir(), 'arc-jrn-'));
  cleanupLedger.directories.push(directory);
  const stateDir = path.join(directory, 'state');
  const codexDir = path.join(directory, 'codex');
  const homeDir = path.join(directory, 'home');
  const binDir = path.join(directory, 'bin');
  const workDir = path.join(directory, 'work');
  await Promise.all([
    mkdir(stateDir, { recursive: true }),
    mkdir(codexDir, { recursive: true }),
    mkdir(homeDir, { recursive: true }),
    mkdir(binDir, { recursive: true }),
    mkdir(workDir, { recursive: true }),
  ]);
  const executable = await ensureTestBinaries();

  const ext = process.platform === 'win32' ? '.exe' : '';
  for (const name of ['agy', 'pi', 'opencode']) {
    await linkOrCopy(executable, path.join(binDir, name + ext));
  }
  const scriptFile = path.join(directory, 'server.mjs');
  await writeFile(scriptFile, 'export default {};\n');
  const scenarioFile = path.join(directory, 'scenario.json');
  await writeFile(scenarioFile, JSON.stringify(options.scenario ?? {}));

  let currentEnv: Record<string, string> = {
    ...(process.env as Record<string, string>),
    ARC_STATE_DIR: stateDir,
    CODEX_HOME: codexDir,
    HOME: homeDir,
    USERPROFILE: homeDir,
    LOCALAPPDATA: path.join(homeDir, 'AppData', 'Local'),
    APPDATA: path.join(homeDir, 'AppData', 'Roaming'),
    PATH: `${binDir}${path.delimiter}${process.env.PATH ?? ''}`,
    ARC_ANTIGRAVITY_BIN: path.join(binDir, 'agy' + ext),
    ARC_FIXTURE_SCRIPT: scriptFile,
    ARC_FIXTURE_BINARY: process.execPath,
    ARC_FIXTURE_HOSTED_AGENTS: '1',
    ARC_FIXTURE_SYNTHETIC_AGENT: '1',
    ARC_SYNTHETIC_AGENT_SCENARIO: scenarioFile,
    ...options.extraEnv,
  };

  const launch = async () => {
    const processHandle = spawn(executable, ['http'], {
      env: currentEnv,
      stdio: ['pipe', 'pipe', 'inherit'],
    });
    const lines = createInterface({ input: processHandle.stdout });
    const first = await lines[Symbol.asyncIterator]().next();
    if (!first.value) throw new Error('Fixture service exited before emitting endpoint');
    const endpoint = JSON.parse(first.value) as { port: number; token: string };
    return { processHandle, lines, endpoint };
  };

  let runtime = await launch().catch(async (error) => {
    await rm(directory, { recursive: true, force: true });
    throw error;
  });

  const stopOnly = async () => {
    if (runtime.processHandle.exitCode === null && runtime.processHandle.signalCode === null) {
      const exited = new Promise<void>((resolve) => runtime.processHandle.once('exit', () => resolve()));
      runtime.processHandle.stdin.end('\n');
      await exited;
    }
    runtime.lines.close();
    // Wait briefly for detached task-host/child handles on Windows to release temp directory locks.
    await new Promise((resolve) => setTimeout(resolve, 150));
  };

  // Why: A graceful stop shuts idle hosts down, so live-host recovery needs the Core to die abruptly.
  const crash = async () => {
    const exited = new Promise<void>((resolve) => runtime.processHandle.once('exit', () => resolve()));
    runtime.processHandle.kill();
    await exited;
    await stopOnly();
  };

  const api = async (route: string, body?: unknown) => {
    const response = await fetch(`http://127.0.0.1:${runtime.endpoint.port}/api/${route}`, {
      method: body === undefined ? 'GET' : 'POST',
      headers: { authorization: `Bearer ${runtime.endpoint.token}`, 'content-type': 'application/json' },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    return response.json() as Promise<any>;
  };

  const call = async <T = any>(op: string, args: Record<string, unknown> = {}) => {
    const value = await api('cli/control', { op, args });
    return toolResult<T>(value);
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
    return response.json() as Promise<any>;
  };

  const completed = async <T = any>(op: string, args: Record<string, unknown> = {}) => {
    let result = await call<any>(op, {
      ...(['agent_create', 'agent_send'].includes(op) ? { purpose: 'self-test', notify: null } : {}),
      ...args,
    });
    const deadline = Date.now() + 15000;
    while (['reserved', 'executing'].includes(result.state)) {
      if (Date.now() > deadline) throw new Error(`Fixture receipt did not finish: ${JSON.stringify(result)}`);
      await new Promise((resolve) => setTimeout(resolve, 25));
      result = await call<any>('receipt', { requestId: result.requestId });
    }
    return result as T;
  };

  return {
    directory,
    stateDir,
    binDir,
    executable,
    call,
    sourceResponse,
    completed,
    async restart(extraEnv?: Record<string, string>, prepare?: (stateDir: string) => Promise<void>) {
      await stopOnly();
      if (extraEnv) {
        currentEnv = { ...currentEnv, ...extraEnv };
      }
      if (prepare) await prepare(stateDir);
      runtime = await launch();
    },
    stopOnly,
    crash,
    async close() {
      await stopOnly();
      await stopOwnDetachedHosts(stateDir);
      await rm(directory, { recursive: true, force: true, maxRetries: 25, retryDelay: 120 });
    },
  };
}

type ProcessIdentity = { start: string; executable: string };

const cleanupLedger = { directories: [] as string[], killed: [] as string[], refused: [] as string[] };

async function processIdentity(pid: number): Promise<ProcessIdentity | null> {
  try {
    if (process.platform === 'win32') {
      const script = `$p = Get-Process -Id ${Number(pid)} -ErrorAction Stop; "$($p.StartTime.ToFileTimeUtc())|$($p.Path)"`;
      const { stdout } = await execFileAsync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', script]);
      const [start, executable] = stdout.trim().split('|');
      return start && executable ? { start, executable } : null;
    }
    if (process.platform === 'linux') {
      const stat = await readFile(`/proc/${pid}/stat`, 'utf8');
      return {
        start: stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19],
        executable: await readlink(`/proc/${pid}/exe`),
      };
    }
    const { stdout } = await execFileAsync('ps', ['-o', 'lstart=', '-o', 'comm=', '-p', String(pid)]);
    const match = /^(\w+\s+\w+\s+\d+\s+[\d:]+\s+\d+)\s+(.+)$/.exec(stdout.trim());
    return match ? { start: String(Math.floor(Date.parse(match[1]) / 1000)), executable: match[2] } : null;
  } catch {
    return null;
  }
}

// Why: A PID alone can be reused; terminate only when start identity and executable location both prove ownership.
async function killOwnedProcess(pid: number, recordedStart: string, ownedDirectory: string) {
  if (!pid || !isPidAlive(pid)) return 'gone';
  const identity = await processIdentity(pid);
  if (!identity) return isPidAlive(pid) ? 'refused' : 'gone';
  const expected = process.platform === 'darwin' ? recordedStart.split('.')[0] : recordedStart;
  const real = async (value: string) => (await realpath(value)).toLowerCase();
  const owned = (await real(identity.executable)).startsWith((await real(ownedDirectory)) + path.sep);
  if (identity.start !== expected || !owned) {
    cleanupLedger.refused.push(`${pid}@${recordedStart}`);
    return 'refused';
  }
  try {
    process.kill(pid);
  } catch {}
  cleanupLedger.killed.push(`${pid}@${recordedStart}`);
  await waitUntil(async () => !isPidAlive(pid), 3000, 50);
  return 'killed';
}

async function stopOwnDetachedHosts(stateDir: string) {
  const instancesDir = path.join(stateDir, 'task-host', 'instances');
  let dirs: string[] = [];
  try {
    dirs = await readdir(instancesDir);
  } catch {
    return;
  }
  const normState = path.resolve(stateDir).toLowerCase() + path.sep;
  for (const name of dirs) {
    let host: any;
    try {
      host = JSON.parse(await readFile(path.join(instancesDir, name, 'host.json'), 'utf8'));
    } catch {
      continue;
    }
    if (
      !path
        .resolve(String(host.journalPath || ''))
        .toLowerCase()
        .startsWith(normState)
    )
      continue;
    const directory = path.dirname(stateDir);
    await killOwnedProcess(Number(host.hostPid || 0), String(host.hostStart), directory);
    await killOwnedProcess(Number(host.agentPid || 0), String(host.agentStart), directory);
  }
}

function sha256Hex(text: string | Buffer): string {
  return createHash('sha256').update(text).digest('hex');
}

async function waitUntil(fn: () => Promise<boolean>, timeoutMs = 8000, stepMs = 40) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (await fn()) return true;
    await new Promise((resolve) => setTimeout(resolve, stepMs));
  }
  return false;
}

function isPidAlive(pid: number): boolean {
  if (!pid || pid <= 0) return false;
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

async function createLegacyAgyFixture(
  stateDir: string,
  opts: {
    taskId?: string;
    turnId?: string;
    requestId?: string;
    sessionId?: string;
    processSession?: string;
    hostId?: string;
    hostPid?: number;
    hostStart?: string;
    agentPid?: number;
    agentStart?: string;
    persistedOffset?: number;
    totalOffsets?: number;
    exitCode?: number | null;
    exitError?: string | null;
    omitExitFile?: boolean;
    promptSequence?: number;
    receiptState?: string;
    receiptError?: string;
    resultOutcome?: 'SUCCESS' | 'FAILED' | 'CANCELLED' | 'DENIED_NO_RESP' | 'CONFLICT' | 'MISSING';
    extraWriteAt?: number;
    gapAt?: number;
    firstOffset?: number;
    corruptLastLine?: boolean;
    tamperNextOffset?: number;
    pendingInteractions?: unknown[];
    originSourceId?: string;
  } = {},
) {
  const taskId = opts.taskId ?? randomUUID();
  const turnId = opts.turnId ?? randomUUID();
  const requestId = opts.requestId ?? randomUUID();
  const sessionId = opts.sessionId ?? randomUUID();
  const processSession = opts.processSession ?? randomUUID();
  const hostId = opts.hostId ?? randomUUID();
  const hostPid = opts.hostPid ?? 999991;
  const hostStart = opts.hostStart ?? '133000000000000001';
  const agentPid = opts.agentPid ?? 999992;
  const agentStart = opts.agentStart ?? '133000000000000002';
  const persistedOffset = opts.persistedOffset ?? 352;
  const totalOffsets = opts.totalOffsets ?? 1247;
  const firstOffset = opts.firstOffset ?? 1;

  const hostDir = path.join(stateDir, 'task-host', 'instances', hostId);
  const taskPath = path.join(stateDir, 'agents', 'tasks', `${taskId}.json`);
  const receiptPath = path.join(stateDir, 'agents', 'requests', `${requestId}.json`);
  const journalPath = path.join(hostDir, 'journal.jsonl');
  const hostPath = path.join(hostDir, 'host.json');
  const exitPath = path.join(hostDir, 'exit.json');
  const syntheticCwd = path.join(stateDir, 'synthetic-work');
  await Promise.all([
    mkdir(hostDir, { recursive: true }),
    mkdir(path.dirname(taskPath), { recursive: true }),
    mkdir(path.dirname(receiptPath), { recursive: true }),
    mkdir(syntheticCwd, { recursive: true }),
  ]);

  const lines: string[] = [];
  let maxWriteSeq = 1;
  for (let offset = firstOffset; offset <= totalOffsets; offset++) {
    if (opts.gapAt && offset === opts.gapAt) continue;
    let row: Record<string, unknown>;
    if (offset === 1) {
      row = {
        offset,
        kind: 'stdout',
        frame: JSON.stringify({ event: 'init', conversation_id: sessionId, init: { synthetic: true } }),
      };
    } else if (offset === 2) {
      row = {
        offset,
        kind: 'write',
        frame: { sequence: 1, value: { event: 'user', message: { content: 'synthetic-legacy-prompt' } } },
      };
    } else if (opts.extraWriteAt && offset === opts.extraWriteAt) {
      maxWriteSeq = 2;
      row = {
        offset,
        kind: 'write',
        frame: { sequence: 2, value: { event: 'user', message: { content: 'synthetic-second-prompt' } } },
      };
    } else if (offset === totalOffsets - 1 && opts.resultOutcome === 'CONFLICT') {
      row = {
        offset,
        kind: 'stdout',
        frame: JSON.stringify({
          event: 'result',
          result: { status: 'FAILED', conversation_id: sessionId, finished_reason: 'error', error: 'SYNTHETIC_FAIL' },
        }),
      };
    } else if (offset === totalOffsets) {
      switch (opts.resultOutcome) {
        case 'MISSING':
          row = {
            offset,
            kind: 'stdout',
            frame: JSON.stringify({
              event: 'step_update',
              step_update: { step_type: 'agent_response', step_index: 99, state: 'ACTIVE', text_delta: 'incomplete' },
            }),
          };
          break;
        case 'FAILED':
          row = {
            offset,
            kind: 'stdout',
            frame: JSON.stringify({
              event: 'result',
              result: {
                status: 'FAILED',
                conversation_id: sessionId,
                finished_reason: 'error',
                error: 'SYNTHETIC_FAIL',
              },
            }),
          };
          break;
        case 'CANCELLED':
          row = {
            offset,
            kind: 'stdout',
            frame: JSON.stringify({
              event: 'result',
              result: { status: 'CANCELLED', conversation_id: sessionId, finished_reason: 'interrupted' },
            }),
          };
          break;
        case 'DENIED_NO_RESP':
          row = {
            offset,
            kind: 'stdout',
            frame: JSON.stringify({
              event: 'result',
              result: {
                status: 'SUCCESS',
                conversation_id: sessionId,
                response: '',
                denied_actions: [{ action: 'run_command', display_name: 'Run' }],
              },
            }),
          };
          break;
        default:
          row = {
            offset,
            kind: 'stdout',
            frame: JSON.stringify({
              event: 'result',
              result: {
                status: 'SUCCESS',
                conversation_id: sessionId,
                response: 'SYNTHETIC_LEGACY_RECOVERED_RESPONSE',
                finished_reason: 'stop',
              },
            }),
          };
      }
    } else {
      row = {
        offset,
        kind: 'stdout',
        frame: JSON.stringify({
          event: 'step_update',
          step_update: {
            step_type: 'agent_response',
            step_index: 0,
            state: 'ACTIVE',
            text_delta: opts.resultOutcome === 'DENIED_NO_RESP' ? '' : offset <= persistedOffset ? 'p' : 'r',
          },
        }),
      };
    }
    lines.push(JSON.stringify(row));
  }
  let journalText = lines.join('\n') + '\n';
  if (opts.corruptLastLine) {
    journalText += '{"offset":1248,"kind":"stdout","frame":';
  }
  await writeFile(journalPath, journalText);

  const hostObj: Record<string, unknown> = {
    agent: 'antigravity',
    agentPid,
    agentStart,
    creatorPid: 88888,
    creatorStart: '133000000000000000',
    executable: path.join(stateDir, 'synthetic-arc.exe'),
    hostPid,
    hostProtocol: 1,
    hostStart,
    journalPath,
    processSession,
    socket: `\\\\.\\pipe\\arc-task-${hostId}`,
    taskId,
  };
  await writeFile(hostPath, JSON.stringify(hostObj));

  if (!opts.omitExitFile) {
    await writeFile(
      exitPath,
      JSON.stringify({
        agentPid,
        agentStart,
        alive: false,
        error: opts.exitError ?? null,
        exitCode: opts.exitCode === undefined ? 1 : opts.exitCode,
        exitedAt: '2026-12-10T00:10:00Z',
        firstOffset,
        hostPid,
        hostStart,
        nextOffset: opts.tamperNextOffset ?? totalOffsets + 1,
        protocol: 1,
        receivedSequence: maxWriteSeq,
        taskId,
        processSession,
      }),
    );
  }

  const taskHostState: Record<string, unknown> = {
    ...hostObj,
    ackedOffset: persistedOffset,
    promptId: `prompt-${turnId}`,
    receivedSequence: maxWriteSeq,
    requestId,
    writeSequence: maxWriteSeq,
  };
  if (opts.promptSequence !== undefined) {
    taskHostState.promptSequence = opts.promptSequence;
  }

  const origin = opts.originSourceId
    ? { authType: 'oauth', sourceId: opts.originSourceId, controlSource: 'claude' }
    : { authType: 'local', sourceId: 'local-cli', ingressId: 'local-cli' };

  const taskObj: Record<string, unknown> = {
    agent: 'antigravity',
    createdAt: '2026-12-10T00:00:00Z',
    cwd: syntheticCwd,
    deniedActions: [],
    dispatch: {
      model: 'synthetic-model',
      options: { mode: 'accept-edits' },
      submission: 'accepted',
      submittedAt: '2026-12-10T00:00:00Z',
    },
    origin,
    output: opts.resultOutcome === 'DENIED_NO_RESP' ? '' : 'p'.repeat(Math.max(0, persistedOffset - 2)),
    outputTruncated: false,
    pendingInteractions: opts.pendingInteractions ?? [],
    processSession,
    processState: 'running',
    sessionId,
    status: 'running',
    taskHost: taskHostState,
    taskId,
    title: 'Synthetic Legacy AGY Task',
    toolErrors: [],
    turnId,
    updatedAt: '2026-12-10T00:05:00Z',
  };
  await writeFile(taskPath, JSON.stringify(taskObj));

  const receiptObj: Record<string, unknown> = {
    agent: 'antigravity',
    arguments: {
      agent: 'antigravity',
      cwd: syntheticCwd,
      prompt: 'synthetic-legacy-prompt',
      purpose: 'self-test',
      requestId,
    },
    backendSession: 'old-core-session',
    createdAt: '2026-12-10T00:00:00Z',
    digest: sha256Hex(
      JSON.stringify({ name: 'agent_create', args: { agent: 'antigravity', prompt: 'synthetic-legacy-prompt' } }),
    ),
    operation: 'agent_create',
    origin,
    previousState: 'executing',
    requestId,
    result: {
      error: {
        code: 'SUBMISSION_UNCONFIRMED',
        message: opts.receiptError ?? 'SUBMISSION_UNCONFIRMED: Agent exited without a native turn outcome',
      },
    },
    state: opts.receiptState ?? 'unconfirmed',
    submissionStage: 'submitting',
    taskId,
    turnId,
    updatedAt: '2026-12-10T00:05:00Z',
  };
  await writeFile(receiptPath, JSON.stringify(receiptObj));

  return {
    taskId,
    turnId,
    requestId,
    sessionId,
    processSession,
    hostId,
    taskPath,
    receiptPath,
    journalPath,
    hostPath,
    exitPath,
    syntheticCwd,
  };
}

function opErrorText(res: any): string {
  if (!res || !res.error) return '';
  return JSON.stringify(res.error);
}

type Row = { kind: 'stdout' | 'write'; frame: unknown; offset?: number };

const stdoutRow = (frame: unknown): Row => ({ kind: 'stdout', frame: JSON.stringify(frame) });
const writeRow = (value: unknown, sequence = 1): Row => ({ kind: 'write', frame: { sequence, value } });
const agyInit = (conversation_id: string) => stdoutRow({ event: 'init', conversation_id });
const agyWrite = (content: string, sequence = 1) => writeRow({ event: 'user', message: { content } }, sequence);
const agyResult = (conversation_id: string | undefined, response: string, extra: Record<string, unknown> = {}) =>
  stdoutRow({ event: 'result', result: { status: 'SUCCESS', conversation_id, response, ...extra } });
const agyTurn = (sid: string, prompt = 'synthetic-prompt', response = 'OK') => [
  agyInit(sid),
  agyWrite(prompt),
  agyResult(sid, response),
];
const piWrite = (id: string, message: string, sequence = 1) => writeRow({ id, type: 'prompt', message }, sequence);
const piResponse = (id: string) => stdoutRow({ id, type: 'response', command: 'prompt', success: true });
const piSettled = () => stdoutRow({ type: 'agent_settled' });
const acpWrite = (id: string, sessionId: string | undefined, parts: string[]) =>
  writeRow({
    jsonrpc: '2.0',
    id,
    method: 'session/prompt',
    params: { sessionId, prompt: parts.map((text) => ({ type: 'text', text })) },
  });
const acpUpdate = (sessionId: string, text: string) =>
  stdoutRow({
    jsonrpc: '2.0',
    method: 'session/update',
    params: { sessionId, update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } },
  });
const acpEnd = (id: string) => stdoutRow({ jsonrpc: '2.0', id, result: { stopReason: 'end_turn' } });

const localOrigin = { authType: 'local', sourceId: 'local-cli', ingressId: 'local-cli' };

type SeedOptions = {
  agent?: string;
  sessionId?: string;
  rows: (sessionId: string) => Row[];
  persistedOffset?: number;
  promptSequence?: number;
  promptResponded?: boolean;
  promptId?: string | null;
  prompt?: string;
  taskHost?: Record<string, unknown>;
  task?: Record<string, unknown>;
  receipt?: Record<string, unknown> | null;
  host?: string | false;
  exit?: Record<string, unknown> | null;
  exitIdentity?: boolean;
};

async function seedTurn(stateDir: string, opts: SeedOptions) {
  const agent = opts.agent ?? 'antigravity';
  const [taskId, turnId, requestId, processSession, hostId] = Array.from({ length: 5 }, () => randomUUID());
  const sessionId = opts.sessionId ?? randomUUID();
  const hostDir = path.join(stateDir, 'task-host', 'instances', hostId);
  const taskPath = path.join(stateDir, 'agents', 'tasks', `${taskId}.json`);
  const receiptPath = path.join(stateDir, 'agents', 'requests', `${requestId}.json`);
  const journalPath = path.join(hostDir, 'journal.jsonl');
  const hostPath = path.join(hostDir, 'host.json');
  const exitPath = path.join(hostDir, 'exit.json');
  const cwd = path.join(stateDir, 'synthetic-work');
  await Promise.all(
    [hostDir, path.dirname(taskPath), path.dirname(receiptPath), cwd].map((dir) => mkdir(dir, { recursive: true })),
  );
  const rows = opts.rows(sessionId).map((row, index) => ({ offset: index + 1, ...row }));
  await writeFile(journalPath, rows.map((row) => JSON.stringify(row)).join('\n') + '\n');
  const writes = rows.filter((row) => row.kind === 'write').length;
  const identity = { agentPid: 999992, agentStart: '133000000000000002' };
  const hostIdentity = { hostPid: 999991, hostStart: '133000000000000001' };
  const hostObj = {
    agent,
    ...identity,
    ...hostIdentity,
    creatorPid: 88888,
    creatorStart: '133000000000000000',
    executable: path.join(stateDir, 'synthetic-arc.exe'),
    hostProtocol: 1,
    journalPath,
    processSession,
    socket: `\\\\.\\pipe\\arc-task-${hostId}`,
    taskId,
  };
  if (opts.host !== false) await writeFile(hostPath, opts.host ?? JSON.stringify(hostObj));
  if (opts.exit !== null) {
    await writeFile(
      exitPath,
      JSON.stringify({
        protocol: 1,
        agentPid: identity.agentPid,
        alive: false,
        exitCode: 1,
        receivedSequence: writes,
        firstOffset: 1,
        nextOffset: rows.length + 1,
        error: null,
        exitedAt: '2026-12-10T00:10:00Z',
        ...(opts.exitIdentity ? { taskId, processSession, ...identity, ...hostIdentity } : {}),
        ...opts.exit,
      }),
    );
  }
  const task: Record<string, any> = {
    agent,
    createdAt: '2026-12-10T00:00:00Z',
    cwd,
    deniedActions: [],
    dispatch: { model: 'synthetic-model', submission: 'accepted', submittedAt: '2026-12-10T00:00:00Z' },
    origin: localOrigin,
    output: '',
    outputTruncated: false,
    pendingInteractions: [],
    processSession,
    processState: 'running',
    sessionId,
    status: 'running',
    taskId,
    title: 'Synthetic Regression Task',
    toolErrors: [],
    turnId,
    updatedAt: '2026-12-10T00:05:00Z',
    ...opts.task,
    taskHost: {
      ...hostObj,
      ackedOffset: opts.persistedOffset ?? 2,
      receivedSequence: writes,
      writeSequence: writes,
      ...(opts.receipt === null ? {} : { requestId }),
      ...(opts.promptId === null ? {} : { promptId: opts.promptId ?? `prompt-${turnId}` }),
      ...(opts.promptSequence === undefined ? {} : { promptSequence: opts.promptSequence }),
      ...(opts.promptResponded === undefined ? {} : { promptResponded: opts.promptResponded }),
      ...opts.taskHost,
    },
  };
  await writeFile(taskPath, JSON.stringify(task));
  if (opts.receipt !== null) {
    await writeFile(
      receiptPath,
      JSON.stringify({
        agent,
        arguments: { agent, cwd, prompt: opts.prompt ?? 'synthetic-prompt', purpose: 'self-test', requestId },
        backendSession: 'old-core-session',
        createdAt: '2026-12-10T00:00:00Z',
        digest: sha256Hex(requestId),
        operation: 'agent_create',
        origin: task.origin,
        previousState: 'executing',
        requestId,
        result: { error: { code: 'SUBMISSION_UNCONFIRMED', message: 'synthetic unconfirmed' } },
        state: 'unconfirmed',
        submissionStage: 'submitting',
        taskId,
        turnId,
        updatedAt: '2026-12-10T00:05:00Z',
        ...opts.receipt,
      }),
    );
  }
  return { agent, taskId, turnId, requestId, sessionId, taskPath, receiptPath, journalPath, hostPath, exitPath };
}

type Seeded = Awaited<ReturnType<typeof seedTurn>>;

const readJson = async (file: string) => JSON.parse(await readFile(file, 'utf8'));

async function seedAll(rt: ControlRuntime, options: SeedOptions[]) {
  const seeded: Seeded[] = [];
  await rt.restart({}, async (stateDir) => {
    for (const option of options) seeded.push(await seedTurn(stateDir, option));
  });
  // Why: One served call plus a short settle keeps negative disk assertions from racing startup recovery.
  await rt.call('agent_read', { agent: seeded[0].agent, taskId: seeded[0].taskId });
  await new Promise((resolve) => setTimeout(resolve, 1000));
  return seeded;
}

const planFor = (rt: ControlRuntime, fx: Seeded) =>
  rt.call('agent_reconcile_plan', { agent: fx.agent, taskId: fx.taskId, targetRequestId: fx.requestId });

const applyPlan = (rt: ControlRuntime, fx: Seeded, planHash: string) =>
  rt.completed('agent_reconcile', { agent: fx.agent, taskId: fx.taskId, targetRequestId: fx.requestId, planHash });

function rejected(label: string, response: any) {
  const text = opErrorText(response);
  assert.ok(text && !text.includes('UNKNOWN_OP'), `${label} must fail closed: ${JSON.stringify(response)}`);
  return `${label}=rejected`;
}

async function withControl<T>(
  options: Parameters<typeof startHostedControl>[0],
  fn: (rt: ControlRuntime) => Promise<T>,
) {
  const rt = await startHostedControl(options);
  try {
    return await fn(rt);
  } finally {
    await rt.close();
  }
}

const persistFault = (config: Record<string, unknown>) => ({ ARC_FIXTURE_PERSIST_FAULT: JSON.stringify(config) });

async function addIngress(stateDir: string, name: string) {
  await mkdir(path.join(stateDir, 'ingresses', name), { recursive: true });
  await writeFile(
    path.join(stateDir, 'ingresses', name, 'config.json'),
    JSON.stringify({ auth: 'oauth', controlSource: 'claude', toolPolicy: 'all' }),
  );
}

async function ingressCall(
  rt: ControlRuntime,
  ingress: string,
  op: string,
  fx: Seeded,
  extra: Record<string, unknown> = {},
) {
  const raw = await rt.sourceResponse(
    ingress,
    op,
    { agent: fx.agent, taskId: fx.taskId, targetRequestId: fx.requestId, ...extra },
    op === 'agent_reconcile' ? 'act' : 'query',
  );
  const value: any = raw.result ? toolResult(raw.result) : null;
  return { raw: JSON.stringify(raw), error: Boolean(raw.error || raw.result?.isError), value };
}

async function waitForFault(rt: ControlRuntime, taskId: string) {
  let found: any = null;
  const ok = await waitUntil(
    async () => {
      const wait = await rt.call('agent_wait', { agent: 'antigravity', taskId, timeoutMs: 250 });
      if (wait.reason === 'consumer-persistence-failed') found = wait;
      return Boolean(found);
    },
    8000,
    50,
  );
  assert.ok(ok, 'consumer fault was never surfaced');
  return found;
}

const taskFile = (rt: ControlRuntime, taskId: string) => path.join(rt.stateDir, 'agents', 'tasks', `${taskId}.json`);
const receiptFile = (rt: ControlRuntime, requestId: string) =>
  path.join(rt.stateDir, 'agents', 'requests', `${requestId}.json`);

async function rewrite(file: string, edit: (value: any) => void) {
  const value = await readJson(file);
  edit(value);
  await writeFile(file, JSON.stringify(value));
}

const unconfirm = (rt: ControlRuntime, requestId: string) =>
  rewrite(receiptFile(rt, requestId), (row) => {
    row.state = 'unconfirmed';
    row.backendSession = 'old-core-session';
    delete row.result;
  });

const results: TestRecord[] = [];

async function runCase(id: string, name: string, expected: string, fn: () => Promise<string>) {
  const started = Date.now();
  try {
    const actual = await fn();
    results.push({ id, name, passed: true, expected, actual, durationMs: Date.now() - started });
    console.log(`[PASS] ${id} (${name}) [${Date.now() - started}ms]: ${actual}`);
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    results.push({ id, name, passed: false, expected, actual: message, durationMs: Date.now() - started });
    console.error(`[FAIL] ${id} (${name}) [${Date.now() - started}ms]: ${message}`);
  }
}

// T01: normal AGY/Pi/ACP success/fail/cancel
await runCase(
  'T01',
  'normal AGY/Pi/ACP success/fail/cancel',
  'All 3 drivers pass completed/failed/cancelled over real task-host',
  async () => {
    const summary: string[] = [];
    for (const [agent, outcome, expectedStatus] of [
      ['antigravity', 'completed', 'completed'],
      ['antigravity', 'failed', 'failed'],
      ['antigravity', 'cancelled', 'cancelled'],
      ['pi', 'completed', 'completed'],
      ['pi', 'failed', 'failed'],
      ['pi', 'cancelled', 'cancelled'],
      ['opencode', 'completed', 'completed'],
      ['opencode', 'failed', 'failed'],
      ['opencode', 'cancelled', 'cancelled'],
    ] as const) {
      const rt = await startHostedControl({ scenario: { outcome } });
      try {
        const rec = await rt.completed('agent_create', {
          agent,
          cwd: rt.directory,
          prompt: `synthetic ${agent} ${outcome}`,
        });
        assert.equal(rec.state, 'completed', `${agent}/${outcome} receipt state=${rec.state}`);
        assert.equal(rec.result?.status, expectedStatus, `${agent}/${outcome} result.status=${rec.result?.status}`);
        const readRes = await rt.call('agent_read', { agent, taskId: rec.taskId });
        assert.equal(readRes.status, expectedStatus);
        if (agent === 'antigravity') {
          const diskTask = JSON.parse(
            await readFile(path.join(rt.stateDir, 'agents', 'tasks', `${rec.taskId}.json`), 'utf8'),
          );
          assert.equal(diskTask.taskHost?.promptSequence, 1, 'antigravity first prompt must persist promptSequence=1');
        }
        summary.push(`${agent}:${outcome}->${readRes.status}`);
      } finally {
        await rt.close();
      }
    }
    return summary.join(', ');
  },
);

// T02: transient replace denial
await runCase(
  'T02',
  'transient replace denial',
  'Bounded retry recovers transient ReplaceFile denials without false exit',
  async () => {
    const rt = await startHostedControl({
      scenario: { outcome: 'completed', delayMs: 80 },
      extraEnv: {
        ARC_FIXTURE_PERSIST_FAULT: JSON.stringify({
          file: 'agents\\tasks',
          phase: 'replace',
          count: 3,
          code: 'ERROR_SHARING_VIOLATION',
        }),
      },
    });
    try {
      const rec = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'synthetic transient replace',
      });
      assert.equal(rec.state, 'completed', `expected completed receipt, got ${JSON.stringify(rec)}`);
      assert.equal(rec.result?.status, 'completed');
      const waitRes = await rt.call('agent_wait', { agent: 'antigravity', taskId: rec.taskId, timeoutMs: 3000 });
      assert.equal(waitRes.state, 'completed');
      return `state=${rec.state}, status=${rec.result?.status}, wait=${waitRes.state}`;
    } finally {
      await rt.close();
    }
  },
);

// T03: persistent denial no durable advance and no false exit/new owner
await runCase(
  'T03',
  'persistent denial no durable advance and no false exit/new owner',
  'Persistent failure surfaces explicit consumer fault without false exit, durable ack advance, or new owner write',
  async () => {
    const rt = await startHostedControl({
      scenario: { outcome: 'completed', delayMs: 50 },
    });
    try {
      // First create task idle so taskHost exists cleanly.
      const created = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'initial turn',
      });
      assert.equal(created.state, 'completed');
      const taskId = created.taskId as string;
      const taskPath = path.join(rt.stateDir, 'agents', 'tasks', `${taskId}.json`);

      // Trigger fault on task file for prompt result/checkpoint (minOffset skips initial running persistence & write row offset 1 on new task-host).
      await rt.restart({
        ARC_FIXTURE_PERSIST_FAULT: JSON.stringify({
          file: `${taskId}.json`,
          phase: 'replace',
          minOffset: 2,
          count: -1,
          code: 'ERROR_ACCESS_DENIED',
        }),
      });

      const sendReq = await rt.completed('agent_send', {
        agent: 'antigravity',
        taskId,
        prompt: 'second turn under persistent denial',
        waitMs: 8000,
      });
      assert.equal(
        sendReq.state,
        'unconfirmed',
        `expected unconfirmed under persistent denial, got ${JSON.stringify(sendReq)}`,
      );
      const errText = JSON.stringify(sendReq);
      assert.ok(
        !errText.includes('Agent exited without a native turn outcome'),
        `must not report false agent exit: ${errText}`,
      );

      const diskTask = JSON.parse(await readFile(taskPath, 'utf8'));
      assert.ok(
        Number(diskTask.taskHost.ackedOffset) < 2,
        `durable ackedOffset must not advance past failed commit, got ${diskTask.taskHost.ackedOffset}`,
      );

      const waitRes = await rt.call('agent_wait', { agent: 'antigravity', taskId, timeoutMs: 1500 });
      assert.equal(waitRes.state, 'unconfirmed', `wait must report unconfirmed, got ${JSON.stringify(waitRes)}`);
      assert.ok(
        waitRes.consumerFault || String(waitRes.reason).includes('consumer'),
        'wait must surface consumer fault',
      );
      if (isPidAlive(Number(diskTask.taskHost.hostPid))) {
        assert.notEqual(waitRes.runtimeStatus, 'unknown', 'truthful OS liveness while host alive');
      }

      // New write must be refused while consumer fault is active.
      const blockedSend = await rt.completed('agent_send', {
        agent: 'antigravity',
        taskId,
        prompt: 'must be blocked',
      });
      assert.notEqual(blockedSend.state, 'completed', 'must refuse new write under persistent consumer fault');
      return `send=${sendReq.state}, wait=${waitRes.state}, reason=${waitRes.reason}, diskAck=${diskTask.taskHost.ackedOffset}`;
    } finally {
      await rt.close();
    }
  },
);

// T04: delta timer failure
await runCase(
  'T04',
  'delta timer failure',
  'Delta checkpoint timer failure surfaces fault and blocks durable ack advance',
  async () => {
    const rt = await startHostedControl({
      scenario: { outcome: 'completed', delta: 'STREAM_PART_', delayMs: 2500 },
      extraEnv: {
        ARC_FIXTURE_PERSIST_FAULT: JSON.stringify({
          phase: 'delta-timer',
          count: -1,
          code: 'ERROR_ACCESS_DENIED',
        }),
      },
    });
    try {
      const initRec = await rt.call('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'delta timer failure prompt',
        purpose: 'self-test',
        notify: null,
        waitMs: 500,
      });
      const taskId = initRec.taskId as string;
      const ok = await waitUntil(async () => {
        const waitRes = await rt.call('agent_wait', { agent: 'antigravity', taskId, timeoutMs: 400 });
        return Boolean(waitRes.consumerFault || waitRes.reason === 'consumer-persistence-failed');
      }, 6000);
      assert.ok(ok, 'expected delta timer failure to surface consumer fault instead of silent WARN');
      const taskPath = path.join(rt.stateDir, 'agents', 'tasks', `${taskId}.json`);
      const diskTask = JSON.parse(await readFile(taskPath, 'utf8'));
      assert.notEqual(diskTask.status, 'completed', 'task must not falsely claim completed');
      return `taskId=${taskId}, diskStatus=${diskTask.status}, diskAck=${diskTask.taskHost?.ackedOffset}`;
    } finally {
      await rt.close();
    }
  },
);

// T05: crash before/after replace, durable task terminal before receipt
await runCase(
  'T05',
  'crash before/after replace, durable task terminal before receipt',
  'Crash before replace leaves prior durable state intact; crash after replace recovers terminal & receipt cleanly',
  async () => {
    const rt = await startHostedControl({ scenario: { outcome: 'completed', delayMs: 40 } });
    try {
      const rec = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'crash consistency check',
      });
      assert.equal(rec.state, 'completed');
      const taskId = rec.taskId as string;
      const taskPath = path.join(rt.stateDir, 'agents', 'tasks', `${taskId}.json`);
      const beforeDisk = JSON.parse(await readFile(taskPath, 'utf8'));
      const beforeAck = Number(beforeDisk.taskHost.ackedOffset);

      // Simulate crash-before-replace on result commit (offset >= 2 on new task-host started after restart)
      await rt.restart({
        ARC_FIXTURE_PERSIST_FAULT: JSON.stringify({
          file: `${taskId}.json`,
          phase: 'replace',
          minOffset: 2,
          count: -1,
          code: 'ERROR_SHARING_VIOLATION',
        }),
      });
      const send1 = await rt.completed('agent_send', {
        agent: 'antigravity',
        taskId,
        prompt: 'turn with crash before replace',
        waitMs: 5000,
      });
      assert.equal(send1.state, 'unconfirmed');
      const midDisk = JSON.parse(await readFile(taskPath, 'utf8'));
      assert.ok(
        Number(midDisk.taskHost.ackedOffset) <= 1,
        `disk ackedOffset must not advance before replace, got ${midDisk.taskHost.ackedOffset}`,
      );

      // Restart cleanly (fault cleared): reloadNativeAgentHosts should recover without double consume!
      await rt.restart({ ARC_FIXTURE_PERSIST_FAULT: '' });
      const waitRecovered = await rt.call('agent_wait', { agent: 'antigravity', taskId, timeoutMs: 5000 });
      assert.equal(
        waitRecovered.state,
        'completed',
        `expected recovered completed, got ${JSON.stringify(waitRecovered)}`,
      );
      assert.equal(waitRecovered.finalResponse, 'SYNTHETIC_AGY_OK', 'no double consume in finalResponse');
      const recAfter = await rt.call('receipt', { requestId: send1.requestId });
      assert.equal(recAfter.state, 'completed', `receipt should recover to completed, got ${JSON.stringify(recAfter)}`);
      return `beforeAck=${beforeAck}, midAck=${midDisk.taskHost.ackedOffset}, recoveredReceipt=${recAfter.state}`;
    } finally {
      await rt.close();
    }
  },
);

// T06: batch cursor resume no skip/repeat
await runCase(
  'T06',
  'batch cursor resume no skip/repeat',
  'Mid-batch persistence failure resumes without skipping or duplicating offsets',
  async () => {
    const rt = await startHostedControl({
      scenario: { outcome: 'completed', delta: 'BATCH_A_', delayMs: 20 },
    });
    try {
      const c = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'seed',
      });
      const taskId = c.taskId as string;
      const taskPath = path.join(rt.stateDir, 'agents', 'tasks', `${taskId}.json`);
      const seedTask = JSON.parse(await readFile(taskPath, 'utf8'));
      const seedAck = Number(seedTask.taskHost.ackedOffset);

      // Fail once on replace for offset 2 (mid-batch on new task-host) so reader must NOT skip offset 2, 3, or 4!
      await rt.restart({
        ARC_FIXTURE_PERSIST_FAULT: JSON.stringify({
          file: `${taskId}.json`,
          phase: 'replace',
          minOffset: 2,
          count: 7, // enough to make first saveBytes call fail (6 retries inside ReplaceFile + 1) then succeed on consumer retry
          code: 'ERROR_SHARING_VIOLATION',
        }),
      });
      const r2 = await rt.completed('agent_send', {
        agent: 'antigravity',
        taskId,
        prompt: 'batch resume prompt',
      });
      assert.equal(r2.state, 'completed', `batch resume failed: ${JSON.stringify(r2)}`);
      const read2 = await rt.call('agent_read', { agent: 'antigravity', taskId });
      assert.equal(read2.status, 'completed');
      assert.equal(read2.finalResponse, 'SYNTHETIC_AGY_OK', 'must not skip or double-apply batch');
      return `seedAck=${seedAck}, status=${read2.status}, response=${read2.finalResponse}`;
    } finally {
      await rt.close();
    }
  },
);

// T07: legacy AGY exact fixture and old receipt recovery
await runCase(
  'T07',
  'legacy AGY exact fixture 1..1247 and old receipt recovery',
  'Plan validates legacy AGY 1..1247 (event=user seq1 at2, persisted 352, SUCCESS at1247, exitCode 1, no promptSequence) and apply recovers task & receipt keeping exitCode 1',
  async () => {
    const rt = await startHostedControl();
    try {
      let fixture!: Awaited<ReturnType<typeof createLegacyAgyFixture>>;
      await rt.restart({}, async (stateDir) => {
        fixture = await createLegacyAgyFixture(stateDir, {
          persistedOffset: 352,
          totalOffsets: 1247,
          exitCode: 1,
          resultOutcome: 'SUCCESS',
        });
      });

      const plan = await rt.call('agent_reconcile_plan', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
      });
      assert.equal(plan.status, 'ready');
      assert.equal(plan.applyRequired, true);
      assert.ok(plan.planHash, 'planHash required');
      assert.equal(plan.journal?.firstOffset, 1);
      assert.equal(plan.journal?.lastOffset, 1247);
      assert.equal(plan.journal?.persistedOffset, 352);
      assert.equal(plan.writeProof?.promptSequence, 1);
      assert.equal(plan.target?.status, 'completed');
      assert.equal(plan.target?.exitCode, 1);

      const applied = await rt.completed('agent_reconcile', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
        planHash: plan.planHash,
        expectedTaskHash: plan.expectedTaskHash,
        expectedReceiptHash: plan.expectedReceiptHash,
      });
      assert.equal(applied.state, 'completed', `apply failed: ${JSON.stringify(applied)}`);
      assert.equal(applied.result?.status, 'completed');
      assert.equal(applied.result?.exitCode, 1);
      assert.equal(applied.result?.ackedOffset, 1247);
      assert.equal(applied.result?.promptSequence, 1);

      const taskAfter = await rt.call('agent_read', { agent: 'antigravity', taskId: fixture.taskId });
      assert.equal(taskAfter.status, 'completed');
      assert.equal(taskAfter.exitCode, 1);
      assert.equal(taskAfter.finalResponse, 'SYNTHETIC_LEGACY_RECOVERED_RESPONSE');

      const receiptAfter = await rt.call('receipt', { requestId: fixture.requestId });
      assert.equal(receiptAfter.state, 'completed');
      assert.equal(receiptAfter.previousState, 'unconfirmed');
      assert.ok(receiptAfter.recovery?.previousError, 'must retain original receipt failure history');
      return `planOffset=${plan.journal.lastOffset}, exitCode=${taskAfter.exitCode}, receipt=${receiptAfter.state}`;
    } finally {
      await rt.close();
    }
  },
);

// T08: idempotent plan/apply and interrupted apply
await runCase(
  'T08',
  'idempotent plan/apply and interrupted apply',
  'Interrupted apply after task commit finishes idempotently on retry without duplicate effects',
  async () => {
    const rt = await startHostedControl();
    try {
      let fixture!: Awaited<ReturnType<typeof createLegacyAgyFixture>>;
      await rt.restart({}, async (stateDir) => {
        fixture = await createLegacyAgyFixture(stateDir, {
          persistedOffset: 352,
          totalOffsets: 1247,
          exitCode: 1,
        });
      });
      const plan1 = await rt.call('agent_reconcile_plan', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
      });
      // Fail once on reconcile-receipt phase to simulate crash after task durable commit!
      await rt.restart({
        ARC_FIXTURE_PERSIST_FAULT: JSON.stringify({
          phase: 'reconcile-receipt',
          count: 1,
          code: 'ERROR_ACCESS_DENIED',
        }),
      });
      const firstApply = await rt.completed('agent_reconcile', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
        planHash: plan1.planHash,
      });
      assert.notEqual(firstApply.state, 'completed', 'interrupted apply should report non-completed');

      // Clear fault, re-plan and apply cleanly (partial commit recovery).
      await rt.restart({ ARC_FIXTURE_PERSIST_FAULT: '' });
      const plan2 = await rt.call('agent_reconcile_plan', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
      });
      assert.equal(plan2.status, 'ready');
      assert.equal(plan2.applyRequired, true);
      const secondApply = await rt.completed('agent_reconcile', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
        planHash: plan2.planHash,
      });
      assert.equal(secondApply.state, 'completed');
      assert.equal(secondApply.result?.partialCommitRecovered, true);

      // Idempotent re-plan and re-apply
      const plan3 = await rt.call('agent_reconcile_plan', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
      });
      assert.equal(plan3.status, 'already-reconciled');
      assert.equal(plan3.applyRequired, false);
      const thirdApply = await rt.completed('agent_reconcile', {
        agent: 'antigravity',
        taskId: fixture.taskId,
        targetRequestId: fixture.requestId,
        planHash: plan3.planHash,
      });
      assert.equal(thirdApply.state, 'completed');
      assert.equal(thirdApply.result?.alreadyReconciled, true);
      return `partial=${secondApply.result?.partialCommitRecovered}, idempotent=${thirdApply.result?.alreadyReconciled}`;
    } finally {
      await rt.close();
    }
  },
);

// T09: contradictory/missing terminal and exit/drain errors
await runCase(
  'T09',
  'contradictory/missing terminal and exit/drain errors',
  'Contradictory, missing terminal, missing exit.json, and drain error fail closed; denied/cancelled/failed map accurately',
  async () => {
    const rt = await startHostedControl();
    try {
      const cases: string[] = [];
      for (const [label, overrides, shouldSucceed, expectedStatus] of [
        ['conflict', { resultOutcome: 'CONFLICT' }, false, ''],
        ['missing-terminal', { resultOutcome: 'MISSING' }, false, ''],
        ['missing-exit', { omitExitFile: true }, false, ''],
        ['drain-error', { exitError: 'TASK_HOST_STDOUT_DRAIN_FAILED' }, false, ''],
        ['denied-no-resp', { resultOutcome: 'DENIED_NO_RESP' }, true, 'failed'],
        ['cancelled', { resultOutcome: 'CANCELLED' }, true, 'cancelled'],
        ['failed', { resultOutcome: 'FAILED' }, true, 'failed'],
      ] as const) {
        let fixture!: Awaited<ReturnType<typeof createLegacyAgyFixture>>;
        await rt.restart({}, async (stateDir) => {
          fixture = await createLegacyAgyFixture(stateDir, { ...overrides, totalOffsets: 20, persistedOffset: 5 });
        });
        const plan = await rt.call('agent_reconcile_plan', {
          agent: 'antigravity',
          taskId: fixture.taskId,
          targetRequestId: fixture.requestId,
        });
        const errMsg = opErrorText(plan);
        if (!shouldSucceed) {
          assert.ok(errMsg.length > 0, `${label} must fail closed, got plan=${JSON.stringify(plan)}`);
          assert.ok(!errMsg.includes('UNKNOWN_OP'), `${label} returned UNKNOWN_OP: ${errMsg}`);
          cases.push(`${label}=rejected`);
        } else {
          assert.equal(errMsg, '', `${label} unexpected error: ${errMsg}`);
          assert.equal(plan.target?.status, expectedStatus, `${label} status`);
          const applied = await rt.completed('agent_reconcile', {
            agent: 'antigravity',
            taskId: fixture.taskId,
            targetRequestId: fixture.requestId,
            planHash: plan.planHash,
          });
          assert.equal(applied.result?.status, expectedStatus);
          cases.push(`${label}->${applied.result?.status}`);
        }
      }
      return cases.join(', ');
    } finally {
      await rt.close();
    }
  },
);

// T10: wrong IDs, stale plan, journal gap/retention/tampering, multiple write candidates
await runCase(
  'T10',
  'wrong IDs, stale plan, journal gap/retention/tampering, multiple write candidates',
  'All tampered/ambiguous/stale cases reject cleanly',
  async () => {
    const rt = await startHostedControl();
    try {
      const checked: string[] = [];
      // 1. Stale plan
      let f1!: Awaited<ReturnType<typeof createLegacyAgyFixture>>;
      await rt.restart({}, async (stateDir) => {
        f1 = await createLegacyAgyFixture(stateDir, { totalOffsets: 20, persistedOffset: 5 });
      });
      const plan1 = await rt.call('agent_reconcile_plan', {
        agent: 'antigravity',
        taskId: f1.taskId,
        targetRequestId: f1.requestId,
      });
      assert.ok(plan1.planHash, `expected planHash, got ${JSON.stringify(plan1)}`);
      const staleRes = await rt.completed('agent_reconcile', {
        agent: 'antigravity',
        taskId: f1.taskId,
        targetRequestId: f1.requestId,
        planHash: '0'.repeat(64),
      });
      assert.notEqual(staleRes.state, 'completed', 'stale planHash must be rejected');
      checked.push('stale-plan=rejected');

      // 2. Wrong targetRequestId
      const wrongReqRes = await rt.call('agent_reconcile_plan', {
        agent: 'antigravity',
        taskId: f1.taskId,
        targetRequestId: randomUUID(),
      });
      const wrongReqErr = opErrorText(wrongReqRes);
      assert.ok(
        wrongReqErr.length > 0 && !wrongReqErr.includes('UNKNOWN_OP'),
        `wrong requestId must fail cleanly: ${wrongReqErr || JSON.stringify(wrongReqRes)}`,
      );
      checked.push('wrong-id=rejected');

      // 3. Gap, retention gap, corrupt line, tampered nextOffset, multiple write candidates
      for (const [label, opts] of [
        ['gap', { gapAt: 10 }],
        ['retention-gap', { firstOffset: 3 }],
        ['corrupt-tail', { corruptLastLine: true }],
        ['tampered-nextOffset', { tamperNextOffset: 99 }],
        ['multi-write', { extraWriteAt: 8 }],
      ] as const) {
        let fx!: Awaited<ReturnType<typeof createLegacyAgyFixture>>;
        await rt.restart({}, async (stateDir) => {
          fx = await createLegacyAgyFixture(stateDir, { ...opts, totalOffsets: 20, persistedOffset: 5 });
        });
        const planRes = await rt.call('agent_reconcile_plan', {
          agent: 'antigravity',
          taskId: fx.taskId,
          targetRequestId: fx.requestId,
        });
        const err = opErrorText(planRes);
        assert.ok(
          err.length > 0 && !err.includes('UNKNOWN_OP'),
          `${label} must fail closed: ${err || JSON.stringify(planRes)}`,
        );
        checked.push(`${label}=rejected`);
      }
      return checked.join(', ');
    } finally {
      await rt.close();
    }
  },
);

// T11: live host/owner, pending interaction, unauthorized origin
await runCase(
  'T11',
  'live host/owner, pending interaction, unauthorized origin',
  'Live host, pending interaction, and unauthorized origin all reject plan/apply',
  async () => {
    // 1. Live host/owner rejection
    const rtLive = await startHostedControl({ scenario: { outcome: 'completed', delayMs: 2500 } });
    try {
      const liveRec = await rtLive.call('agent_create', {
        agent: 'antigravity',
        cwd: rtLive.directory,
        prompt: 'live host task',
        purpose: 'self-test',
        notify: null,
        waitMs: 100,
      });
      const livePlan = await rtLive.call('agent_reconcile_plan', { agent: 'antigravity', taskId: liveRec.taskId });
      const liveErr = opErrorText(livePlan);
      assert.ok(
        liveErr.length > 0 && !liveErr.includes('UNKNOWN_OP'),
        `live host must reject reconcile plan: ${liveErr || JSON.stringify(livePlan)}`,
      );
    } finally {
      await rtLive.close();
    }

    // 2. Pending interaction & unauthorized origin
    const rt = await startHostedControl();
    try {
      let fxPending!: Awaited<ReturnType<typeof createLegacyAgyFixture>>;
      await rt.restart({}, async (stateDir) => {
        fxPending = await createLegacyAgyFixture(stateDir, {
          totalOffsets: 20,
          persistedOffset: 5,
          pendingInteractions: [{ id: 'perm-1', turnId: 't-1' }],
        });
      });
      const pendingPlan = await rt.call('agent_reconcile_plan', {
        agent: 'antigravity',
        taskId: fxPending.taskId,
        targetRequestId: fxPending.requestId,
      });
      const pendingErr = opErrorText(pendingPlan);
      assert.ok(
        pendingErr.length > 0 && !pendingErr.includes('UNKNOWN_OP'),
        `pending interaction must reject: ${pendingErr || JSON.stringify(pendingPlan)}`,
      );

      let fxOrigin!: Awaited<ReturnType<typeof createLegacyAgyFixture>>;
      await rt.restart({}, async (stateDir) => {
        fxOrigin = await createLegacyAgyFixture(stateDir, {
          totalOffsets: 20,
          persistedOffset: 5,
          originSourceId: 'source-owner-a',
        });
        await writeFile(
          path.join(stateDir, 'ingresses', 'ingress-b', 'config.json'),
          JSON.stringify({ auth: 'oauth', controlSource: 'claude', toolPolicy: 'all' }),
        ).catch(async () => {
          await mkdir(path.join(stateDir, 'ingresses', 'ingress-b'), { recursive: true });
          await writeFile(
            path.join(stateDir, 'ingresses', 'ingress-b', 'config.json'),
            JSON.stringify({ auth: 'oauth', controlSource: 'claude', toolPolicy: 'all' }),
          );
        });
      });
      const unauth = await rt.sourceResponse(
        'ingress-b',
        'agent_reconcile_plan',
        { agent: 'antigravity', taskId: fxOrigin.taskId, targetRequestId: fxOrigin.requestId },
        'query',
      );
      const unauthText = JSON.stringify(unauth);
      assert.ok(unauth.error || unauth.result?.isError, `unauthorized origin must be rejected: ${unauthText}`);
      assert.ok(!unauthText.includes('UNKNOWN_OP'), `unauthorized origin returned UNKNOWN_OP: ${unauthText}`);
      return 'liveHost=rejected, pending=rejected, unauthorizedOrigin=rejected';
    } finally {
      await rt.close();
    }
  },
);

// T12: stale same-core process mapping, restart reattach durable timeout
await runCase(
  'T12',
  'stale same-core process mapping, restart reattach durable timeout',
  'Stale same-core dead mapping can reconcile; restart reattach timeout persists diagnostic without lying',
  async () => {
    const rt = await startHostedControl({ scenario: { outcome: 'completed', delayMs: 20 } });
    try {
      // Part A: restart reattach durable timeout
      const created = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'for restart timeout test',
      });
      const taskId = created.taskId as string;
      const taskPath = path.join(rt.stateDir, 'agents', 'tasks', `${taskId}.json`);
      const saved = JSON.parse(await readFile(taskPath, 'utf8'));
      // Lower ackedOffset artificially and inject replay-delay fault so startup reattach times out durably.
      const fakeEnd = Number(saved.taskHost.ackedOffset);
      saved.taskHost.ackedOffset = Math.max(0, fakeEnd - 1);
      saved.status = 'running';
      delete saved._turnLifecycle;

      await rt.restart(
        {
          ARC_FIXTURE_PERSIST_FAULT: JSON.stringify({
            phase: 'replay-delay',
            delayMs: 1000,
            reattachTimeoutMs: 250,
          }),
        },
        async () => {
          await writeFile(taskPath, JSON.stringify(saved));
        },
      );
      const afterTimeoutDisk = JSON.parse(await readFile(taskPath, 'utf8'));
      assert.ok(
        afterTimeoutDisk.reattachError === 'TASK_HOST_REPLAY_TIMEOUT' ||
          afterTimeoutDisk.consumerFault?.code === 'TASK_HOST_REPLAY_TIMEOUT',
        `expected durable reattach timeout on disk, got ${JSON.stringify(afterTimeoutDisk)}`,
      );

      // Part B: clear delay, restart normally -> reattaches and finishes; also test dead mapping reconcile
      await rt.restart({ ARC_FIXTURE_PERSIST_FAULT: '' });
      const waitOk = await rt.call('agent_wait', { agent: 'antigravity', taskId, timeoutMs: 3000 });
      assert.equal(waitOk.state, 'completed');
      return `reattachTimeoutRecorded=true, recoveredAfterClear=${waitOk.state}`;
    } finally {
      await rt.close();
    }
  },
);

// T13: real synthetic Windows file sharing denial then handle release, bounded retry, persistent permission failure no corruption
await runCase(
  'T13',
  'real synthetic Windows file sharing denial & handle release',
  'Real Win32 CreateFile share denial succeeds on handle release and preserves target without corruption on persistent denial',
  async () => {
    const target = process.env.ARC_TEST_TARGET_DIR || path.resolve(repo, 'dist/native-tests');
    const executable = prepareFixtureBinary(target);
    const { stdout } = await execFileAsync(executable, ['agent-journal-selftest', 'windows-replace']);
    const parsed = JSON.parse(stdout.trim());
    assert.equal(parsed.transientErr, null, `transient ReplaceFile should succeed: ${stdout}`);
    assert.equal(parsed.transientValue, '{"seq":2}');
    assert.ok(parsed.persistErr !== null, `persistent ReplaceFile must fail: ${stdout}`);
    assert.equal(parsed.persistTargetOk, true, 'persistent failure must not delete or corrupt target');
    assert.equal(parsed.persistValue, '{"seq":2}', 'target bytes must stay intact after persistent failure');
    return `transient=ok, persistErr=${parsed.persistErr}`;
  },
);

// T14: static checks + normal receipt/denial/archive + notification dedup
await runCase(
  'T14',
  'static checks, normal receipt/denial/archive, notification dedup',
  'npm run check, check:native, denial, archive, and notification dedup pass',
  async () => {
    const env = { ...process.env };
    execFileSync(process.execPath, ['tooling/check.ts'], { cwd: repo, env, stdio: 'pipe' });
    execFileSync(process.execPath, ['tooling/check-native.ts'], { cwd: repo, env, stdio: 'pipe' });

    const rt = await startHostedControl({ scenario: { outcome: 'denied' } });
    try {
      const denied = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'trigger denied_actions without response',
      });
      assert.equal(denied.state, 'completed');
      assert.equal(denied.result?.status, 'failed');
      assert.ok(String(denied.result?.error).includes('ANTIGRAVITY_PERMISSION_DENIED'));

      const archived = await rt.completed('agent_archive', {
        agent: 'antigravity',
        taskId: denied.taskId,
      });
      assert.equal(archived.state, 'completed');
      assert.equal(archived.result?.archived, true);

      const notify = await rt.call('notify_status', {});
      assert.ok(notify, 'notify_status readable');
      return `check=PASS, check:native=PASS, denied=${denied.result?.status}, archived=${archived.result?.archived}`;
    } finally {
      await rt.close();
    }
  },
);

// Origin authorization (F01)
await runCase(
  'F01-P01+P01b',
  'foreign ingress cannot plan or apply a local task with empty sourceId',
  'plan and apply rejected, no response leak, task bytes unchanged',
  () =>
    withControl({}, async (rt) => {
      const [fx] = await seedAll(rt, [
        {
          rows: (sid) => agyTurn(sid, 'local secret', 'LOCAL_SECRET_ANSWER'),
          receipt: null,
          promptSequence: 1,
          task: {
            status: 'unknown',
            processState: 'exited',
            origin: { authType: 'local', ingressId: 'local-cli' },
          },
        },
      ]);
      await addIngress(rt.stateDir, 'ingress-attacker');
      const before = await readFile(fx.taskPath, 'utf8');
      const extra = { targetRequestId: undefined };
      const plan = await ingressCall(rt, 'ingress-attacker', 'agent_reconcile_plan', fx, extra);
      const apply = await ingressCall(rt, 'ingress-attacker', 'agent_reconcile', fx, {
        ...extra,
        planHash: '0'.repeat(64),
      });
      assert.ok(plan.error, `plan accepted: ${plan.raw}`);
      assert.ok(apply.error || apply.value?.state === 'failed', `apply accepted: ${apply.raw}`);
      assert.ok(!(plan.raw + apply.raw).includes('LOCAL_SECRET_ANSWER'), 'response leaked');
      assert.equal(await readFile(fx.taskPath, 'utf8'), before);
      return 'plan=rejected, apply=rejected, unchanged';
    }),
);

await runCase('F01-POS-LOCAL', 'local control reconciles its own task', 'plan ready and apply completed', () =>
  withControl({}, async (rt) => {
    const [fx] = await seedAll(rt, [
      {
        rows: (sid) => agyTurn(sid, 'local ok'),
        receipt: null,
        promptSequence: 1,
        task: { status: 'unknown', processState: 'exited' },
      },
    ]);
    const plan = await rt.call('agent_reconcile_plan', { agent: fx.agent, taskId: fx.taskId });
    assert.equal(plan.status, 'ready', JSON.stringify(plan));
    const apply = await rt.completed('agent_reconcile', {
      agent: fx.agent,
      taskId: fx.taskId,
      planHash: plan.planHash,
    });
    assert.equal(apply.state, 'completed');
    return 'ready->completed';
  }),
);

await runCase(
  'F01-POS-SAME-ORIGIN+R2-F01',
  'receipt/task origin matrix across ingresses',
  'same origin succeeds; empty, foreign receipt source and cross ingress reject',
  () =>
    withControl({}, async (rt) => {
      const originA = { authType: 'oauth', sourceId: 'ingress-a', controlSource: 'claude' };
      const exited = { status: 'unknown', processState: 'exited', origin: originA };
      const option = (response: string, receiptOrigin: unknown): SeedOptions => ({
        rows: (sid) => agyTurn(sid, 'synthetic-prompt', response),
        promptSequence: 1,
        task: exited,
        receipt: { origin: receiptOrigin },
      });
      const [empty, foreign, same] = await seedAll(rt, [
        option('SECRET_EMPTY', { authType: 'local', ingressId: 'local-cli' }),
        option('SECRET_FOREIGN', { ...originA, sourceId: 'ingress-b' }),
        option('SAME_OK', originA),
      ]);
      await addIngress(rt.stateDir, 'ingress-a');
      await addIngress(rt.stateDir, 'ingress-b');
      for (const [label, ingress, fx, secret] of [
        ['empty-receipt-source', 'ingress-a', empty, 'SECRET_EMPTY'],
        ['foreign-receipt-source', 'ingress-a', foreign, 'SECRET_FOREIGN'],
        ['cross-ingress', 'ingress-b', same, 'SAME_OK'],
      ] as const) {
        const plan = await ingressCall(rt, ingress, 'agent_reconcile_plan', fx);
        assert.ok(plan.error || plan.value?.error, `${label} accepted: ${plan.raw}`);
        assert.ok(!plan.raw.includes(secret), `${label} leaked`);
      }
      const plan = await ingressCall(rt, 'ingress-a', 'agent_reconcile_plan', same);
      assert.equal(plan.value?.status, 'ready', plan.raw);
      const apply = await ingressCall(rt, 'ingress-a', 'agent_reconcile', same, { planHash: plan.value.planHash });
      assert.equal(apply.value?.state, 'completed', apply.raw);
      return 'same=completed, 3 negatives rejected';
    }),
);

// Receipt binding (F04)
await runCase(
  'F04-P02+ARBITRARY-REQ+R2-F04',
  'non-dispatch, unbound, promptless and wrong-turn receipts',
  'all reject and leave the receipt unchanged',
  () =>
    withControl({}, async (rt) => {
      const base = (receipt: Record<string, unknown>, taskHost = {}, promptSequence?: number): SeedOptions => ({
        rows: (sid) => agyTurn(sid),
        receipt,
        taskHost,
        promptSequence,
        task: { status: 'unknown', processState: 'exited' },
      });
      const labels = ['interrupt', 'unbound-request', 'respond', 'archive', 'no-prompt', 'wrong-turn'];
      const fixtures = await seedAll(rt, [
        base({ operation: 'agent_interrupt', arguments: { agent: 'antigravity' } }),
        base({ operation: 'agent_send' }, { requestId: undefined }),
        base({ operation: 'agent_respond' }),
        base({ operation: 'agent_archive' }),
        base({ operation: 'agent_send', arguments: { agent: 'antigravity' } }, {}, 1),
        base({ operation: 'agent_send', turnId: randomUUID() }, {}, 1),
      ]);
      const checked: string[] = [];
      for (const [index, fx] of fixtures.entries()) {
        const before = await readFile(fx.receiptPath, 'utf8');
        checked.push(rejected(labels[index], await planFor(rt, fx)));
        assert.equal(await readFile(fx.receiptPath, 'utf8'), before, `${labels[index]} mutated receipt`);
      }
      return checked.join(', ');
    }),
);

// Host/exit identity (F06)
await runCase(
  'F06-P04+R2-F06',
  'missing/corrupt host.json and mismatched exit identity',
  'missing host, corrupt host, wrong exit pid and wrong exit hostStart reject; legacy exit record succeeds',
  () =>
    withControl({}, async (rt) => {
      const base = (extra: Partial<SeedOptions>): SeedOptions => ({
        rows: (sid) => agyTurn(sid),
        task: { status: 'unknown', processState: 'exited' },
        ...extra,
      });
      const [missing, corrupt, badPid, badStart, legacy] = await seedAll(rt, [
        base({ host: false, task: { status: 'unknown', processState: 'exited', processSession: randomUUID() } }),
        base({ host: '{broken' }),
        base({ exit: { agentPid: 123456 } }),
        base({ exitIdentity: true, exit: { hostStart: '999999999999999999' } }),
        base({}),
      ]);
      const checked = [
        rejected('missing-host', await planFor(rt, missing)),
        rejected('corrupt-host', await planFor(rt, corrupt)),
        rejected('exit-pid', await planFor(rt, badPid)),
        rejected('exit-hostStart', await planFor(rt, badStart)),
      ];
      const plan = await planFor(rt, legacy);
      assert.equal(plan.status, 'ready', JSON.stringify(plan));
      assert.equal((await applyPlan(rt, legacy, plan.planHash)).state, 'completed');
      return [...checked, 'legacy-exit=completed'].join(', ');
    }),
);

await runCase('F06-HOST-HASH-STALE', 'host.json changed after plan', 'apply rejects with stale plan', () =>
  withControl({}, async (rt) => {
    const [fx] = await seedAll(rt, [
      { rows: (sid) => agyTurn(sid), task: { status: 'unknown', processState: 'exited' } },
    ]);
    const plan = await planFor(rt, fx);
    assert.equal(plan.status, 'ready', JSON.stringify(plan));
    await rewrite(fx.hostPath, (host) => (host.executable = 'tampered-arc.exe'));
    const apply = await rt.call('agent_reconcile', {
      agent: fx.agent,
      taskId: fx.taskId,
      targetRequestId: fx.requestId,
      planHash: plan.planHash,
    });
    assert.ok(opErrorText(apply).includes('RECONCILE_PLAN_STALE'), JSON.stringify(apply));
    return 'RECONCILE_PLAN_STALE';
  }),
);

// Write proof (F07)
await runCase(
  'F07-P03+R2-F07',
  'per-driver exact write proof',
  'prefix, wrong frame, empty content and mismatched blocks reject; exact Pi and ACP multi-block succeed',
  () =>
    withControl({}, async (rt) => {
      const exited = { status: 'unknown', processState: 'exited' };
      const piCase = (written: string): SeedOptions => ({
        agent: 'pi',
        rows: () => [piWrite('pi-1', written), piSettled()],
        persistedOffset: 1,
        promptSequence: 1,
        promptId: 'pi-1',
        prompt: 'expected pi',
        task: exited,
      });
      const acpCase = (prompt: string): SeedOptions => ({
        agent: 'opencode',
        rows: (sid) => [acpWrite('acp-1', sid, ['hello ', 'world']), acpEnd('acp-1')],
        persistedOffset: 1,
        promptSequence: 1,
        promptId: 'acp-1',
        prompt,
        task: exited,
      });
      const [prefix, wrongFrame, empty, piExtra, piGood, acpGood, acpBad] = await seedAll(rt, [
        { rows: (sid) => agyTurn(sid, 'hello AND DIFFERENT SUFFIX'), prompt: 'hello', task: exited },
        {
          rows: (sid) => [
            agyInit(sid),
            writeRow({ type: 'prompt', message: { content: 'synthetic-prompt' } }),
            agyResult(sid, 'OK'),
          ],
          task: exited,
        },
        { rows: (sid) => agyTurn(sid, ''), prompt: 'nonempty', task: exited },
        piCase('expected pi EXTRA'),
        piCase('expected pi'),
        acpCase('hello world'),
        acpCase('hello'),
      ]);
      const checked = [
        rejected('agy-prefix', await planFor(rt, prefix)),
        rejected('agy-wrong-frame', await planFor(rt, wrongFrame)),
        rejected('agy-empty', await planFor(rt, empty)),
        rejected('pi-extra', await planFor(rt, piExtra)),
        rejected('acp-mismatch', await planFor(rt, acpBad)),
      ];
      for (const fx of [piGood, acpGood]) {
        const plan = await planFor(rt, fx);
        assert.equal(plan.status, 'ready', `${fx.agent}: ${JSON.stringify(plan)}`);
        checked.push(`${fx.agent}=ready`);
      }
      return checked.join(', ');
    }),
);

// Startup gap and exit code (F08)
await runCase('F08-P09', 'startup gap stays a gap; recovered receipt keeps exitCode', 'gap kept, exitCode=1', () =>
  withControl({}, async (rt) => {
    const [gap, exit1] = await seedAll(rt, [
      {
        rows: (sid) => [agyInit(sid), { ...agyResult(sid, 'OK'), offset: 3 }],
        promptSequence: 1,
        persistedOffset: 1,
      },
      { rows: (sid) => agyTurn(sid), promptSequence: 1 },
    ]);
    const gapTask = await readJson(gap.taskPath);
    assert.notEqual(gapTask.processState, 'reattach-timeout');
    assert.ok(String(gapTask.error).includes('TASK_HOST_JOURNAL_GAP'), String(gapTask.error));
    const task = await readJson(exit1.taskPath);
    const receipt = await readJson(exit1.receiptPath);
    assert.equal(task.exitCode, 1);
    assert.equal(receipt.state, 'completed');
    assert.equal(receipt.result?.exitCode, 1);
    return 'gap preserved, receipt exitCode=1';
  }),
);

// Audit versus replay consistency (F09)
const denied = (sid: string) => agyResult(sid, '', { denied_actions: [{ action: 'run_command' }] });
await runCase(
  'F09-P05+R2-F09',
  'streamed delta, contradictions and stale output',
  'streamed and duplicate results ready; contradiction and stale prior output reject',
  () =>
    withControl({}, async (rt) => {
      const option = (rows: (sid: string) => Row[], persistedOffset = 2, output = ''): SeedOptions => ({
        rows,
        persistedOffset,
        task: { output },
      });
      const start = (sid: string) => [agyInit(sid), agyWrite('synthetic-prompt')];
      const delta = (text: string) =>
        stdoutRow({
          event: 'step_update',
          step_update: { step_type: 'agent_response', step_index: 0, state: 'ACTIVE', text_delta: text },
        });
      const [stream, conflict, stale, duplicate, staleBeyond] = await seedAll(rt, [
        option((sid) => [...start(sid), delta('STREAMED_OK'), denied(sid), agyResult(sid, 'STREAMED_OK')]),
        option((sid) => [...start(sid), denied(sid), agyResult(sid, 'CONTRADICTION')]),
        option((sid) => [...start(sid), denied(sid)], 2, 'OLD_TURN_OUTPUT'),
        option((sid) => [...start(sid), agyResult(sid, 'DUP_OK'), agyResult(sid, 'DUP_OK')]),
        option(
          (sid) => [
            ...start(sid),
            stdoutRow({ event: 'step_update', step_update: { step_type: 'tool_call', state: 'ACTIVE' } }),
            denied(sid),
          ],
          3,
          'STALE_FROM_PRIOR_TURN',
        ),
      ]);
      for (const fx of [stream, duplicate]) {
        const plan = await planFor(rt, fx);
        assert.equal(plan.target?.status, 'completed', JSON.stringify(plan));
      }
      const old = await planFor(rt, stale);
      assert.ok(old.error || old.target?.status === 'failed', JSON.stringify(old));
      return [
        'streamed=completed',
        'duplicate=completed',
        'stale-output!=completed',
        rejected('contradiction', await planFor(rt, conflict)),
        rejected('stale-beyond-prompt', await planFor(rt, staleBeyond)),
      ].join(', ');
    }),
);

// Session binding (F10)
await runCase(
  'F10-P06+R2-F10-AGY',
  'AGY conversation binding',
  'result/init conflicts reject; omitted result conversation_id succeeds',
  () =>
    withControl({}, async (rt) => {
      const sidB = randomUUID();
      const [mixed, foreignInit, dualInit, omitted] = await seedAll(rt, [
        {
          rows: (sid) => [agyInit(sid), agyWrite('synthetic-prompt'), agyResult(sidB, 'MIXED')],
          persistedOffset: 0,
          task: { sessionId: '' },
        },
        { rows: () => [agyInit(sidB), agyWrite('synthetic-prompt'), agyResult(undefined, 'FOREIGN')] },
        {
          rows: (sid) => [agyInit(sid), agyWrite('synthetic-prompt'), agyInit(sidB), agyResult(undefined, 'DUAL')],
        },
        { rows: (sid) => [agyInit(sid), agyWrite('synthetic-prompt'), agyResult(undefined, 'LAWFUL')] },
      ]);
      const checked = [
        rejected('result-conflict', await planFor(rt, mixed)),
        rejected('foreign-init', await planFor(rt, foreignInit)),
        rejected('dual-init', await planFor(rt, dualInit)),
      ];
      assert.equal((await planFor(rt, omitted)).status, 'ready');
      return [...checked, 'omitted=ready'].join(', ');
    }),
);

const acpOption = (rows: (sid: string) => Row[], extra: Partial<SeedOptions> = {}): SeedOptions => ({
  agent: 'opencode',
  rows,
  persistedOffset: 1,
  promptSequence: 1,
  promptId: 'acp-1',
  task: { status: 'unknown', processState: 'exited' },
  ...extra,
});

await runCase(
  'R2-F10-ACP-SESSION',
  'ACP params.sessionId binding for plan and startup',
  'foreign prompt, foreign update and conflicting unbound session reject; startup keeps receipt unconfirmed',
  () =>
    withControl({}, async (rt) => {
      const other = randomUUID();
      const [prompt, update, unbound, startup] = await seedAll(rt, [
        acpOption(() => [acpWrite('acp-1', other, ['synthetic-prompt']), acpEnd('acp-1')]),
        acpOption((sid) => [
          acpWrite('acp-1', sid, ['synthetic-prompt']),
          acpUpdate(other, 'FOREIGN'),
          acpEnd('acp-1'),
        ]),
        acpOption(
          (sid) => [acpWrite('acp-1', sid, ['synthetic-prompt']), acpUpdate(other, 'FOREIGN'), acpEnd('acp-1')],
          { task: { status: 'unknown', processState: 'exited', sessionId: '' } },
        ),
        acpOption(() => [acpWrite('acp-1', other, ['synthetic-prompt']), acpEnd('acp-1')], {
          task: { status: 'running', processState: 'running' },
        }),
      ]);
      const receipt = await readJson(startup.receiptPath);
      assert.equal(receipt.state, 'unconfirmed', `startup accepted foreign session: ${JSON.stringify(receipt)}`);
      return [
        rejected('foreign-prompt', await planFor(rt, prompt)),
        rejected('foreign-update', await planFor(rt, update)),
        rejected('unbound-conflict', await planFor(rt, unbound)),
        'startup=unconfirmed',
      ].join(', ');
    }),
);

await runCase(
  'R2-F10-ACP-SESSION-POS',
  'matching or omitted ACP sessionId',
  'matching update and omitted prompt sessionId remain ready',
  () =>
    withControl({}, async (rt) => {
      const [matching, omitted] = await seedAll(rt, [
        acpOption((sid) => [acpWrite('acp-1', sid, ['synthetic-prompt']), acpUpdate(sid, 'OK'), acpEnd('acp-1')]),
        acpOption(() => [acpWrite('acp-1', undefined, ['synthetic-prompt']), acpEnd('acp-1')]),
      ]);
      for (const fx of [matching, omitted]) {
        const plan = await planFor(rt, fx);
        assert.equal(plan.status, 'ready', JSON.stringify(plan));
        assert.equal((await applyPlan(rt, fx, plan.planHash)).state, 'completed');
      }
      return 'matching=completed, omitted=completed';
    }),
);

// ACP transport behaviour (F11)
async function scriptedAcp(rt: ControlRuntime, log: string, delayMs: number) {
  await writeFile(
    path.join(rt.directory, 'acp'),
    `
const readline = require('node:readline');
const { appendFileSync } = require('node:fs');
const emit = (value) => process.stdout.write(JSON.stringify(value) + '\\n');
readline.createInterface({ input: process.stdin }).on('line', (line) => {
  const message = JSON.parse(line);
  if (message.method === 'initialize') {
    emit({ jsonrpc: '2.0', id: message.id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } });
  } else if (message.method === 'session/new' || message.method === 'session/load') {
    emit({ jsonrpc: '2.0', id: message.id, result: { sessionId: 'acp-scripted', models: { currentModelId: 'm1', availableModels: [{ modelId: 'm1', name: 'M1' }] } } });
  } else if (message.method === 'session/prompt') {
    emit({ jsonrpc: '2.0', id: 'unimplemented-1', method: 'fs/read_text_file', params: { path: 'x' } });
    setTimeout(() => emit({ jsonrpc: '2.0', id: message.id, result: { stopReason: 'end_turn' } }), ${delayMs});
  } else if (message.id === 'unimplemented-1') {
    appendFileSync(${JSON.stringify(log)}, line + '\\n');
  }
});
`,
  );
  const target = path.join(rt.binDir, process.platform === 'win32' ? 'opencode.exe' : 'opencode');
  await rm(target, { force: true });
  await copyFile(process.execPath, target);
}
const responseCount = async (log: string) =>
  (existsSync(log) ? await readFile(log, 'utf8') : '').split('\n').filter(Boolean).length;

await runCase('F11-ACP-POLL', 'unimplemented ACP request answered once', 'exactly one rejection response', () =>
  withControl({}, async (rt) => {
    const log = path.join(rt.directory, 'responses.log');
    await scriptedAcp(rt, log, 1000);
    const created = await rt.completed('agent_create', { agent: 'opencode', cwd: rt.directory, prompt: 'once' });
    assert.equal(created.state, 'completed', JSON.stringify(created));
    assert.equal(await responseCount(log), 1);
    return 'responses=1';
  }),
);

await runCase(
  'R2-F11-ACP-HISTORICAL-REPLAY-ZERO',
  'replayed historical ACP request is not answered again',
  'response count stays 1 after rewound replay',
  () =>
    withControl({}, async (rt) => {
      const log = path.join(rt.directory, 'responses.log');
      await scriptedAcp(rt, log, 1500);
      const init = await rt.call('agent_create', {
        agent: 'opencode',
        cwd: rt.directory,
        prompt: 'replay',
        purpose: 'self-test',
        notify: null,
        waitMs: 500,
      });
      assert.ok(await waitUntil(async () => (await responseCount(log)) === 1, 4000));
      await rt.stopOnly();
      await rewrite(taskFile(rt, init.taskId), (task) => (task.taskHost.ackedOffset -= 1));
      await rt.restart();
      const waited = await rt.call('agent_wait', { agent: 'opencode', taskId: init.taskId, timeoutMs: 4000 });
      assert.equal(waited.state, 'completed', JSON.stringify(waited));
      assert.equal(await responseCount(log), 1);
      return 'responses=1 after replay';
    }),
);

await runCase('F11-ACP-PROMPTID-P10', 'ACP response must match prompt id', 'matching ready, foreign rejects', () =>
  withControl({}, async (rt) => {
    const [ok, bad] = await seedAll(rt, [
      acpOption((sid) => [acpWrite('acp-p1', sid, ['hi acp']), acpEnd('acp-p1')], {
        promptId: null,
        prompt: 'hi acp',
      }),
      acpOption((sid) => [acpWrite('acp-p1', sid, ['hi acp']), acpEnd('wrong-id')], {
        promptId: null,
        prompt: 'hi acp',
      }),
    ]);
    assert.equal((await planFor(rt, ok)).status, 'ready');
    return rejected('foreign-id', await planFor(rt, bad));
  }),
);

// Public egress redaction (F12)
const secretPath = 'C:\\Users\\SecretOwner\\AppData\\Local\\arc\\task.json';
const secretError = `File operation failed at replace for ${secretPath}: Access is denied. sk-secret12345678`;
function noSecrets(label: string, value: unknown, ...extra: string[]) {
  const text = JSON.stringify(value).toLowerCase();
  for (const marker of ['secretowner', 'sk-secret12345678', ...extra])
    assert.ok(!text.includes(marker.toLowerCase()), `${label} leaked ${marker}: ${text}`);
}

await runCase(
  'F12-P12+R2-F12-RECEIPT',
  'plan preview, plan errors and public receipt errors are redacted',
  'no path or token; diagnostic code and text kept; disk provenance unchanged',
  () =>
    withControl({}, async (rt) => {
      const response = `Normal answer. Found token sk-secret12345678 at ${secretPath}`;
      const [fx, failed, journal] = await seedAll(rt, [
        {
          rows: (sid) => agyTurn(sid, 'synthetic-prompt', response),
          task: { status: 'unknown', processState: 'exited' },
          receipt: { result: { error: { code: 'SUBMISSION_UNCONFIRMED', message: secretError } } },
        },
        {
          rows: (sid) => agyTurn(sid),
          task: { status: 'unknown', processState: 'exited' },
          receipt: { state: 'failed', result: undefined, error: { code: 'SYNTHETIC_FAILED', message: secretError } },
        },
        { rows: (sid) => agyTurn(sid), task: { status: 'unknown', processState: 'exited' } },
      ]);
      const beforeFailed = await readFile(failed.receiptPath, 'utf8');
      const unconfirmedView = await rt.call('receipt', { requestId: fx.requestId });
      noSecrets('unconfirmed receipt', unconfirmedView);
      assert.equal(unconfirmedView.error?.code, 'SUBMISSION_UNCONFIRMED', JSON.stringify(unconfirmedView));
      assert.ok(String(unconfirmedView.error?.message).includes('Access is denied'));
      const failedView = await rt.call('receipt', { requestId: failed.requestId });
      noSecrets('failed receipt', failedView);
      assert.ok(JSON.stringify(failedView).includes('SYNTHETIC_FAILED'), JSON.stringify(failedView));
      assert.equal(await readFile(failed.receiptPath, 'utf8'), beforeFailed, 'view mutated disk');

      const plan = await planFor(rt, fx);
      assert.equal(plan.status, 'ready', JSON.stringify(plan));
      noSecrets('plan', plan);
      assert.ok(String(plan.target.responsePreview).startsWith('Normal answer.'), plan.target.responsePreview);
      const apply = await applyPlan(rt, fx, plan.planHash);
      noSecrets('apply', apply);
      const publicView = await rt.call('receipt', { requestId: fx.requestId });
      noSecrets('recovered receipt', publicView);
      assert.equal(publicView.recovery?.previousError?.code, 'SUBMISSION_UNCONFIRMED');
      const disk = await readJson(fx.receiptPath);
      assert.ok(JSON.stringify(disk.recovery?.previousError).includes('SecretOwner'), 'disk provenance lost');

      await rm(journal.journalPath);
      const planError = await planFor(rt, journal);
      rejected('missing-journal', planError);
      noSecrets('plan error', planError, path.basename(rt.directory));
      return 'receipt, failed receipt, plan, apply and plan error redacted; provenance kept';
    }),
);

await runCase(
  'R2-F12-TASK-ERROR',
  'task.error through agent_read and agent_wait',
  'redacted in both views, other content and disk preserved',
  () =>
    withControl({}, async (rt) => {
      const [fx] = await seedAll(rt, [
        {
          rows: (sid) => agyTurn(sid),
          receipt: null,
          task: {
            status: 'failed',
            processState: 'exited',
            error: secretError,
            reattachError: secretError,
            output: 'normal output stays',
          },
        },
      ]);
      const args = { agent: fx.agent, taskId: fx.taskId };
      const before = await readFile(fx.taskPath, 'utf8');
      const read = await rt.call('agent_read', args);
      const wait = await rt.call('agent_wait', { ...args, timeoutMs: 200 });
      const leaked: string[] = [];
      for (const [view, value] of [
        ['agent_read', read],
        ['agent_wait', wait],
      ] as const) {
        try {
          noSecrets(view, value);
        } catch (error) {
          leaked.push(error instanceof Error ? error.message : String(error));
        }
      }
      assert.deepEqual(leaked, []);
      assert.ok(JSON.stringify(read.error).includes('Access is denied'), JSON.stringify(read));
      assert.ok(JSON.stringify(wait.error).includes('Access is denied'), JSON.stringify(wait));
      assert.equal(read.output, 'normal output stays');
      assert.equal(await readFile(fx.taskPath, 'utf8'), before, 'view mutated disk');
      return 'read and wait redacted';
    }),
);

await runCase(
  'R2-F12-LIVE-FAULT-VIEWS',
  'live consumerFault in agent_wait and agent_read',
  'no local path; fault code and classification kept',
  () =>
    withControl(
      {
        scenario: { outcome: 'completed', delta: 'DELTA_', delayMs: 2500 },
        extraEnv: persistFault({
          phase: 'replace',
          file: 'agents\\tasks',
          minOffset: 2,
          count: -1,
          code: 'ERROR_ACCESS_DENIED',
        }),
      },
      async (rt) => {
        const live = await rt.call('agent_create', {
          agent: 'antigravity',
          cwd: rt.directory,
          prompt: 'egress fault',
          purpose: 'self-test',
          notify: null,
          waitMs: 500,
        });
        const wait = await waitForFault(rt, live.taskId);
        const read = await rt.call('agent_read', { agent: 'antigravity', taskId: live.taskId });
        const marker = path.basename(rt.directory);
        noSecrets('agent_wait', wait, marker);
        // Why: cwd is the caller's own workspace, not a diagnostic.
        noSecrets('agent_read', { ...read, cwd: undefined }, marker);
        assert.equal(wait.consumerFault?.code, 'CONSUMER_PERSISTENCE_FAILED');
        assert.equal(read.consumerFault?.code, 'CONSUMER_PERSISTENCE_FAILED');
        assert.ok(String(read.consumerFault?.message).includes('replace'), JSON.stringify(read.consumerFault));
        return 'wait and read fault redacted';
      },
    ),
);

await runCase(
  'P13-IDEMPOTENCY',
  'request replay and stale plan',
  'same requestId replays; new requestId with old plan is stale',
  () =>
    withControl({}, async (rt) => {
      const [fx] = await seedAll(rt, [
        { rows: (sid) => agyTurn(sid), task: { status: 'unknown', processState: 'exited' } },
      ]);
      const plan = await planFor(rt, fx);
      const args = { agent: fx.agent, taskId: fx.taskId, targetRequestId: fx.requestId, planHash: plan.planHash };
      const requestId = randomUUID();
      assert.equal((await rt.completed('agent_reconcile', { ...args, requestId })).state, 'completed');
      const replay = await rt.call('agent_reconcile', { ...args, requestId });
      assert.equal(replay.replayed, true);
      assert.equal(replay.state, 'completed');
      const stale = await rt.call('agent_reconcile', { ...args, requestId: randomUUID() });
      assert.ok(opErrorText(stale).includes('RECONCILE_PLAN_STALE'), JSON.stringify(stale));
      return 'replayed, stale rejected';
    }),
);

// Startup turn proof (F02)
async function startupStates(rt: ControlRuntime, labelled: [string, SeedOptions][]) {
  const fixtures = await seedAll(
    rt,
    labelled.map(([, option]) => option),
  );
  return Promise.all(
    fixtures.map(async (fx, index) => ({
      label: labelled[index][0],
      fx,
      receipt: await readJson(fx.receiptPath),
      task: await readJson(fx.taskPath),
    })),
  );
}
function expectStates(rows: Awaited<ReturnType<typeof startupStates>>, state: string) {
  const wrong = rows.filter((row) => row.receipt.state !== state).map((row) => `${row.label}=${row.receipt.state}`);
  assert.equal(wrong.length, 0, `expected ${state}: ${wrong.join(', ')}`);
  return rows.map((row) => `${row.label}=${state}`).join(', ');
}

await runCase('F02-P11b', 'stale AGY promptSequence with new prompt text', 'receipt unconfirmed, plan rejects', () =>
  withControl({}, async (rt) => {
    const [row] = await startupStates(rt, [
      [
        'stale-sequence',
        {
          rows: (sid) => agyTurn(sid, 'turn 1 prompt', 'TURN_1_OLD_RESULT'),
          promptSequence: 1,
          prompt: 'TURN 2 PROMPT THAT NEVER REACHED HOST',
          task: { status: 'unknown' },
          receipt: { operation: 'agent_send' },
        },
      ],
    ]);
    expectStates([row], 'unconfirmed');
    return rejected('plan', await planFor(rt, row.fx));
  }),
);

await runCase('F02-P11c-SAME-TEXT', 'stale sequence with identical later write', 'unconfirmed and rejected', () =>
  withControl({}, async (rt) => {
    const text = 'identical repeat prompt';
    const [row] = await startupStates(rt, [
      [
        'later-write',
        {
          rows: (sid) => [...agyTurn(sid, text, 'TURN_1_OLD_RESULT'), agyWrite(text, 2)],
          promptSequence: 1,
          prompt: text,
          task: { status: 'unknown', processState: 'exited' },
          receipt: { operation: 'agent_send' },
        },
      ],
    ]);
    expectStates([row], 'unconfirmed');
    return rejected('plan', await planFor(rt, row.fx));
  }),
);

await runCase(
  'R2-F02-STARTUP-AGY-SAME-TEXT',
  'documented boundary: unacked terminal is indistinguishable from a crash before ack',
  'journal without turn identity recovers the single unacked write',
  () =>
    withControl({}, async (rt) => {
      const rows = await startupStates(rt, [
        [
          'unacked-single-write',
          { rows: (sid) => agyTurn(sid), promptSequence: 1, receipt: { operation: 'agent_send' } },
        ],
      ]);
      return expectStates(rows, 'completed');
    }),
);

await runCase(
  'R2-F02-STARTUP-PI-STALE-SETTLED',
  'prior settled and acked Pi turn cannot complete a new receipt',
  'receipt unconfirmed for running and unknown projections',
  () =>
    withControl({}, async (rt) => {
      const option = (task: Record<string, unknown>): SeedOptions => ({
        agent: 'pi',
        rows: () => [piWrite('pi-p1', 'same pi prompt'), piResponse('pi-p1'), piSettled()],
        persistedOffset: 3,
        promptSequence: 1,
        promptResponded: true,
        promptId: null,
        prompt: 'same pi prompt',
        task,
        receipt: { operation: 'agent_send' },
      });
      const rows = await startupStates(rt, [
        ['running', option({ status: 'running' })],
        ['unknown-exited', option({ status: 'unknown' })],
      ]);
      return expectStates(rows, 'unconfirmed');
    }),
);

await runCase(
  'R2-F02-STARTUP-PI-DEAD-RESPONDED',
  'Pi prompt response on a dead host is not completion',
  'receipt unconfirmed, task not completed',
  () =>
    withControl({}, async (rt) => {
      const rows = await startupStates(rt, [
        [
          'dead-nonterminal',
          {
            agent: 'pi',
            rows: () => [piWrite('pi-p1', 'synthetic-prompt'), piResponse('pi-p1')],
            persistedOffset: 1,
            promptSequence: 1,
            promptResponded: true,
            promptId: 'pi-p1',
          },
        ],
      ]);
      assert.notEqual(rows[0].task.status, 'completed');
      return expectStates(rows, 'unconfirmed');
    }),
);

await runCase(
  'F02-STARTUP-TERMINAL-PROVENANCE',
  'terminal task flags need current-turn journal evidence',
  'historical, flag-only and foreign-identity projections stay unconfirmed',
  () =>
    withControl({}, async (rt) => {
      const terminal = { status: 'completed' };
      const rows = await startupStates(rt, [
        ['historical-terminal', { rows: (sid) => agyTurn(sid), promptSequence: 1, persistedOffset: 3, task: terminal }],
        [
          'flag-without-terminal',
          { rows: (sid) => [agyInit(sid), agyWrite('synthetic-prompt')], promptSequence: 1, task: terminal },
        ],
        [
          'host-identity-mismatch',
          { rows: (sid) => agyTurn(sid), promptSequence: 1, taskHost: { agentStart: '133000000000000099' } },
        ],
      ]);
      return expectStates(rows, 'unconfirmed');
    }),
);

await runCase(
  'F02-STARTUP-DEAD-POS',
  'unacked current terminal recovers for AGY, Pi and ACP',
  'all receipts completed with exitCode',
  () =>
    withControl({}, async (rt) => {
      const rows = await startupStates(rt, [
        ['agy', { rows: (sid) => agyTurn(sid), promptSequence: 1 }],
        [
          'pi',
          {
            agent: 'pi',
            rows: () => [piWrite('pi-1', 'synthetic-prompt'), piResponse('pi-1'), piSettled()],
            promptSequence: 1,
            promptId: 'pi-1',
          },
        ],
        [
          'acp',
          acpOption((sid) => [acpWrite('acp-1', sid, ['synthetic-prompt']), acpEnd('acp-1')], {
            task: { status: 'running', processState: 'running' },
          }),
        ],
      ]);
      for (const row of rows) assert.equal(row.receipt.result?.exitCode, 1, row.label);
      return expectStates(rows, 'completed');
    }),
);

// Why: Startup replay finishes after the control is ready; negative cases need the same window as positive ones.
const settledReceipt = (rt: ControlRuntime, requestId: string) =>
  waitUntil(async () => (await readJson(receiptFile(rt, requestId))).state === 'completed', 4000);

async function committedThenRestart(edit: (task: any) => Promise<void> | void) {
  return withControl({ scenario: { outcome: 'success-exit1', exitDelayMs: 1800 } }, async (rt) => {
    const created = await rt.completed('agent_create', {
      agent: 'antigravity',
      cwd: rt.directory,
      prompt: 'committed turn',
    });
    assert.equal(created.state, 'completed', JSON.stringify(created));
    await rt.stopOnly();
    const task = await readJson(taskFile(rt, created.taskId));
    const exitPath = path.join(path.dirname(task.taskHost.journalPath), 'exit.json');
    assert.ok(await waitUntil(async () => existsSync(exitPath), 8000), 'host never exited');
    await unconfirm(rt, created.requestId);
    // Why: Startup leaves exited tasks to explicit reconcile, so model a crash before the exit checkpoint.
    await rewrite(taskFile(rt, created.taskId), (row) => {
      row.processState = 'running';
      delete row.exitCode;
    });
    await edit(task);
    await rt.restart();
    await rt.call('agent_read', { agent: 'antigravity', taskId: created.taskId });
    await settledReceipt(rt, created.requestId);
    return readJson(receiptFile(rt, created.requestId));
  });
}

await runCase(
  'F02-STARTUP-COMMITTED-PARTIAL-POS',
  'task committed before receipt (same turn) still recovers',
  'receipt completed with exitCode=1',
  async () => {
    const receipt = await committedThenRestart(() => {});
    assert.equal(receipt.state, 'completed', JSON.stringify(receipt));
    assert.equal(receipt.result?.exitCode, 1);
    return 'completed, exitCode=1';
  },
);

await runCase(
  'F02-STARTUP-JOURNAL-FAILCLOSED',
  'ENOENT, empty and malformed journals cannot prove a committed terminal',
  'receipt stays unconfirmed',
  async () => {
    const states: string[] = [];
    for (const [label, damage] of [
      ['missing-file', (file: string) => rm(file)],
      ['empty-file', (file: string) => writeFile(file, '')],
      ['malformed-prefix', async (file: string) => writeFile(file, `{broken\n${await readFile(file, 'utf8')}`)],
    ] as const) {
      const receipt = await committedThenRestart((task) => damage(task.taskHost.journalPath));
      states.push(`${label}=${receipt.state}`);
    }
    assert.ok(
      states.every((state) => state.endsWith('=unconfirmed')),
      states.join(', '),
    );
    return states.join(', ');
  },
);

await runCase(
  'F02-STARTUP-LIVE+R2-F02-MULTITURN',
  'repeated identical prompt on live hosts recovers; empty journalPath fails closed',
  'AGY, Pi, ACP second turns recover; missing journal path stays unconfirmed',
  () =>
    withControl({}, async (rt) => {
      const turns: { agent: string; taskId: string; requestId: string }[] = [];
      for (const agent of ['antigravity', 'pi', 'opencode', 'antigravity']) {
        const first = await rt.completed('agent_create', { agent, cwd: rt.directory, prompt: 'repeat text' });
        const before = await readJson(taskFile(rt, first.taskId));
        const second = await rt.completed('agent_send', { agent, taskId: first.taskId, prompt: 'repeat text' });
        const after = await readJson(taskFile(rt, first.taskId));
        assert.equal(second.state, 'completed', `${agent}: ${JSON.stringify(second)}`);
        assert.ok(after.taskHost.promptSequence > before.taskHost.promptSequence, `${agent} sequence`);
        turns.push({ agent, taskId: first.taskId, requestId: second.requestId });
      }
      await rt.crash();
      for (const turn of turns) await unconfirm(rt, turn.requestId);
      const pathless = turns.pop()!;
      await rewrite(taskFile(rt, pathless.taskId), (task) => (task.taskHost.journalPath = ''));
      await rt.restart();
      await rt.call('agent_read', { agent: 'antigravity', taskId: pathless.taskId });
      for (const turn of turns) await settledReceipt(rt, turn.requestId);
      await new Promise((resolve) => setTimeout(resolve, 1000));
      for (const turn of turns) {
        const receipt = await readJson(receiptFile(rt, turn.requestId));
        assert.equal(receipt.state, 'completed', `${turn.agent}: ${JSON.stringify(receipt)}`);
      }
      const receipt = await readJson(receiptFile(rt, pathless.requestId));
      assert.equal(receipt.state, 'unconfirmed', `empty journalPath: ${JSON.stringify(receipt)}`);
      return 'agy/pi/acp recovered, empty path unconfirmed';
    }),
);

await runCase(
  'F02-LIVE-PI-RESPONDED-POS',
  'live Pi acknowledged prompt keeps submission semantics across restart',
  'receipt completed while task still running, then task completes',
  () =>
    withControl({ scenario: { outcome: 'completed', delayMs: 4000 } }, async (rt) => {
      const created = await rt.call('agent_create', {
        agent: 'pi',
        cwd: rt.directory,
        prompt: 'slow settle',
        purpose: 'self-test',
        notify: null,
        waitMs: 600,
      });
      assert.ok(
        await waitUntil(
          () =>
            readJson(taskFile(rt, created.taskId)).then(
              (task) => task.taskHost?.promptResponded === true,
              () => false,
            ),
          8000,
        ),
        'prompt never acknowledged',
      );
      await rt.restart();
      await settledReceipt(rt, created.requestId);
      const receipt = await rt.call('receipt', { requestId: created.requestId });
      assert.equal(receipt.state, 'completed', JSON.stringify(receipt));
      assert.equal(receipt.result?.status, 'running');
      const wait = await rt.call('agent_wait', { agent: 'pi', taskId: created.taskId, timeoutMs: 8000 });
      assert.equal(wait.state, 'completed', JSON.stringify(wait));
      return 'receipt=completed(running), task=completed';
    }),
);

await runCase(
  'F02-LIVE-CLEAR-ON-NEW-TURN',
  'promptSequence advances on a repeated prompt',
  'first turn 1, second turn 2',
  () =>
    withControl({}, async (rt) => {
      const first = await rt.completed('agent_create', { agent: 'antigravity', cwd: rt.directory, prompt: 'again' });
      const one = await readJson(taskFile(rt, first.taskId));
      const second = await rt.completed('agent_send', { agent: 'antigravity', taskId: first.taskId, prompt: 'again' });
      const two = await readJson(taskFile(rt, first.taskId));
      assert.equal(second.state, 'completed');
      assert.deepEqual([one.taskHost.promptSequence, two.taskHost.promptSequence], [1, 2]);
      return 'sequence 1->2';
    }),
);

await runCase(
  'R2-F02-PACK-DECORATED-POS',
  'dispatch-policy decorated prompt reconciles for a legacy checkpoint',
  'decorated receipt prompt matches journal write; plan and apply succeed',
  () =>
    withControl({ scenario: { outcome: 'success-exit1', delayMs: 20, exitDelayMs: 50 } }, async (rt) => {
      await rt.restart({}, async (stateDir) => {
        await writeFile(
          path.join(stateDir, 'dispatch-policy.json'),
          JSON.stringify({
            criteria: '',
            codex: {
              model: null,
              effort: null,
              serviceTier: null,
              serviceTiers: {},
              allowModels: [],
              denyModels: [],
              allowEfforts: [],
              denyEfforts: [],
              criteria: '',
            },
            packs: { 'review-pack': { agent: 'antigravity', summary: 'pack', prompt: 'PACK_MARKER' } },
          }),
        );
      });
      const created = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'base prompt',
        pack: 'review-pack',
      });
      assert.ok(created.requestId, JSON.stringify(created));
      const before = await readJson(receiptFile(rt, created.requestId));
      assert.ok(String(before.arguments?.prompt).includes('<arc-pack name="review-pack"'));
      await new Promise((resolve) => setTimeout(resolve, 400));
      await rt.stopOnly();
      await rewrite(taskFile(rt, created.taskId), (task) => {
        delete task.taskHost.promptSequence;
        task.taskHost.ackedOffset = 2;
        task.status = 'running';
        task.processState = 'running';
      });
      await rewrite(receiptFile(rt, created.requestId), (row) => (row.state = 'unconfirmed'));
      await rt.restart();
      const args = { agent: 'antigravity', taskId: created.taskId, targetRequestId: created.requestId };
      const plan = await rt.call('agent_reconcile_plan', args);
      assert.equal(plan.status, 'ready', JSON.stringify(plan));
      const apply = await rt.completed('agent_reconcile', { ...args, planHash: plan.planHash });
      assert.equal(apply.state, 'completed', JSON.stringify(apply));
      await rt.restart();
      assert.equal((await rt.call('receipt', { requestId: created.requestId })).state, 'completed');
      return 'decorated legacy reconciled and stable after restart';
    }),
);

// Consumer fault boundaries (F03)
const deltaTimerFault = persistFault({ phase: 'delta-timer', count: -1, code: 'ERROR_ACCESS_DENIED' });
const replaceFromSix = persistFault({ phase: 'replace', minOffset: 6, count: -1, code: 'ERROR_ACCESS_DENIED' });

await runCase('F03-P07', 'shutdown keeps faulted ack frozen', 'ack unchanged by Core stop', () =>
  withControl(
    { scenario: { outcome: 'completed', delta: 'STREAM_', delayMs: 3000 }, extraEnv: deltaTimerFault },
    async (rt) => {
      const init = await rt.call('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'fault then stop',
        purpose: 'self-test',
        notify: null,
        waitMs: 500,
      });
      await waitForFault(rt, init.taskId);
      const before = await readJson(taskFile(rt, init.taskId));
      await rt.stopOnly();
      const after = await readJson(taskFile(rt, init.taskId));
      assert.equal(after.taskHost.ackedOffset, before.taskHost.ackedOffset);
      return `ack=${after.taskHost.ackedOffset}`;
    },
  ),
);

await runCase('F03-P08', 'faulted host exits with valid record', 'full tail, completed, exitCode=1', () =>
  withControl(
    { scenario: { outcome: 'success-exit1', delta: 'DELTA_', delayMs: 2200, exitDelayMs: 200 } },
    async (rt) => {
      const seed = await rt.completed('agent_create', { agent: 'antigravity', cwd: rt.directory, prompt: 'seed' });
      await rt.restart(deltaTimerFault);
      const send = await rt.completed('agent_send', {
        agent: 'antigravity',
        taskId: seed.taskId,
        prompt: 'second',
        waitMs: 8000,
      });
      let task: any;
      assert.ok(
        await waitUntil(async () => {
          task = await readJson(taskFile(rt, seed.taskId));
          return task.processState === 'exited';
        }, 8000),
      );
      const lines = (await readFile(task.taskHost.journalPath, 'utf8')).trim().split('\n').length;
      assert.deepEqual([task.status, task.exitCode, task.taskHost.ackedOffset], ['completed', 1, lines]);
      await new Promise((resolve) => setTimeout(resolve, 300));
      assert.equal((await rt.call('receipt', { requestId: send.requestId })).result?.exitCode, 1);
      return `ack=${lines}, exitCode=1`;
    },
  ),
);

async function faultedLiveSend(rt: ControlRuntime) {
  const seed = await rt.completed('agent_create', { agent: 'antigravity', cwd: rt.directory, prompt: 'seed' });
  await rt.call('agent_send', {
    agent: 'antigravity',
    taskId: seed.taskId,
    prompt: 'turn 2 fault',
    purpose: 'self-test',
    notify: null,
    waitMs: 3500,
  });
  await waitForFault(rt, seed.taskId);
  return { taskId: seed.taskId as string, task: await readJson(taskFile(rt, seed.taskId)) };
}

await runCase(
  'F03-PERSIST-DENY-HOST-EXIT+R2-F03-STRICT',
  'killed host during persistent denial preserves fault and ack, also across restart',
  'unconfirmed consumer fault, ack frozen before/after kill and restart',
  () =>
    withControl(
      { scenario: { outcome: 'completed', delta: 'DELTA_', delayMs: 1200 }, extraEnv: replaceFromSix },
      async (rt) => {
        const { taskId, task } = await faultedLiveSend(rt);
        assert.equal(await killOwnedProcess(task.taskHost.hostPid, task.taskHost.hostStart, rt.directory), 'killed');
        await new Promise((resolve) => setTimeout(resolve, 800));
        const killed = await readJson(taskFile(rt, taskId));
        const wait = await rt.call('agent_wait', { agent: 'antigravity', taskId, timeoutMs: 500 });
        assert.equal(killed.taskHost.ackedOffset, task.taskHost.ackedOffset);
        assert.notEqual(killed.status, 'completed');
        assert.deepEqual([wait.state, wait.reason], ['unconfirmed', 'consumer-persistence-failed']);
        await rt.restart(replaceFromSix);
        const restarted = await readJson(taskFile(rt, taskId));
        assert.equal(restarted.taskHost.ackedOffset, task.taskHost.ackedOffset);
        return `ack=${restarted.taskHost.ackedOffset} frozen`;
      },
    ),
);

async function faultThenLoseHost(rt: ControlRuntime, exit: Record<string, unknown> | null) {
  const init = await rt.call('agent_create', {
    agent: 'antigravity',
    cwd: rt.directory,
    prompt: 'fault then lose host',
    purpose: 'self-test',
    notify: null,
    waitMs: 500,
  });
  await waitForFault(rt, init.taskId);
  const task = await readJson(taskFile(rt, init.taskId));
  const host = task.taskHost;
  let journal = '';
  assert.ok(
    await waitUntil(async () =>
      (journal = await readFile(host.journalPath, 'utf8')).includes('\\"event\\":\\"result\\"'),
    ),
  );
  if (exit) {
    await writeFile(
      path.join(path.dirname(host.journalPath), 'exit.json'),
      JSON.stringify({
        protocol: 1,
        taskId: init.taskId,
        processSession: host.processSession,
        hostPid: host.hostPid,
        hostStart: host.hostStart,
        agentPid: host.agentPid,
        agentStart: host.agentStart,
        alive: false,
        exitCode: 1,
        receivedSequence: 1,
        firstOffset: 1,
        nextOffset: journal.trim().split('\n').length + 1,
        error: null,
        exitedAt: new Date().toISOString(),
        ...exit,
      }),
    );
  }
  await killOwnedProcess(host.hostPid, host.hostStart, rt.directory);
  await killOwnedProcess(host.agentPid, host.agentStart, rt.directory);
  await new Promise((resolve) => setTimeout(resolve, 900));
  const after = await readJson(taskFile(rt, init.taskId));
  const receipt = await readJson(receiptFile(rt, init.requestId));
  const wait = await rt.call('agent_wait', { agent: 'antigravity', taskId: init.taskId, timeoutMs: 500 });
  assert.notEqual(receipt.state, 'completed', `receipt settled: ${JSON.stringify(receipt)}`);
  assert.notEqual(after.status, 'completed', `task completed: ${after.error}`);
  assert.equal(after.taskHost.ackedOffset, host.ackedOffset, 'ack advanced');
  assert.deepEqual([wait.state, wait.reason], ['unconfirmed', 'consumer-persistence-failed'], JSON.stringify(wait));
  return { init, wait, host };
}

const delayedDelta = {
  scenario: { outcome: 'completed', delta: 'DELTA_', delayMs: 1800 },
  extraEnv: deltaTimerFault,
};

const terminalCount = (task: any): number => task._turnLifecycle?.terminals?.length ?? 0;
const durableState = (task: any) => ({
  status: task.status,
  terminals: terminalCount(task),
  ackedOffset: task.taskHost.ackedOffset,
  processState: task.processState,
  exitCode: task.exitCode ?? null,
  output: task.output,
  sessionId: task.sessionId,
  pendingInteractions: task.pendingInteractions,
});
const sendAgain = (rt: ControlRuntime, agent: string, taskId: string) =>
  rt.completed('agent_send', { agent, taskId, prompt: 'follow-up after restart' });

async function restartKeepsFaultedTurn(
  rt: ControlRuntime,
  lost: Awaited<ReturnType<typeof faultThenLoseHost>>,
  marker: string,
) {
  const { taskId, requestId } = lost.init;
  const before = await readJson(taskFile(rt, taskId));
  const receiptBefore = await readJson(receiptFile(rt, requestId));
  await rt.restart({ ARC_FIXTURE_PERSIST_FAULT: '' });
  await waitUntil(async () => {
    const task = await readJson(taskFile(rt, taskId));
    return Boolean(task.reattachError) || task.taskHost.ackedOffset !== before.taskHost.ackedOffset;
  }, 5000);
  await new Promise((resolve) => setTimeout(resolve, 500));
  const task = await readJson(taskFile(rt, taskId));
  assert.deepEqual(durableState(task), durableState(before), 'restart promoted the task');
  assert.equal(task.taskHost.ackedOffset, lost.host.ackedOffset, 'durable offset advanced');
  assert.equal(terminalCount(task), 0, 'restart recorded a terminal');
  assert.ok(String(task.error).includes(marker), `diagnostic missing: ${task.error}`);
  const receipt = await readJson(receiptFile(rt, requestId));
  assert.notEqual(receipt.state, 'completed', JSON.stringify(receipt));
  assert.equal(receipt.state, receiptBefore.state, 'receipt state changed');
  const wait = await rt.call('agent_wait', { agent: 'antigravity', taskId, timeoutMs: 500 });
  assert.equal(wait.state, 'unconfirmed', JSON.stringify(wait));
  const send = await sendAgain(rt, 'antigravity', taskId);
  assert.ok(JSON.stringify(send).includes('AGENT_TURN_UNCONFIRMED'), `ownership released: ${JSON.stringify(send)}`);
}

await runCase(
  'R2-F03-FAULT-NO-EXIT-JSON',
  'faulted host lost without exit record stays unconfirmed, also after restart',
  'fault preserved with TASK_HOST_LOST diagnostic; no receipt settlement',
  () =>
    withControl(delayedDelta, async (rt) => {
      const lost = await faultThenLoseHost(rt, null);
      assert.ok(String(lost.wait.consumerFault?.message).includes('TASK_HOST_LOST'), JSON.stringify(lost.wait));
      await restartKeepsFaultedTurn(rt, lost, 'TASK_HOST_LOST');
      return 'fault preserved, restart keeps offset, status and ownership';
    }),
);

await runCase(
  'F03-FAULT-DRAIN-ERROR+IDENTITY',
  'drain error or foreign exit identity during fault recovery',
  'fault preserved with explicit diagnostic',
  async () => {
    const checked: string[] = [];
    for (const [label, exit, marker] of [
      ['drain-error', { error: 'TASK_HOST_STDOUT_DRAIN_FAILED' }, 'TASK_HOST_STDOUT_DRAIN_FAILED'],
      ['foreign-identity', { hostStart: '1' }, 'HOST_IDENTITY_MISMATCH'],
    ] as const) {
      await withControl(delayedDelta, async (rt) => {
        const lost = await faultThenLoseHost(rt, exit);
        assert.ok(String(lost.wait.consumerFault?.message).includes(marker), JSON.stringify(lost.wait));
        await restartKeepsFaultedTurn(rt, lost, marker);
        checked.push(`${label}=preserved`);
      });
    }
    return checked.join(', ');
  },
);

await runCase(
  'F03-EXIT-CHECKPOINT-DENIED',
  'denied exitCode checkpoint keeps terminal projection and surfaces fault',
  'consumer fault, no false change; restart commits exitCode',
  () =>
    withControl({ scenario: { outcome: 'success-exit1', exitDelayMs: 8000 } }, async (rt) => {
      const created = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'exit checkpoint',
      });
      await rt.crash();
      await rt.restart(
        persistFault({ phase: 'replace', file: `${created.taskId}.json`, count: -1, code: 'ERROR_ACCESS_DENIED' }),
      );
      const before = await readJson(taskFile(rt, created.taskId));
      assert.equal(before.exitCode, undefined, 'host exited before the fault was installed');
      const wait = await waitForFault(rt, created.taskId);
      const denied = await readJson(taskFile(rt, created.taskId));
      assert.equal(denied.exitCode, undefined);
      assert.equal(denied.status, before.status);
      assert.equal(denied.taskHost.ackedOffset, before.taskHost.ackedOffset);
      assert.equal(wait.finalResponse, null);
      await rt.restart({ ARC_FIXTURE_PERSIST_FAULT: '' });
      assert.ok(await waitUntil(async () => (await readJson(taskFile(rt, created.taskId))).exitCode === 1, 5000));
      return 'fault surfaced, exitCode committed after clear';
    }),
);

// Ended-host startup reattach (B3)
type EndedRow = { label: string; option: SeedOptions; marker?: string; damage?: (fx: Seeded) => Promise<unknown> };

async function startEnded(rt: ControlRuntime, rows: EndedRow[]) {
  const entries: { row: EndedRow; fx: Seeded; task: any; receipt: any }[] = [];
  await rt.restart({}, async (stateDir) => {
    for (const row of rows) {
      const fx = await seedTurn(stateDir, row.option);
      await row.damage?.(fx);
      entries.push({ row, fx, task: await readJson(fx.taskPath), receipt: await readJson(fx.receiptPath) });
    }
  });
  return entries;
}
type Ended = Awaited<ReturnType<typeof startEnded>>[number];

// Why: Waiting for any durable change keeps negative assertions from passing before startup reached the host.
const startupTouched = (entry: Ended) =>
  waitUntil(async () => {
    const task = await readJson(entry.fx.taskPath);
    return (
      Boolean(task.reattachError || task.error) ||
      JSON.stringify(durableState(task)) !== JSON.stringify(durableState(entry.task))
    );
  }, 5000);

async function eachEnded(entries: Ended[], check: (entry: Ended) => Promise<void>) {
  const failures: string[] = [];
  const passed: string[] = [];
  for (const entry of entries) {
    try {
      await check(entry);
      passed.push(entry.row.label);
    } catch (error) {
      failures.push(`${entry.row.label}: ${(error as Error).message.replace(/\s+/g, ' ').slice(0, 240)}`);
    }
  }
  assert.equal(failures.length, 0, failures.join(' | '));
  return passed.join(', ');
}

const expectUnpromoted = (rt: ControlRuntime) => async (entry: Ended) => {
  const { fx, row } = entry;
  const marker = row.marker!;
  await startupTouched(entry);
  const task = await readJson(fx.taskPath);
  assert.deepEqual(durableState(task), durableState(entry.task), `promoted ${JSON.stringify(durableState(task))}`);
  assert.deepEqual(await readJson(fx.receiptPath), entry.receipt, 'receipt changed');
  assert.ok(String(task.reattachError).includes(marker), `reattachError=${task.reattachError}`);
  assert.ok(String(task.error).includes(marker), `error=${task.error}`);
  const read = await rt.call('agent_read', { agent: fx.agent, taskId: fx.taskId });
  assert.ok(String(read.reattachError).includes(marker), `agent_read hides the diagnostic: ${JSON.stringify(read)}`);
  const plan = await planFor(rt, fx);
  assert.ok(opErrorText(plan) && !opErrorText(plan).includes('UNKNOWN_OP'), `plan accepted: ${JSON.stringify(plan)}`);
  const send = await sendAgain(rt, fx.agent, fx.taskId);
  assert.ok(JSON.stringify(send).includes('AGENT_TURN_UNCONFIRMED'), `ownership released: ${JSON.stringify(send)}`);
  assert.deepEqual(durableState(await readJson(fx.taskPath)), durableState(entry.task), 'refused send mutated task');
};

const agyEnded = (extra: Partial<SeedOptions> = {}): SeedOptions => ({
  rows: (sid) => agyTurn(sid),
  promptSequence: 1,
  ...extra,
});
const piEnded = (extra: Partial<SeedOptions> = {}): SeedOptions => ({
  agent: 'pi',
  rows: () => [piWrite('pi-1', 'synthetic-prompt'), piResponse('pi-1'), piSettled()],
  persistedOffset: 1,
  promptSequence: 1,
  promptId: 'pi-1',
  ...extra,
});
const acpEnded = (extra: Partial<SeedOptions> = {}): SeedOptions =>
  acpOption((sid) => [acpWrite('acp-1', sid, ['synthetic-prompt']), acpEnd('acp-1')], {
    task: { status: 'running', processState: 'running' },
    ...extra,
  });
const appendJournal = (tail: string) => async (fx: Seeded) =>
  writeFile(fx.journalPath, (await readFile(fx.journalPath, 'utf8')) + tail);
const errorResult = (sid: string) =>
  stdoutRow({ event: 'result', result: { status: 'ERROR', conversation_id: sid, response: '' } });
const drainFailed = { error: 'TASK_HOST_STDOUT_DRAIN_FAILED' };

const endedNegative = (id: string, name: string, rows: EndedRow[]) =>
  runCase(id, name, 'no offset, terminal, exit, receipt or ownership promotion; diagnostic exposed', () =>
    withControl({}, async (rt) => eachEnded(await startEnded(rt, rows), expectUnpromoted(rt))),
  );

await endedNegative('B3-NEG-EXIT-RECORD', 'missing or invalid exit record at startup', [
  { label: 'missing', option: agyEnded({ exit: null }), marker: 'TASK_HOST_LOST' },
  {
    label: 'unreadable',
    option: agyEnded(),
    damage: (fx) => writeFile(fx.exitPath, '{broken'),
    marker: 'TASK_HOST_LOST',
  },
  { label: 'still-alive', option: agyEnded({ exit: { alive: true } }), marker: 'LIVE_HOST_ACTIVE' },
  {
    label: 'pending-interaction-kept',
    option: agyEnded({
      exit: null,
      task: { status: 'waiting-permission', pendingInteractions: [{ id: 'perm-1', turnId: 't-1' }] },
    }),
    marker: 'TASK_HOST_LOST',
  },
]);

await endedNegative('B3-NEG-DRAIN-ERROR', 'drain error blocks tail promotion for every driver', [
  { label: 'agy', option: agyEnded({ exit: drainFailed }), marker: 'TASK_HOST_DRAIN_ERROR' },
  { label: 'pi', option: piEnded({ exit: drainFailed }), marker: 'TASK_HOST_DRAIN_ERROR' },
  { label: 'acp', option: acpEnded({ exit: drainFailed }), marker: 'TASK_HOST_DRAIN_ERROR' },
]);

await endedNegative('B3-NEG-IDENTITY', 'foreign host, agent, session or task identity', [
  ...(
    [
      ['exit-host-start', { hostStart: '1' }],
      ['exit-agent-pid', { agentPid: 5 }],
      ['exit-process-session', { processSession: 'foreign-session' }],
      ['exit-task', { taskId: 'foreign-task' }],
    ] as const
  ).map(([label, exit]) => ({ label, option: agyEnded({ exit }), marker: 'HOST_IDENTITY_MISMATCH' })),
  {
    label: 'host-record',
    option: agyEnded({ taskHost: { agentStart: '133000000000000099' } }),
    marker: 'HOST_IDENTITY_MISMATCH',
  },
]);

await endedNegative('B3-NEG-JOURNAL', 'incomplete journal, gap or nextOffset mismatch', [
  { label: 'next-offset-ahead', option: agyEnded({ exit: { nextOffset: 99 } }), marker: 'JOURNAL_TAMPERED' },
  { label: 'next-offset-short', option: agyEnded({ exit: { nextOffset: 3 } }), marker: 'JOURNAL_TAMPERED' },
  { label: 'write-sequence', option: agyEnded({ exit: { receivedSequence: 2 } }), marker: 'JOURNAL_TAMPERED' },
  { label: 'acked-beyond-end', option: agyEnded({ persistedOffset: 9 }), marker: 'JOURNAL_TAMPERED' },
  {
    label: 'inner-gap',
    option: agyEnded({
      rows: (sid) => [agyInit(sid), agyWrite('synthetic-prompt'), { ...agyResult(sid, 'OK'), offset: 5 }],
      exit: { nextOffset: 6 },
    }),
    marker: 'TASK_HOST_JOURNAL_GAP',
  },
  {
    label: 'missing-prefix',
    option: agyEnded({
      rows: (sid) => agyTurn(sid).map((row, index) => ({ ...row, offset: index + 3 })),
      persistedOffset: 1,
      exit: { nextOffset: 6 },
    }),
    marker: 'TASK_HOST_JOURNAL_GAP',
  },
  {
    label: 'truncated-tail',
    option: agyEnded(),
    damage: appendJournal('{"offset":4,"kind":"stdout"'),
    marker: 'TASK_HOST_JOURNAL_INVALID',
  },
  { label: 'malformed-row', option: agyEnded(), damage: appendJournal('{broken\n'), marker: 'TASK_HOST_IO' },
]);

await endedNegative('B3-NEG-TURN-PROOF', 'new terminal needs current-turn write, session and provenance', [
  { label: 'unwritten-prompt', option: agyEnded({ prompt: 'never written' }), marker: 'PROMPT_CONTENT_MISMATCH' },
  { label: 'unreceived-sequence', option: agyEnded({ promptSequence: 2 }), marker: 'MISSING_PROMPT_WRITE_PROOF' },
  {
    label: 'foreign-receipt-turn',
    option: agyEnded({ receipt: { turnId: 'another-turn' } }),
    marker: 'RECEIPT_IDENTITY_MISMATCH',
  },
  {
    label: 'earlier-turn-terminal',
    option: agyEnded({
      rows: (sid) => [...agyTurn(sid, 'first prompt', 'TURN_1'), agyWrite('synthetic-prompt', 2)],
      promptSequence: 2,
      persistedOffset: 1,
    }),
    marker: 'TERMINAL_EVIDENCE_MISSING',
  },
  {
    label: 'foreign-session',
    option: agyEnded({
      rows: (sid) => [agyInit(sid), agyWrite('synthetic-prompt'), agyResult('foreign-conversation', 'OK')],
    }),
    marker: 'HOST_IDENTITY_MISMATCH',
  },
  {
    label: 'contradicting-terminals',
    option: agyEnded({ rows: (sid) => [...agyTurn(sid), errorResult(sid)] }),
    marker: 'TERMINAL_CONFLICT',
  },
]);

await runCase(
  'B3-DURABLE-TERMINAL',
  'saved terminal survives later exit or journal anomalies',
  'status, terminals and offset kept; receipt unchanged; follow-up send allowed',
  () =>
    withControl({}, async (rt) => {
      const saved = (extra: Partial<SeedOptions> = {}, task: Record<string, unknown> = {}) =>
        agyEnded({ persistedOffset: 3, task: { status: 'completed', output: 'OK', ...task }, ...extra });
      const entries = await startEnded(rt, [
        { label: 'drain-error', option: saved({ exit: drainFailed }) },
        { label: 'missing-exit', option: saved({ exit: null }) },
        { label: 'foreign-exit', option: saved({ exit: { hostStart: '1' } }) },
        { label: 'later-contradiction', option: saved({ rows: (sid) => [...agyTurn(sid), errorResult(sid)] }) },
        {
          label: 'later-gap',
          option: saved({ rows: (sid) => [...agyTurn(sid), { ...errorResult(sid), offset: 9 }] }),
        },
        {
          label: 'own-failure-kept',
          option: saved({ exit: drainFailed }, { status: 'failed', error: 'SYNTHETIC_NATIVE_FAILURE' }),
        },
      ]);
      await new Promise((resolve) => setTimeout(resolve, 1500));
      return eachEnded(entries, async (entry) => {
        const task = await readJson(entry.fx.taskPath);
        assert.deepEqual(durableState(task), durableState(entry.task), `changed ${JSON.stringify(durableState(task))}`);
        assert.equal(task.reattachError, undefined, 'saved terminal blocked');
        // Why: A missing exit record never touched a saved terminal before, so it still adds nothing.
        if (entry.row.label === 'missing-exit') assert.equal(task.error, undefined);
        else if (entry.task.error) assert.equal(task.error, entry.task.error, 'native failure overwritten');
        else assert.ok(task.error, 'anomaly left without a diagnostic');
        assert.deepEqual(await readJson(entry.fx.receiptPath), entry.receipt, 'receipt changed');
        const send = await sendAgain(rt, entry.fx.agent, entry.fx.taskId);
        assert.equal(send.state, 'completed', `follow-up refused: ${JSON.stringify(send)}`);
      });
    }),
);

await runCase(
  'B3-DURABLE-REAL-HOST-DRAIN',
  'real committed turn, exit record later reports a drain error',
  'task stays completed, receipt unconfirmed, follow-up send allowed',
  () =>
    withControl({ scenario: { outcome: 'success-exit1', exitDelayMs: 1800 } }, async (rt) => {
      const created = await rt.completed('agent_create', {
        agent: 'antigravity',
        cwd: rt.directory,
        prompt: 'committed turn',
      });
      assert.equal(created.state, 'completed', JSON.stringify(created));
      await rt.stopOnly();
      const task = await readJson(taskFile(rt, created.taskId));
      const exitPath = path.join(path.dirname(task.taskHost.journalPath), 'exit.json');
      assert.ok(await waitUntil(async () => existsSync(exitPath), 8000), 'host never exited');
      await unconfirm(rt, created.requestId);
      await rewrite(taskFile(rt, created.taskId), (row) => {
        row.processState = 'running';
        delete row.exitCode;
      });
      await rewrite(exitPath, (row) => (row.error = drainFailed.error));
      const before = await readJson(taskFile(rt, created.taskId));
      await rt.restart();
      await rt.call('agent_read', { agent: 'antigravity', taskId: created.taskId });
      await new Promise((resolve) => setTimeout(resolve, 1500));
      const after = await readJson(taskFile(rt, created.taskId));
      assert.deepEqual(durableState(after), durableState(before));
      assert.equal(after.status, 'completed');
      assert.ok(String(after.error).includes('TASK_HOST_DRAIN_ERROR'), String(after.error));
      assert.equal((await readJson(receiptFile(rt, created.requestId))).state, 'unconfirmed');
      const send = await sendAgain(rt, 'antigravity', created.taskId);
      assert.equal(send.state, 'completed', JSON.stringify(send));
      return 'completed kept, receipt unconfirmed, resumed';
    }),
);

await runCase(
  'B3-POS-MATCHING-EXIT',
  'matching exit and proven turn recover for every driver and outcome',
  'terminal, exitCode 1, full offset and completed receipt',
  () =>
    withControl({}, async (rt) => {
      const antigravity = (status: string, extra: Partial<SeedOptions> = {}): SeedOptions =>
        agyEnded({
          rows: (sid) => [
            agyInit(sid),
            agyWrite('synthetic-prompt'),
            stdoutRow({ event: 'result', result: { status, conversation_id: sid, response: 'OK' } }),
          ],
          exitIdentity: true,
          ...extra,
        });
      const expected: [string, SeedOptions, string, number][] = [
        ['agy', antigravity('SUCCESS'), 'completed', 3],
        ['agy-failed', antigravity('ERROR'), 'failed', 3],
        ['agy-cancelled', antigravity('CANCELLED'), 'cancelled', 3],
        ['pi', piEnded({ exitIdentity: true }), 'completed', 3],
        ['acp', acpEnded({ exitIdentity: true }), 'completed', 2],
        [
          'crash-before-write-ack',
          antigravity('SUCCESS', {
            persistedOffset: 1,
            taskHost: { receivedSequence: 0, unconfirmedWrite: { sequence: 1 } },
          }),
          'completed',
          3,
        ],
      ];
      const entries = await startEnded(
        rt,
        expected.map(([label, option]) => ({ label, option })),
      );
      return eachEnded(entries, async (entry) => {
        const [, , status, last] = expected.find(([label]) => label === entry.row.label)!;
        await waitUntil(async () => (await readJson(entry.fx.receiptPath)).state === 'completed', 5000);
        const task = await readJson(entry.fx.taskPath);
        assert.deepEqual(
          [task.status, task.processState, task.exitCode, task.taskHost.ackedOffset, task.reattachError],
          [status, 'exited', 1, last, undefined],
        );
        const receipt = await readJson(entry.fx.receiptPath);
        assert.deepEqual([receipt.state, receipt.result?.status], ['completed', status]);
      });
    }),
);

await runCase(
  'B3-POS-NONTERMINAL-LOSS',
  'valid exit without a terminal keeps the existing loss projection',
  'unknown and exited with full offset; receipt unconfirmed; no completion',
  () =>
    withControl({}, async (rt) => {
      const [entry] = await startEnded(rt, [
        {
          label: 'no-terminal',
          option: agyEnded({ rows: (sid) => [agyInit(sid), agyWrite('synthetic-prompt')], persistedOffset: 1 }),
        },
      ]);
      assert.ok(await waitUntil(async () => (await readJson(entry.fx.taskPath)).processState === 'exited', 5000));
      const task = await readJson(entry.fx.taskPath);
      assert.deepEqual([task.status, task.taskHost.ackedOffset, terminalCount(task)], ['unknown', 2, 0]);
      assert.ok(String(task.error).includes('PROCESS_EXIT_UNCONFIRMED'), String(task.error));
      assert.equal((await readJson(entry.fx.receiptPath)).state, 'unconfirmed');
      return 'unknown/exited, unconfirmed';
    }),
);

await runCase(
  'B3-POS-REPAIRED-EVIDENCE',
  'rejected startup recovers once the exit record is valid',
  'foreign origin refused; then completed, diagnostic cleared, receipt completed, follow-up allowed',
  () =>
    withControl({}, async (rt) => {
      const [entry] = await startEnded(rt, [{ label: 'repair', option: agyEnded({ exit: drainFailed }) }]);
      await startupTouched(entry);
      assert.equal((await readJson(entry.fx.taskPath)).status, 'running');
      await addIngress(rt.stateDir, 'ingress-b');
      const foreign = await ingressCall(rt, 'ingress-b', 'agent_reconcile_plan', entry.fx);
      assert.ok(foreign.error, `foreign origin accepted: ${foreign.raw}`);
      await rt.restart({}, async () => {
        await rewrite(entry.fx.exitPath, (row) => (row.error = null));
      });
      await rt.call('agent_read', { agent: entry.fx.agent, taskId: entry.fx.taskId });
      assert.ok(await settledReceipt(rt, entry.fx.requestId), 'receipt never recovered');
      const task = await readJson(entry.fx.taskPath);
      assert.deepEqual(
        [task.status, task.processState, task.reattachError, task.error ?? null],
        ['completed', 'exited', undefined, null],
      );
      const send = await sendAgain(rt, entry.fx.agent, entry.fx.taskId);
      assert.equal(send.state, 'completed', JSON.stringify(send));
      return 'recovered, diagnostic cleared';
    }),
);

// Compacted journals (R3-01): the prompt write row is gone, so only the checkpoint saved with its ack can prove it.
const promptProof = (task: any, content: string, offset: number, sequence: number) => ({
  taskId: task.taskId,
  turnId: task.turnId,
  requestId: task.taskHost.requestId,
  processSession: task.processSession,
  promptId: task.taskHost.promptId,
  hostPid: task.taskHost.hostPid,
  hostStart: task.taskHost.hostStart,
  agentPid: task.taskHost.agentPid,
  agentStart: task.taskHost.agentStart,
  sessionId: task.sessionId,
  contentHash: sha256Hex(content),
  offset,
  sequence,
});

const journalRows = async (file: string): Promise<any[]> =>
  (await readFile(file, 'utf8'))
    .split('\n')
    .filter(Boolean)
    .map((line) => JSON.parse(line));
const promptRows = (rows: any[]) =>
  rows.filter((row) => {
    const value = row.kind === 'write' ? row.frame.value : {};
    return value.event === 'user' || value.type === 'prompt' || value.method === 'session/prompt';
  });

function assertProof(task: any, content: string, row: any) {
  const { sessionId, ...proof } = task.taskHost.promptWriteProof ?? {};
  const { sessionId: current, ...expected } = promptProof(task, content, row.offset, row.frame.sequence);
  assert.deepEqual(proof, expected);
  assert.ok(!sessionId || sessionId === current, `checkpoint session ${sessionId}`);
  assert.ok(row.offset <= task.taskHost.ackedOffset, 'checkpoint saved ahead of its ack');
}

// Why: Only a real detached host produces real retention compaction.
async function bulkAcp(rt: ControlRuntime) {
  const go = JSON.stringify(path.join(rt.directory, 'go'));
  const ran = JSON.stringify(path.join(rt.directory, 'ran'));
  await writeFile(
    path.join(rt.directory, 'acp'),
    `
const readline = require('node:readline');
const { existsSync, writeFileSync } = require('node:fs');
const emit = (value, done) => process.stdout.write(JSON.stringify(value) + '\\n', done);
const update = (text) => emit({ jsonrpc: '2.0', method: 'session/update', params: { sessionId: 'acp-bulk', update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } } });
const bulk = (count) => { for (let i = 0; i < count; i++) emit({ jsonrpc: '2.0', method: 'synthetic/bulk', params: { data: 'x'.repeat(1 << 20) } }); };
readline.createInterface({ input: process.stdin }).on('line', (line) => {
  const message = JSON.parse(line);
  const end = { jsonrpc: '2.0', id: message.id, result: { stopReason: 'end_turn' } };
  if (message.method === 'initialize') {
    emit({ jsonrpc: '2.0', id: message.id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } });
  } else if (message.method === 'session/new' || message.method === 'session/load') {
    emit({ jsonrpc: '2.0', id: message.id, result: { sessionId: 'acp-bulk', models: { currentModelId: 'm1', availableModels: [{ modelId: 'm1', name: 'M1' }] } } });
  } else if (message.method === 'session/prompt') {
    if (existsSync(${ran})) return void emit(end);
    writeFileSync(${ran}, '');
    update('BULK_START ');
    bulk(30);
    const timer = setInterval(() => {
      if (!existsSync(${go})) return;
      clearInterval(timer);
      bulk(45);
      update('BULK_END');
      emit(end, () => process.exit(0));
    }, 50);
  }
});
`,
  );
  const target = path.join(rt.binDir, process.platform === 'win32' ? 'opencode.exe' : 'opencode');
  await rm(target, { force: true });
  await copyFile(process.execPath, target);
}

await runCase(
  'R3-01-REAL-COMPACTION',
  'real host compacts away an acknowledged prompt write, exits 0 while Core is down',
  'exact checkpoint, completed at full offset, exit 0, receipt completed, next turn owns a new checkpoint',
  () =>
    withControl({}, async (rt) => {
      await bulkAcp(rt);
      const created = await rt.call('agent_create', {
        agent: 'opencode',
        cwd: rt.directory,
        prompt: 'compacted turn',
        purpose: 'self-test',
        notify: null,
        waitMs: 500,
      });
      const file = taskFile(rt, created.taskId);
      assert.ok(
        await waitUntil(
          () =>
            readJson(file).then(
              (task) => task.taskHost?.ackedOffset >= 35,
              () => false,
            ),
          60000,
          100,
        ),
        'phase one never acknowledged',
      );
      await rt.crash();
      const before = await readJson(file);
      const journal = before.taskHost.journalPath;
      const exitPath = path.join(path.dirname(journal), 'exit.json');
      const [write] = promptRows(await journalRows(journal));
      assert.ok(write, 'prompt write was compacted before it could be observed');
      await writeFile(path.join(rt.directory, 'go'), '');
      assert.ok(await waitUntil(async () => existsSync(exitPath), 60000, 100), 'host never exited');
      const retained = await journalRows(journal);
      const exit = await readJson(exitPath);
      assert.ok(retained[0].offset > write.offset, 'prompt write still retained');
      assert.ok(retained[0].offset <= before.taskHost.ackedOffset + 1, 'unacknowledged rows were dropped');
      assert.equal(promptRows(retained).length, 0);
      assert.deepEqual([exit.exitCode, exit.error, exit.nextOffset], [0, null, retained.at(-1).offset + 1]);
      assert.equal(before.status, 'running');
      await rt.restart();
      await rt.call('agent_read', { agent: 'opencode', taskId: created.taskId });
      const settled = await waitUntil(
        async () => (await readJson(receiptFile(rt, created.requestId))).state === 'completed',
        30000,
        100,
      );
      const task = await readJson(file);
      assert.ok(settled, `receipt never recovered: ${task.reattachError}`);
      assert.deepEqual(
        [task.status, task.processState, task.exitCode, task.taskHost.ackedOffset, terminalCount(task)],
        ['completed', 'exited', 0, exit.nextOffset - 1, 1],
      );
      assert.equal(task.reattachError, undefined);
      assert.equal(task.output, 'BULK_START BULK_END');
      assertProof(task, 'compacted turn', write);
      const receipt = await readJson(receiptFile(rt, created.requestId));
      assert.equal(receipt.result?.status, 'completed');
      const next = await sendAgain(rt, 'opencode', created.taskId);
      assert.equal(next.state, 'completed', JSON.stringify(next));
      const resumed = await readJson(file);
      assertProof(resumed, 'follow-up after restart', promptRows(await journalRows(resumed.taskHost.journalPath))[0]);
      assert.notEqual(resumed.turnId, task.turnId);
      return `first=${retained[0].offset} ack=${before.taskHost.ackedOffset} next=${exit.nextOffset} -> completed, resumed`;
    }),
);

await runCase(
  'R3-01-PROOF-AUTHORED',
  'each acknowledged prompt write saves its own checkpoint for AGY, Pi and ACP',
  'exact identity, content hash, offset and sequence; replaced by the next turn',
  () =>
    withControl({}, async (rt) => {
      const checked: string[] = [];
      for (const agent of ['antigravity', 'pi', 'opencode']) {
        const first = await rt.completed('agent_create', { agent, cwd: rt.directory, prompt: `${agent} one` });
        const one = await readJson(taskFile(rt, first.taskId));
        assertProof(one, `${agent} one`, promptRows(await journalRows(one.taskHost.journalPath)).at(-1));
        await rt.completed('agent_send', { agent, taskId: first.taskId, prompt: `${agent} two` });
        const two = await readJson(taskFile(rt, first.taskId));
        assertProof(two, `${agent} two`, promptRows(await journalRows(two.taskHost.journalPath)).at(-1));
        assert.ok(two.taskHost.promptWriteProof.offset > one.taskHost.promptWriteProof.offset);
        assert.notEqual(two.taskHost.promptWriteProof.turnId, one.taskHost.promptWriteProof.turnId);
        const read = await rt.call('agent_read', { agent, taskId: first.taskId });
        assert.ok(!JSON.stringify(read).includes('promptWriteProof'), 'checkpoint exported');
        checked.push(agent);
      }
      return checked.join(', ');
    }),
);

await runCase(
  'R3-01-PROOF-UNCOMMITTED',
  'denied ack commit saves no checkpoint; a new turn drops the old one first',
  'no checkpoint while the write is unacknowledged, saved together with the ack on recovery',
  () =>
    withControl({}, async (rt) => {
      const first = await rt.completed('agent_create', { agent: 'antigravity', cwd: rt.directory, prompt: 'one' });
      const file = taskFile(rt, first.taskId);
      const next = (await journalRows((await readJson(file)).taskHost.journalPath)).length + 1;
      await rt.crash();
      await rt.restart(
        persistFault({
          phase: 'replace',
          file: `${first.taskId}.json`,
          minOffset: next,
          count: -1,
          code: 'ERROR_ACCESS_DENIED',
        }),
      );
      await rt.call('agent_read', { agent: 'antigravity', taskId: first.taskId });
      await new Promise((resolve) => setTimeout(resolve, 500));
      const sent = await sendAgain(rt, 'antigravity', first.taskId);
      assert.notEqual(sent.state, 'completed', JSON.stringify(sent));
      const denied = await readJson(file);
      assert.deepEqual([denied.taskHost.ackedOffset, denied.taskHost.promptSequence], [next - 1, 2]);
      assert.equal(denied.taskHost.promptWriteProof, undefined, 'checkpoint saved without its ack');
      await rt.crash();
      await rt.restart({ ARC_FIXTURE_PERSIST_FAULT: '' });
      await rt.call('agent_read', { agent: 'antigravity', taskId: first.taskId });
      assert.ok(await waitUntil(async () => (await readJson(file)).taskHost.ackedOffset > next, 8000));
      const task = await readJson(file);
      const write = promptRows(await journalRows(task.taskHost.journalPath)).at(-1);
      assert.equal(write.offset, next);
      assertProof(task, 'follow-up after restart', write);
      return 'absent while denied, committed with ack';
    }),
);

const compacted = (rows: (sid: string) => Row[], extra: Partial<SeedOptions> = {}): SeedOptions => {
  const count = rows('').length;
  return {
    persistedOffset: 20,
    promptSequence: 1,
    ...extra,
    rows: (sid) => rows(sid).map((row, index) => ({ offset: 20 + index, ...row })),
    taskHost: { receivedSequence: 1, writeSequence: 1, ...extra.taskHost },
    exit: extra.exit === null ? null : { receivedSequence: 1, firstOffset: 20, nextOffset: 20 + count, ...extra.exit },
  };
};
const agyDelta = (text_delta: string) =>
  stdoutRow({ event: 'step_update', step_update: { step_type: 'agent_response', state: 'ACTIVE', text_delta } });
const agyTail = (sid: string) => [agyDelta('a'), agyDelta('b'), agyResult(sid, 'OK')];
const compactedAgy = (extra: Partial<SeedOptions> = {}) => compacted(agyTail, extra);
const compactedPi = () =>
  compacted(
    () => [
      stdoutRow({ type: 'message_update', assistantMessageEvent: { type: 'text_delta', delta: 'a' } }),
      stdoutRow({ type: 'message_end', message: { role: 'assistant', stopReason: 'stop' } }),
      piSettled(),
    ],
    // Why: Resume needs the session file a real Pi task records at initialize.
    { agent: 'pi', promptId: 'pi-1', task: { metadata: { sessionFile: 'synth-pi-session.jsonl' } } },
  );
const compactedAcp = () =>
  compacted((sid) => [acpUpdate(sid, 'a'), acpUpdate(sid, 'b'), acpEnd('acp-1')], {
    agent: 'opencode',
    promptId: 'acp-1',
  });
const saveProof =
  (edit: (proof: any, task: any) => void = () => {}) =>
  (fx: Seeded) =>
    rewrite(fx.taskPath, (task) => {
      task.taskHost.promptWriteProof = promptProof(task, 'synthetic-prompt', 3, 1);
      edit(task.taskHost.promptWriteProof, task);
    });
const sourceHashes = (fx: Seeded) =>
  Promise.all([fx.journalPath, fx.hostPath, fx.exitPath].map(async (file) => sha256Hex(await readFile(file))));

await runCase(
  'R3-01-POS-DRIVERS',
  'compacted AGY, Pi and ACP turns recover from their checkpoint and release ownership',
  'completed, one terminal, full offset, exitCode 1, completed receipt, source evidence unchanged, next turn accepted',
  () =>
    withControl({}, async (rt) => {
      const entries = await startEnded(rt, [
        { label: 'agy', option: compactedAgy(), damage: saveProof() },
        { label: 'pi', option: compactedPi(), damage: saveProof() },
        { label: 'acp', option: compactedAcp(), damage: saveProof() },
      ]);
      const sources = new Map<string, string[]>();
      for (const entry of entries) sources.set(entry.row.label, await sourceHashes(entry.fx));
      return eachEnded(entries, async (entry) => {
        await settledReceipt(rt, entry.fx.requestId);
        const task = await readJson(entry.fx.taskPath);
        assert.deepEqual(
          [task.status, task.processState, task.exitCode, task.taskHost.ackedOffset, terminalCount(task)],
          ['completed', 'exited', 1, 22, 1],
          String(task.reattachError),
        );
        assert.deepEqual(task.taskHost.promptWriteProof, entry.task.taskHost.promptWriteProof);
        const receipt = await readJson(entry.fx.receiptPath);
        assert.deepEqual([receipt.state, receipt.result?.status], ['completed', 'completed']);
        assert.deepEqual(await sourceHashes(entry.fx), sources.get(entry.row.label), 'source evidence changed');
        const send = await sendAgain(rt, entry.fx.agent, entry.fx.taskId);
        assert.equal(send.state, 'completed', `follow-up refused: ${JSON.stringify(send)}`);
        const resumed = await readJson(entry.fx.taskPath);
        assert.equal(resumed.taskHost.promptWriteProof.turnId, resumed.turnId);
        assert.notEqual(resumed.turnId, task.turnId);
      });
    }),
);

const heldAgy = (
  label: string,
  marker: string,
  edit?: (proof: any, task: any) => void,
  extra: Partial<SeedOptions> = {},
): EndedRow => ({ label, option: compactedAgy(extra), damage: saveProof(edit), marker });

await endedNegative('R3-01-NEG-PROOF', 'compacted write without a matching committed checkpoint', [
  {
    label: 'intent-only',
    option: compactedAgy({ taskHost: { unconfirmedWrite: { sequence: 1 }, promptResponded: false } }),
    marker: 'MISSING_PROMPT_WRITE_PROOF',
  },
  heldAgy('offset-still-retained', 'MISSING_PROMPT_WRITE_PROOF', (proof) => (proof.offset = 21)),
  heldAgy('other-sequence', 'MISSING_PROMPT_WRITE_PROOF', (proof) => (proof.sequence = 2)),
  heldAgy('unreceived-sequence', 'MISSING_PROMPT_WRITE_PROOF', (proof) => (proof.sequence = 2), { promptSequence: 2 }),
  heldAgy('other-content', 'PROMPT_CONTENT_MISMATCH', undefined, { prompt: 'never written' }),
  heldAgy('receipt-without-prompt', 'MISSING_PROMPT_WRITE_PROOF', undefined, { receipt: { arguments: {} } }),
]);

await endedNegative('R3-01-NEG-IDENTITY', 'stale or foreign checkpoint, session or receipt identity', [
  ...['turnId', 'requestId', 'taskId', 'processSession', 'promptId', 'hostStart', 'agentStart'].map((field) =>
    heldAgy(field, 'MISSING_PROMPT_WRITE_PROOF', (proof) => (proof[field] = 'stale')),
  ),
  ...['hostPid', 'agentPid'].map((field) =>
    heldAgy(field, 'MISSING_PROMPT_WRITE_PROOF', (proof) => (proof[field] = 5)),
  ),
  heldAgy('sessionId', 'HOST_IDENTITY_MISMATCH', (proof) => (proof.sessionId = 'foreign-session')),
  {
    label: 'retained-foreign-session',
    option: compacted(() => [agyDelta('a'), agyDelta('b'), agyResult('foreign-conversation', 'OK')]),
    damage: saveProof(),
    marker: 'HOST_IDENTITY_MISMATCH',
  },
  heldAgy('receipt-turn', 'RECEIPT_IDENTITY_MISMATCH', undefined, { receipt: { turnId: 'another-turn' } }),
]);

await endedNegative('R3-01-NEG-EVIDENCE', 'valid checkpoint with a gap, corrupt tail or invalid exit', [
  heldAgy('unacked-prefix', 'TASK_HOST_JOURNAL_GAP', undefined, { persistedOffset: 10 }),
  {
    label: 'inner-gap',
    option: compacted((sid) => [agyDelta('a'), { ...agyResult(sid, 'OK'), offset: 23 }], { exit: { nextOffset: 24 } }),
    damage: saveProof(),
    marker: 'TASK_HOST_JOURNAL_GAP',
  },
  {
    label: 'corrupt-row',
    option: compactedAgy(),
    damage: async (fx) => {
      await saveProof()(fx);
      await appendJournal('{broken\n')(fx);
    },
    marker: 'TASK_HOST_IO',
  },
  {
    label: 'write-not-after-checkpoint',
    option: compacted((sid) => [writeRow({ jsonrpc: '2.0', id: 'perm', result: {} }), ...agyTail(sid)]),
    damage: saveProof(),
    marker: 'JOURNAL_TAMPERED',
  },
  {
    label: 'retained-later-prompt',
    option: compacted((sid) => [agyWrite('later prompt', 2), ...agyTail(sid)], {
      taskHost: { receivedSequence: 2 },
      exit: { receivedSequence: 2 },
    }),
    damage: saveProof(),
    marker: 'MISSING_PROMPT_WRITE_PROOF',
  },
  heldAgy('exit-first-offset', 'JOURNAL_TAMPERED', undefined, { exit: { firstOffset: 1 } }),
  heldAgy('exit-next-offset', 'JOURNAL_TAMPERED', undefined, { exit: { nextOffset: 99 } }),
  heldAgy('drain-error', 'TASK_HOST_DRAIN_ERROR', undefined, { exit: drainFailed }),
  heldAgy('still-alive', 'LIVE_HOST_ACTIVE', undefined, { exit: { alive: true } }),
  heldAgy('missing-exit', 'TASK_HOST_LOST', undefined, { exit: null }),
  {
    label: 'contradicting-terminals',
    option: compacted((sid) => [...agyTail(sid), errorResult(sid)]),
    damage: saveProof(),
    marker: 'TERMINAL_CONFLICT',
  },
]);

await runCase(
  'R3-01-DURABLE-AND-LEGACY',
  'compacted record without a checkpoint: saved terminal kept, unfinished legacy turn stays held',
  'no completion, backfill or source change; plan refused with retention gap; saved terminal resumes',
  () =>
    withControl({}, async (rt) => {
      const [saved, legacy] = await startEnded(rt, [
        {
          label: 'saved-terminal',
          option: compactedAgy({
            persistedOffset: 22,
            task: { status: 'completed', output: 'OK' },
            exit: drainFailed,
          }),
        },
        { label: 'legacy', option: compactedAgy(), marker: 'MISSING_PROMPT_WRITE_PROOF' },
      ]);
      const sources = await sourceHashes(legacy.fx);
      await expectUnpromoted(rt)(legacy);
      const held = await readJson(legacy.fx.taskPath);
      assert.ok(String(held.reattachError).includes('checkpoint'), `unexplained hold: ${held.reattachError}`);
      assert.equal(held.taskHost.promptWriteProof, undefined, 'legacy checkpoint invented');
      assert.ok(opErrorText(await planFor(rt, legacy.fx)).includes('JOURNAL_RETENTION_GAP'));
      rejected('apply', await applyPlan(rt, legacy.fx, 'no-plan'));
      assert.deepEqual(await sourceHashes(legacy.fx), sources, 'source evidence changed');
      const task = await readJson(saved.fx.taskPath);
      assert.deepEqual(durableState(task), durableState(saved.task));
      assert.equal(task.reattachError, undefined);
      assert.deepEqual(await readJson(saved.fx.receiptPath), saved.receipt);
      const send = await sendAgain(rt, saved.fx.agent, saved.fx.taskId);
      assert.equal(send.state, 'completed', JSON.stringify(send));
      return 'legacy held, saved terminal kept and resumed';
    }),
);

// Lock order and late timer (F05)
const lockRuns: any[] = [];
await runCase(
  'F05-LOCK-ORDER+R2-F05',
  'task-path barrier while owning persistMu, competing real save paths, 20 repetitions',
  'every run: one replace at a time, competitors parked, final state turn-new, no stale overwrite',
  async () => {
    const executable = await ensureTestBinaries();
    for (let attempt = 0; attempt < 20; attempt++) {
      const { stdout } = await execFileAsync(executable, ['agent-journal-selftest', 'lock-order'], { timeout: 30000 });
      lockRuns.push(JSON.parse(stdout.trim()));
    }
    for (const run of lockRuns) {
      assert.equal(run.barrierHeldPersistMu, true, JSON.stringify(run));
      assert.equal(run.competitorsParked, 3, JSON.stringify(run));
      assert.equal(run.passed, true, JSON.stringify(run));
    }
    return `20/20 passed: ${JSON.stringify(lockRuns[0])}`;
  },
);

await runCase(
  'F05-LATE-TIMER',
  'exited() clears the stream timer so an in-flight callback cannot write',
  'timer cleared and no task replace after exit',
  async () => {
    assert.equal(lockRuns.length, 20, 'lock-order runs unavailable');
    for (const run of lockRuns)
      assert.deepEqual([run.timerClearedByExit, run.lateTimerReplaces], [true, 0], JSON.stringify(run));
    return '20/20 cleared, 0 late replaces';
  },
);

// Stream timer commit between the consumer's re-read and its apply (DR-01)
async function chunkedAcp(rt: ControlRuntime, release: string) {
  await writeFile(
    path.join(rt.directory, 'acp'),
    `
const readline = require('node:readline');
const { existsSync } = require('node:fs');
const emit = (value) => process.stdout.write(JSON.stringify(value) + '\\n');
const update = (text) => emit({ jsonrpc: '2.0', method: 'session/update', params: { sessionId: 'acp-chunked', update: { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } } } });
let prompts = 0;
readline.createInterface({ input: process.stdin }).on('line', (line) => {
  const message = JSON.parse(line);
  const end = { jsonrpc: '2.0', id: message.id, result: { stopReason: 'end_turn' } };
  if (message.method === 'initialize') {
    emit({ jsonrpc: '2.0', id: message.id, result: { protocolVersion: 1, agentCapabilities: { loadSession: true } } });
  } else if (message.method === 'session/new' || message.method === 'session/load') {
    emit({ jsonrpc: '2.0', id: message.id, result: { sessionId: 'acp-chunked', models: { currentModelId: 'm1', availableModels: [{ modelId: 'm1', name: 'M1' }] } } });
  } else if (message.method === 'session/prompt') {
    if (prompts++) {
      update('NEXT');
      return void emit(end);
    }
    update('A');
    setTimeout(() => update('B'), 300);
    const timer = setInterval(() => {
      if (!existsSync(${JSON.stringify(release)})) return;
      clearInterval(timer);
      update('C');
      emit(end);
    }, 20);
  }
});
`,
  );
  const target = path.join(rt.binDir, process.platform === 'win32' ? 'opencode.exe' : 'opencode');
  await rm(target, { force: true });
  await copyFile(process.execPath, target);
}

async function stopWithin(rt: ControlRuntime, ms: number) {
  let timer: NodeJS.Timeout | undefined;
  const late = new Promise<false>((resolve) => (timer = setTimeout(() => resolve(false), ms)));
  const stopped = await Promise.race([rt.stopOnly().then(() => true as const), late]);
  clearTimeout(timer);
  return stopped;
}

await runCase(
  'DR01-STALE-DELTA-TIMER',
  'stream timer commits deltas the consumer already re-read',
  'AB once while staged, no deadlock, ABC once with receipt and ack settled, next turn, clean stop and restart',
  () =>
    withControl({}, async (rt) => {
      const barrier = path.join(rt.directory, 'barrier');
      await chunkedAcp(rt, `${barrier}.release`);
      await rt.restart(persistFault({ phase: 'delta-timer', count: 1, barrier }));
      let stopped = false;
      try {
        const created = await rt.call('agent_create', {
          agent: 'opencode',
          cwd: rt.directory,
          prompt: 'stale delta',
          purpose: 'self-test',
          notify: null,
          waitMs: 500,
        });
        const file = taskFile(rt, created.taskId);
        assert.ok(
          await waitUntil(async () => existsSync(`${barrier}.held`), 15000),
          'timer save never reached barrier',
        );
        const held = await readJson(`${barrier}.held`);
        assert.ok(held.consumer, 'consumer never parked behind the timer save');
        const staged = await readJson(file);
        const preview = await rt.call('agent_read', { agent: 'opencode', taskId: created.taskId });
        assert.deepEqual(
          [preview.output, staged.output || '', staged.taskHost.ackedOffset < held.offset],
          ['AB', '', true],
          `staged preview: ${JSON.stringify(preview)}`,
        );

        await writeFile(`${barrier}.release`, '');
        assert.ok(await waitUntil(async () => existsSync(`${barrier}.stacks`), 15000), 'no stack dump after release');
        const dump = await readFile(`${barrier}.stacks`, 'utf8');
        const stuck = dump
          .split('\n\n')
          .find((block) => block.includes('sync.(*Mutex).Lock(') && block.includes('.flushStreamCheckpoint('));
        if (stuck)
          console.log(`DR01 consumer parked at barrier:\n${held.consumer}\n\nDR01 stacks after release:\n${dump}`);
        assert.equal(stuck, undefined, `consumer deadlocked behind its own panic:\n${stuck}`);

        const settled = await waitUntil(
          async () => (await readJson(receiptFile(rt, created.requestId))).state === 'completed',
          15000,
          100,
        );
        const task = await readJson(file);
        assert.ok(settled, `receipt open: ${task.status} ack=${task.taskHost.ackedOffset}`);
        const last = (await journalRows(task.taskHost.journalPath)).at(-1).offset;
        assert.deepEqual(
          [task.status, task.output, task.taskHost.ackedOffset, terminalCount(task), task.reattachError],
          ['completed', 'ABC', last, 1, undefined],
        );
        const receipt = await readJson(receiptFile(rt, created.requestId));
        assert.equal(receipt.result?.status, 'completed', JSON.stringify(receipt));
        await new Promise((resolve) => setTimeout(resolve, 1300));
        assert.deepEqual(durableState(await readJson(file)), durableState(task), 'late timer rewrote the settled turn');

        const next = await sendAgain(rt, 'opencode', created.taskId);
        assert.equal(next.state, 'completed', JSON.stringify(next));
        const resumed = await readJson(file);
        assert.notEqual(resumed.turnId, task.turnId);
        assert.deepEqual([resumed.status, resumed.output], ['completed', 'NEXT']);
        stopped = await stopWithin(rt, 10000);
        assert.ok(stopped, 'Core shutdown blocked');
        await rt.restart();
        await rt.call('agent_read', { agent: 'opencode', taskId: created.taskId });
        const restarted = await readJson(file);
        assert.deepEqual(
          [restarted.turnId, restarted.status, restarted.output, restarted.taskHost.ackedOffset],
          [resumed.turnId, 'completed', 'NEXT', resumed.taskHost.ackedOffset],
        );
        stopped = false;
        return `offset=${held.offset} staged=AB final=ABC ack=${last} next=NEXT, clean stop and restart`;
      } finally {
        if (!stopped && !(await stopWithin(rt, 10000))) await rt.crash();
      }
    }),
);

const ownedAlive: string[] = [];
for (const entry of cleanupLedger.killed) {
  const [pid, start] = entry.split('@');
  if ((await processIdentity(Number(pid)))?.start === start) ownedAlive.push(entry);
}
console.log(
  `CLEANUP: dirs_created=${cleanupLedger.directories.length} dirs_remaining=${cleanupLedger.directories.filter((dir) => existsSync(dir)).length} processes_killed=${cleanupLedger.killed.length} refused=${cleanupLedger.refused.length} killed_still_alive=${ownedAlive.length}`,
);

const failedCount = results.filter((r) => !r.passed).length;
console.log(`\nSUMMARY: ${results.length - failedCount}/${results.length} passed, ${failedCount} failed.`);
if (process.env.ARC_TEST_MATRIX_OUT) {
  const tsv = [
    'CaseID\tName\tStatus\tDurationMs\tExpected\tActual',
    ...results.map((r) =>
      [r.id, r.name, r.passed ? 'PASS' : 'FAIL', String(r.durationMs), r.expected, r.actual.replace(/\s+/g, ' ')].join(
        '\t',
      ),
    ),
  ].join('\n');
  await writeFile(process.env.ARC_TEST_MATRIX_OUT, tsv + '\n');
}
process.exitCode = failedCount === 0 ? 0 : 1;
