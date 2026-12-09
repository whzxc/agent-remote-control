import { randomUUID } from 'node:crypto';
import { mkdir, open, readFile, readdir, rename, rm, stat } from 'node:fs/promises';
import { homedir } from 'node:os';
import path from 'node:path';

const defaultState = () =>
  process.env.ARC_STATE_DIR ||
  (process.platform === 'win32'
    ? path.join(process.env.LOCALAPPDATA || homedir(), 'agent-remote-control')
    : path.join(homedir(), '.agent-remote-control'));
async function durable(file: string, value: unknown) {
  await mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
  const temp = `${file}.${randomUUID()}.tmp`;
  const handle = await open(temp, 'w', 0o600);
  try {
    await handle.writeFile(JSON.stringify(value));
    await handle.sync();
  } finally {
    await handle.close();
  }
  await rename(temp, file);
  if (process.platform !== 'win32') {
    const directory = await open(path.dirname(file), 'r');
    try {
      await directory.sync();
    } finally {
      await directory.close();
    }
  }
}
async function coreCaller(stateDirectory: string, request: typeof fetch) {
  const endpoint = JSON.parse(await readFile(path.join(stateDirectory, 'app/native.json'), 'utf8'));
  if (
    !Number.isInteger(endpoint.port) ||
    endpoint.port < 1 ||
    endpoint.port > 65535 ||
    typeof endpoint.token !== 'string'
  )
    throw new Error('invalid endpoint');
  const call = async (route: string, method: string, payload?: unknown) => {
    const response = await request(`http://127.0.0.1:${endpoint.port}/${route}`, {
      method,
      headers: { Authorization: `Bearer ${endpoint.token}`, 'Content-Type': 'application/json' },
      ...(payload ? { body: JSON.stringify(payload) } : {}),
      signal: AbortSignal.timeout(2500),
    });
    const result = await response.json();
    if (!response.ok) throw new Error('report unavailable');
    return result;
  };
  const health = await call('healthz', 'GET');
  if (health.instance !== endpoint.instance || health.pid !== endpoint.pid || health.owner !== 'core')
    throw new Error('identity changed');
  return call;
}
type Lifecycle = { kind: string; [field: string]: unknown };
type Observation = Lifecycle & { transitionId: string };
type ObservationResult = {
  transitionId: string;
  kind: string;
  coverage: string;
  reason?: string;
  conflicts?: unknown[];
  conflictCoverage?: string;
};

export async function reportConflicts(body: Lifecycle, { stateDirectory = defaultState(), request = fetch } = {}) {
  try {
    const call = await coreCaller(stateDirectory, request);
    return await call('api/coordination/conflicts', 'POST', body);
  } catch {
    return { conflicts: [], conflictCoverage: 'unknown' };
  }
}
export async function reportLifecycle(
  body: Observation,
  { stateDirectory = defaultState(), request = fetch } = {},
): Promise<ObservationResult> {
  try {
    const call = await coreCaller(stateDirectory, request);
    await call('api/coordination/observe', 'POST', body);
    const result = await call(`api/coordination/observations/${body.transitionId}`, 'GET');
    if (result.transitionId !== body.transitionId || result.state !== 'observed' || result.kind !== body.kind)
      throw new Error('readback missing');
    return {
      transitionId: body.transitionId,
      kind: body.kind,
      coverage: 'readback-confirmed',
      conflicts: result.conflicts || [],
      conflictCoverage: result.conflictCoverage || 'unknown',
    };
  } catch {
    return {
      transitionId: body.transitionId,
      kind: body.kind,
      coverage: 'missing',
      reason: 'Core reporting or readback unavailable; the tooling result is unchanged',
    };
  }
}
export async function beginLifecycle(directory: string, body: Lifecycle, options = {}) {
  const report = {
    ...body,
    ...(process.env.ARC_TOOLING_ORIGIN ? { toolingOrigin: process.env.ARC_TOOLING_ORIGIN } : {}),
    transitionId: randomUUID(),
  };
  if (['lane.landed', 'isolated.started'].includes(body.kind)) {
    const warnings = await reportConflicts(report, options);
    console.log(JSON.stringify({ event: 'coordination-conflicts', ...warnings }));
  }
  const file = path.join(directory, `${report.transitionId}.json`);
  const preparedAt = Date.now();
  let persistenceError: string | undefined;
  try {
    await mkdir(directory, { recursive: true, mode: 0o700 });
    await reconcileLifecycle(directory, options);
    const entries = (await readdir(directory)).filter((name) => name.endsWith('.json'));
    if (entries.length >= 64) throw new Error('outbox capacity');
    await durable(file, { report, state: 'prepared', preparedAt, pid: process.pid });
  } catch (error) {
    persistenceError =
      (error as NodeJS.ErrnoException).code || (error instanceof Error ? error.message : String(error));
  }
  return async (successful = true) => {
    const identity = { transitionId: report.transitionId, kind: report.kind };
    let result: ObservationResult = {
      ...identity,
      coverage: 'missing',
      reason: successful
        ? `Local transition persistence unavailable: ${persistenceError}`
        : 'Tooling operation failed or was partial',
    };
    if (!persistenceError && successful) {
      try {
        const row = { report, state: 'completed', preparedAt, attemptedAt: Date.now() };
        await durable(file, row);
        result = { ...identity, coverage: 'locally-persisted', reason: 'Core readback pending' };
        const observed = await reportLifecycle(report, options);
        if (observed.coverage === 'readback-confirmed') result = observed;
        await durable(file, { ...row, result });
      } catch (error) {
        if (result.coverage === 'missing')
          result.reason = `Local transition persistence unavailable: ${(error as NodeJS.ErrnoException).code || (error instanceof Error ? error.message : String(error))}`;
      }
    } else if (!persistenceError) {
      await rm(file, { force: true }).catch(() => {});
    }
    console.log(JSON.stringify({ event: 'coordination-observation', ...result }));
    return result;
  };
}

export async function reconcileLifecycle(directory: string, options = {}) {
  const files = (await readdir(directory)).filter((name) => name.endsWith('.json'));
  const candidates = [];
  const now = Date.now();
  const retention = 7 * 86400_000;
  for (const name of files) {
    const file = path.join(directory, name);
    let row;
    let modified;
    try {
      modified = (await stat(file)).mtimeMs;
      row = JSON.parse(await readFile(file, 'utf8'));
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOENT' && modified && now - modified >= retention)
        await rm(file, { force: true });
      continue;
    }
    const preparedAt = row?.preparedAt ?? modified;
    if (row?.state === 'prepared' && row.pid) {
      try {
        process.kill(row.pid, 0);
        continue;
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== 'ESRCH') continue;
      }
    }
    if (now - preparedAt >= retention || (row?.result?.coverage === 'readback-confirmed' && files.length >= 32)) {
      await rm(file, { force: true });
    } else if (row?.state === 'completed' && row.report && row.result?.coverage !== 'readback-confirmed') {
      candidates.push({ file, row: { ...row, preparedAt } });
    }
  }
  candidates.sort((a, b) => (a.row.attemptedAt ?? 0) - (b.row.attemptedAt ?? 0));
  for (const { file, row } of candidates.slice(0, 2)) {
    const observed = await reportLifecycle(row.report, options);
    const result =
      observed.coverage === 'readback-confirmed'
        ? observed
        : { ...observed, coverage: 'locally-persisted', reason: 'Core readback pending' };
    await durable(file, { ...row, attemptedAt: Date.now(), result });
  }
}
