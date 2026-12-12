import type { AgentTimeline, AgentTimelineEntry } from '../types.ts';
import { taskCardActivity, type TaskSnapshotRow } from './taskProjection.ts';

export const TURN_PREVIEW_LIMIT = 128;
export const TURN_PREVIEW_BUDGET = 2 * 1024 * 1024;
const TURN_ROWS = 80;
const TURN_CHARS = 32 * 1024;
const PREFETCH_TURNS = 32;
type Preview = { rows: TaskSnapshotRow[]; size: number };
export type TurnPreviewCache = Record<string, Preview>;
export const turnPreviewKey = (agent: string, id: string, turn: string) => JSON.stringify([agent, id, turn]);
const clip = (value: string | undefined | null, max = 1024) =>
  value == null ? undefined : value.length > max ? value.slice(0, max - 1) + '…' : value;

function compactTool(entry: AgentTimelineEntry): AgentTimelineEntry {
  return {
    id: entry.id,
    turnId: entry.turnId,
    type: entry.type,
    status: entry.status,
    cursor: entry.cursor,
    startedAt: entry.startedAt,
    updatedAt: entry.updatedAt,
    operation: entry.operation,
    command: clip(entry.command),
    path: clip(entry.path),
    cwd: clip(entry.cwd),
    commandActions: entry.commandActions
      ?.slice(0, 32)
      .map((action) => ({ type: action.type, path: clip(action.path) })),
    changes: entry.changes
      ?.slice(0, 32)
      .map((change) => ({ path: clip(change.path) ?? '', operation: change.operation })),
  };
}

function boundedRows(entries: AgentTimelineEntry[]): Preview {
  const rows = taskCardActivity(entries).snapshot.map((row) => ({
    ...row,
    text: clip(row.text, 4096)!,
    tool: row.tool ? compactTool(row.tool) : undefined,
  }));
  const latest = (match: (row: TaskSnapshotRow) => boolean) => {
    for (let i = rows.length - 1; i >= 0; i--) if (match(rows[i])) return i;
    return -1;
  };
  const preferred = [
    latest((row) => row.role === 'agent' && !!row.final),
    latest((row) => row.role === 'agent'),
    latest((row) => row.role === 'source'),
  ];
  const order = [...new Set([...preferred.filter((index) => index >= 0), ...rows.map((_, i) => i).reverse()])];
  const keep = new Set<number>();
  let size = 2;
  for (const index of order) {
    const cost = JSON.stringify(rows[index]).length + 1;
    if (size + cost <= TURN_CHARS) {
      keep.add(index);
      size += cost;
    }
  }
  return { rows: rows.filter((_, i) => keep.has(i)), size };
}

export function updateTurnPreviews(
  previous: TurnPreviewCache,
  agent: string,
  id: string,
  timeline: AgentTimeline,
  requested?: string,
): TurnPreviewCache {
  // Partial timeline responses must never replace an already loaded historical preview.
  if (timeline.preview || timeline.coverage?.reason === 'recent-preview') return previous;
  const latestTurn = timeline.entries.at(-1)?.turnId;
  if (requested === latestTurn) requested = undefined;
  const selected = new Set<string>();
  if (requested) selected.add(requested);
  for (let i = timeline.entries.length - 1; i >= 0 && selected.size < PREFETCH_TURNS; i--) {
    const turn = timeline.entries[i].turnId;
    if (turn && turn !== latestTurn) selected.add(turn);
  }
  const groups = new Map<string, AgentTimelineEntry[]>();
  for (const turn of selected) groups.set(turn, []);
  for (let i = timeline.entries.length - 1; i >= 0; i--) {
    const entry = timeline.entries[i],
      rows = groups.get(entry.turnId);
    if (rows && rows.length < TURN_ROWS) rows.push(entry);
  }
  const cache = { ...previous };
  let changed = false;
  let size = Object.values(cache).reduce((sum, item) => sum + item.size, 0);
  const put = (turn: string, required: boolean) => {
    const key = turnPreviewKey(agent, id, turn),
      old = cache[key];
    if (old && (!required || timeline.coverage?.state === 'partial')) return;
    if (!groups.get(turn)!.length && timeline.coverage?.state === 'partial') return;
    const next = boundedRows(groups.get(turn)!.reverse());
    if (!required && (Object.keys(cache).length >= TURN_PREVIEW_LIMIT || size + next.size > TURN_PREVIEW_BUDGET))
      return;
    if (old) {
      size -= old.size;
      delete cache[key];
    }
    if (required) {
      for (const victim of Object.keys(cache)) {
        if (Object.keys(cache).length < TURN_PREVIEW_LIMIT && size + next.size <= TURN_PREVIEW_BUDGET) break;
        size -= cache[victim].size;
        delete cache[victim];
      }
    }
    cache[key] = next;
    changed = true;
    size += next.size;
  };
  if (requested) put(requested, true);
  for (const turn of selected) if (turn !== requested) put(turn, false);
  if (requested && cache[turnPreviewKey(agent, id, requested)]) {
    const key = turnPreviewKey(agent, id, requested),
      value = cache[key];
    delete cache[key];
    cache[key] = value;
  }
  return changed ? cache : previous;
}
