import type { AgentTimeline } from "../types.ts";

function mergeTimeline(current: AgentTimeline | undefined, next: AgentTimeline): AgentTimeline {
  if (!current || current.sessionId !== next.sessionId) return next;
  const entries = new Map(current.entries.map(entry => [entry.id, entry]));
  for (const entry of next.entries) entries.set(entry.id, entry);
  return { ...next,
    ...(current.turnDispatchSummaries || next.turnDispatchSummaries ? { turnDispatchSummaries: {
      ...current.turnDispatchSummaries, ...next.turnDispatchSummaries,
    } } : {}),
    ...(current.turnTimings || next.turnTimings ? { turnTimings: { ...current.turnTimings, ...next.turnTimings } } : {}),
    ...(current.turnStatuses || next.turnStatuses ? { turnStatuses: { ...current.turnStatuses, ...next.turnStatuses } } : {}),
    entries: [...entries.values()].sort((a, b) => (a.position ?? 0) - (b.position ?? 0)) };
}
// Full re-reads keep unchanged entry objects so memoized settled turns skip rendering.
export function reuseTimelineEntries(current: AgentTimeline | undefined, next: AgentTimeline): AgentTimeline {
  if (!current || current.sessionId !== next.sessionId) return next;
  const previous = new Map(current.entries.map(entry => [entry.id, entry]));
  return { ...next, entries: next.entries.map(entry => {
    const old = previous.get(entry.id);
    return old && JSON.stringify(old) === JSON.stringify(entry) ? old : entry;
  }) };
}
export async function refreshTimeline(current: AgentTimeline | undefined, read: (after?: number) => Promise<AgentTimeline>) {
  try { return mergeTimeline(current, await read(current?.cursor)); }
  catch (error) {
    if (!String(error).includes("TIMELINE_CURSOR_EXPIRED")) throw error;
    return read();
  }
}
export function followsTimeline(scrollTop: number, clientHeight: number, scrollHeight: number, previousTop = scrollTop) {
  const bottom = Math.max(0, scrollHeight - clientHeight);
  // Removing the latest button or collapsing content can clamp scrollTop upward.
  // Compare with the previous position clamped to the same layout, not a stale limit.
  const clamped = previousTop > bottom;
  return scrollTop >= Math.min(previousTop, bottom) - (clamped ? 1 : 0) && bottom - scrollTop <= 24;
}
export function timelineScrollTarget(following: boolean, running: boolean, initial: boolean, scrollHeight: number) {
  return following && (running || initial) ? scrollHeight : undefined;
}
