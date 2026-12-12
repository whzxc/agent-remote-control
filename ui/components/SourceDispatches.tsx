import { refreshTaskExecution, taskExecution, taskExecutions } from '../state/taskExecution';
import { executionStatus, terminalState } from '../state/taskExecutionModel';
import { taskState } from '../state/taskProjection';
import { pendingSessions } from '../state/taskInteractions';
import { activityApprovals } from '../state/activity';
import { useAppNow } from '../state/appEnvironment';
import { Fragment, useEffect, useRef, useState } from 'react';
import { MessagesSquare } from 'lucide-react';
import { locale, t } from '../i18n';
import { refreshTasks, tasks } from '../state/tasks';
import { trackedActivity } from '../state/activityBubbles';
import { activitySections } from '../state/activitySections';
import { agentActivity } from '../state/activity';
import { selectAgentPanel } from '../state/overviewPanels';
import { navigation } from '../state/navigation';
import { sourceDispatches, dispatchState, dispatchTaskId } from '../state/sourceDispatch';
import { taskErrorText } from '../state/taskErrors';
import { Button, Empty, Loading, Notice } from './ui';
import { TaskCard, localTaskCard } from './ui/TaskCard';
import { localTaskDay, type TrackedActivity } from '../state/activityModel';
import DesktopRecoveryNotice, { awaitsDesktopDecision } from './DesktopRecoveryNotice';

export default function SourceDispatches({ sourceId }: { sourceId: string }) {
  const language = locale.use();
  const tracked = trackedActivity.use();
  const { records, error, loading } = tasks.use(),
    { snapshot } = agentActivity.use();
  taskExecutions.use();
  const submissions = activityApprovals.use();
  const [visible, setVisible] = useState(8);
  const more = useRef<HTMLDivElement>(null);
  const liveOf = (record: (typeof records)[number]) =>
    snapshot?.agents[record.agent ?? 'codex']?.sessions.find(
      (session) => session.id === dispatchTaskId(record) && !!record.turnId && session.turnId === record.turnId,
    );
  const stateOf = (record: (typeof records)[number]) => {
    const agent = record.agent ?? 'codex',
      id = dispatchTaskId(record),
      execution = id ? taskExecution(agent, id) : undefined,
      live = liveOf(record);
    return dispatchState(
      record,
      execution,
      live,
      live ? pendingSessions(agent, live, execution?.interactions ?? [], submissions).length > 0 : false,
    );
  };
  const unreadOf = (record: (typeof records)[number]) =>
    tracked[record.agent ?? 'codex']?.find(
      (session) =>
        session.id === dispatchTaskId(record) &&
        session.endedAt !== undefined &&
        session.readAt === undefined &&
        !!record.turnId &&
        session.turnId === record.turnId,
    );
  const dispatches = sourceDispatches(records, sourceId);
  const now = useAppNow(dispatches.some((record) => !!liveOf(record)) ? 1000 : 60_000);
  const today = localTaskDay(now);
  const sections = activitySections(
    dispatches,
    now,
    (record) => Date.parse(record.createdAt) || 0,
    (record) => {
      const state = stateOf(record);
      return state === 'needsYou' || state === 'awaitingApproval'
        ? 'attention'
        : state === 'running'
          ? 'running'
          : unreadOf(record)
            ? 'unread'
            : undefined;
    },
  );
  const rows = sections.flatMap((section) => section.entries).slice(0, visible);
  const visibleIds = new Set(rows.map((record) => record.requestId));
  useEffect(() => {
    setVisible(8);
  }, [sourceId]);
  useEffect(() => {
    const marker = more.current;
    if (!marker || visible >= dispatches.length) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) setVisible((count) => count + 8);
      },
      { root: marker.closest('.agent-view-scroll, .workspace'), rootMargin: '0px 0px 120px 0px' },
    );
    observer.observe(marker);
    return () => observer.disconnect();
  }, [visible, dispatches.length]);
  const identities = rows
    .map((record) => [record.agent ?? 'codex', dispatchTaskId(record), record.turnId] as const)
    .filter((row): row is readonly [string, string, string | undefined] => !!row[1]);
  const identityKey = JSON.stringify(identities);
  useEffect(() => {
    let stopped = false,
      reading = false;
    const read = async () => {
      if (reading || document.hidden) return;
      reading = true;
      const missing = [
        ...new Map(
          identities
            .filter(
              ([agent, id, turn]) =>
                turn && !terminalState(taskState(executionStatus(taskExecution(agent, id), turn), false)),
            )
            .map(([agent, id]) => [JSON.stringify([agent, id]), [agent, id] as const]),
        ).values(),
      ];
      for (let i = 0; i < missing.length && !stopped; i += 4)
        await Promise.all(
          missing.slice(i, i + 4).map(([agent, id]) => refreshTaskExecution(agent, id).catch(() => {})),
        );
      reading = false;
    };
    void read();
    const timer = setInterval(() => void read(), 10000);
    return () => {
      stopped = true;
      clearInterval(timer);
    };
  }, [identityKey]);
  const empty = !rows.length && !error && !loading;
  return (
    <div
      className={empty ? 'activity-task-list agent-conversations' : 'source-dispatch-list'}
      data-empty={empty || undefined}
      aria-busy={loading}
    >
      {error && <Notice action={<Button onClick={() => void refreshTasks()}>{t('retry')}</Button>}>{error}</Notice>}
      {loading && !rows.length && <Loading />}
      {sections.map(({ id: groupId, date, entries }) => {
        const shown = entries.filter((record) => visibleIds.has(record.requestId));
        if (!shown.length) return null;
        const label =
          date === undefined
            ? t(`agentPanel.${groupId}`)
            : new Date(date).toLocaleDateString(language, { month: 'short', day: 'numeric', weekday: 'short' });
        return (
          <section className="agent-task-section" key={groupId} aria-label={label}>
            <h3 className="agent-task-section-heading" data-attention={groupId === 'attention' || undefined}>
              {label}
              <span className="agent-section-count">{entries.length}</span>
            </h3>
            <div className="agent-task-section-rows">
              {shown.map((record) => {
                const id = dispatchTaskId(record),
                  agent = record.agent ?? 'codex',
                  unread = unreadOf(record),
                  live = liveOf(record);
                const state = stateOf(record);
                const title =
                  record.task.title ||
                  live?.title ||
                  record.runtime?.title ||
                  record.task.prompt.split('\n')[0] ||
                  t('taskRequest');
                const canOpen = !!id && !!record.turnId;
                const snapshotError =
                  (typeof record.error?.code === 'string' && record.error.code.startsWith('DESKTOP_SNAPSHOT_')) ||
                  record.error?.message === 'DESKTOP_SNAPSHOT_TIMEOUT';
                const submission = [
                  'awaitingApproval',
                  'submitting',
                  'notExecuted',
                  'submissionUnknown',
                  'submissionFailed',
                ].includes(state);
                const shownState = state === 'unknown' ? 'done' : state;
                const label = awaitsDesktopDecision(record)
                  ? t('desktopRecovery.waiting')
                  : state === 'submitting' && record.submissionStage === 'desktop-preparing'
                    ? t('desktopRecovery.preparing')
                    : state === 'notExecuted' && record.desktopRecovery?.state === 'failed'
                      ? taskErrorText(record.error, 'sourcePanel.notExecuted')
                      : state === 'submissionFailed' && snapshotError
                        ? taskErrorText(record.error, 'sourcePanel.submissionFailed')
                        : submission
                          ? t(`sourcePanel.${state}`)
                          : t(`detail.state.${shownState}`);
                const observed = live ?? unread;
                const session: TrackedActivity = {
                  ...observed,
                  id: id ?? record.requestId,
                  turnId: record.turnId,
                  title,
                  source: observed?.source ?? (agent === 'codex' ? 'codex-thread' : 'arc-task'),
                  observed: !!live,
                  conversation: true,
                  phase: live?.phase ?? 'idle',
                  headline: observed?.headline ?? '',
                  phaseSince: live?.phaseSince ?? null,
                  status: state === 'failed' || state === 'interrupted' ? state : undefined,
                  timeline: canOpen,
                  open: observed?.open ?? record.open,
                  origin: observed?.origin ?? record.origin ?? record.task.origin,
                  project: observed?.project ?? record.runtime?.project ?? record.task.project ?? record.task.directory,
                  startedAt: observed?.startedAt ?? record.createdAt,
                  orderAt: Date.parse(record.createdAt),
                  selectedTurnId: record.turnId,
                  dispatchSummary: {
                    model: record.task.model ?? record.requested?.model,
                    effort: record.task.effort ?? record.requested?.effort,
                    serviceTier: record.requested?.serviceTier,
                    ...observed?.dispatchSummary,
                  },
                };
                const group =
                  state === 'running'
                    ? 'running'
                    : state === 'needsYou' || state === 'awaitingApproval'
                      ? 'needs-me'
                      : unread
                        ? 'unread'
                        : 'recent';
                const task = { ...localTaskCard(agent, session, group), sourceIds: [sourceId] };
                const preview =
                  submission ||
                  state === 'needsYou' ||
                  state === 'running' ||
                  !!unread ||
                  localTaskDay(session.orderAt) === today;
                return (
                  <Fragment key={record.requestId}>
                    <TaskCard
                      task={task}
                      now={now}
                      form={preview ? 'detail' : 'summary'}
                      description={label}
                      trigger={{ disabled: !canOpen }}
                      notice={submission ? { text: label, danger: state === 'submissionFailed' } : undefined}
                      onOpen={
                        canOpen
                          ? () => {
                              selectAgentPanel({ type: 'task', agent, session });
                              navigation.set((old) => ({ ...old, page: 'overview' }));
                            }
                          : undefined
                      }
                    />
                    <DesktopRecoveryNotice record={record} />
                  </Fragment>
                );
              })}
            </div>
          </section>
        );
      })}
      {empty && <Empty icon={MessagesSquare}>{t('sourcePanel.noRecords')}</Empty>}
      {visible < dispatches.length && <div ref={more} className="source-dispatch-more" aria-hidden="true" />}
    </div>
  );
}
