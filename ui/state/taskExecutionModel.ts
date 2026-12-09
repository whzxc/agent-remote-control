import type { AgentActivitySession, AgentTimeline, AgentTimelineEntry } from '../types.ts';
import { taskException, taskState, taskStatusEvidence, type TaskState } from './taskProjection.ts';

export interface TaskExecution extends Pick<
  AgentTimeline,
  | 'status'
  | 'turnStatuses'
  | 'turnTimings'
  | 'dispatchSummary'
  | 'turnDispatchSummaries'
  | 'readOnly'
  | 'coverage'
  | 'executionEvidence'
> {
  turnId?: string;
  interactions: AgentTimelineEntry[];
  entries: AgentTimelineEntry[];
}
export function executionSnapshot(timeline: AgentTimeline): TaskExecution {
  return {
    status: timeline.status,
    turnId: timeline.entries.at(-1)?.turnId || undefined,
    turnStatuses: timeline.turnStatuses,
    turnTimings: timeline.turnTimings,
    readOnly: timeline.readOnly,
    dispatchSummary: timeline.dispatchSummary,
    turnDispatchSummaries: timeline.turnDispatchSummaries,
    entries: timeline.entries.slice(-80),
    coverage: timeline.coverage,
    executionEvidence: timeline.executionEvidence,
    interactions: timeline.entries.filter((entry) => entry.type === 'interaction'),
  };
}
export function executionStatus(execution: TaskExecution | undefined, turnId?: string | null) {
  return turnId
    ? (execution?.turnStatuses?.[turnId] ?? (execution?.turnId === turnId ? execution.status : undefined))
    : execution?.status;
}
export function terminalState(state: TaskState) {
  return state === 'done' || state === 'failed' || state === 'interrupted';
}
export function activityState(
  session: AgentActivitySession & { observed?: boolean; endedAt?: number; status?: string | null },
  execution?: TaskExecution,
  pending = !!session.interaction,
  live = session.observed !== false && session.endedAt === undefined,
) {
  const status = taskStatusEvidence(executionStatus(execution, session.turnId), session.status);
  return taskException(status) ?? taskState(status, live, pending);
}
export function executionPhase(phase: AgentActivitySession['phase'], state: TaskState) {
  return state === 'running' && phase !== 'interaction' && phase !== 'idle' ? phase : undefined;
}
