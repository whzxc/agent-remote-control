import { TaskReplyCard, PlanContent } from './timeline/TaskContent';
import { TimelineRailStep as RailStep } from './timeline/TimelineRail';
import { motionTransition } from '../motion/tokens';
import { Tooltip as HoverHelp } from './ui/index';
import { TaskReceiptHistory } from './TaskNeedsYou';

import { TaskMessage } from './timeline/TaskPresentation';
import { ChangedFiles } from './TaskChanges';
import TaskOutcome from './TaskOutcome';
import { memo, useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import {
  AlertCircle,
  Brain,
  Copy,
  ChevronRight,
  CircleCheck,
  CircleDot,
  CirclePause,
  CircleX,
  FilePenLine,
  FileSearch,
  FileText,
  ListChecks,
  LoaderCircle,
  MessageSquare,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  UserRound,
  Wrench,
} from 'lucide-react';
import { CollapsiblePrimitive } from './kit/collapsible';
import { AnimatePresence, motion } from 'motion/react';
import { t } from '../i18n';
import { durationText } from '../lib/duration';
import { useMedia } from '../state/hooks';
import type { AgentActivitySession, AgentTimelineEntry, DispatchSummary, TurnTiming } from '../types';
import { activityApprovals } from '../state/activity';
import { icons, name, orderedAgents } from '../state/agents';
import { interactionKey } from '../state/activityModel';
import { entryDuration, timelineGroups, turnDuration, type TimelineGroup } from '../state/timelineGroups';
import { BrandMark, Button, Icon, IconButton } from './ui';
import { SourceBadge, dispatchSourceLabel } from './activity';
import { PhaseLabel } from './ui/TaskPhase';
import RelayRoute from './RelayRoute';
import { resolveEffectiveSource } from '../state/taskLineage';
import TaskNeedsYou from './TaskNeedsYou';
import { answerLabel, interactionSummary, pendingSessions } from '../state/taskInteractions';
import { copyText } from '../platform';
import {
  processOpen,
  projectTurn,
  presentTaskState,
  toolSummary,
  thoughtLine,
  toolTitle,
} from '../state/taskProjection';
import { taskErrorText } from '../state/taskErrors';
import { FilePath } from './ui/ProjectPath';
import TimelineMarkdown, { TimelineResources } from './TimelineMarkdown';

const stepIcons = {
  command: Terminal,
  file: FileText,
  tool: Wrench,
  thinking: Brain,
  text: MessageSquare,
  user: UserRound,
  plan: ListChecks,
  interaction: ShieldAlert,
  error: AlertCircle,
  notice: MessageSquare,
};
function Fold({
  open,
  onChange,
  summary,
  children,
  className = '',
  expandable = true,
}: {
  open: boolean;
  onChange: (open: boolean) => void;
  summary: ReactNode;
  children: ReactNode;
  className?: string;
  expandable?: boolean;
}) {
  const reduced = useMedia('(prefers-reduced-motion: reduce)');
  if (!expandable)
    return (
      <div className={`timeline-fold ${className}`}>
        <div className="timeline-summary">{summary}</div>
      </div>
    );
  return (
    <CollapsiblePrimitive.Root open={open} onOpenChange={onChange} className={`timeline-fold ${className}`}>
      <CollapsiblePrimitive.Trigger className="timeline-summary" data-state={open ? 'open' : 'closed'} type="button">
        {summary}
        <Icon icon={ChevronRight} size={12} className="timeline-chevron" />
      </CollapsiblePrimitive.Trigger>
      {reduced ? (
        open && (
          <CollapsiblePrimitive.Panel keepMounted className="timeline-fold-content" data-state="open">
            {children}
          </CollapsiblePrimitive.Panel>
        )
      ) : (
        <AnimatePresence initial={false}>
          {open && (
            <CollapsiblePrimitive.Panel
              keepMounted
              hidden={false}
              data-state="open"
              render={
                <motion.div
                  className="timeline-fold-content"
                  initial={{ height: 0, opacity: 0 }}
                  animate={{ height: 'auto', opacity: 1 }}
                  transition={motionTransition('base', 'enter')}
                  exit={{ height: 0, opacity: 0, transition: motionTransition('base', 'exit') }}
                />
              }
            >
              {children}
            </CollapsiblePrimitive.Panel>
          )}
        </AnimatePresence>
      )}
    </CollapsiblePrimitive.Root>
  );
}
function UserMessage({
  text,
  truncated,
  open,
  onChange,
}: {
  text: string;
  truncated?: boolean;
  open: boolean;
  onChange: (open: boolean) => void;
}) {
  const id = useId(),
    content = useRef<HTMLDivElement>(null);
  const [overflow, setOverflow] = useState(false);
  useLayoutEffect(() => {
    const node = content.current;
    if (!node) return;
    const measure = () => {
      if (node.clientWidth) setOverflow(node.scrollHeight > node.clientHeight + 1);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(node);
    return () => observer.disconnect();
  }, [text]);
  return (
    <TaskMessage className="timeline-user" aria-label={t('timeline.user')}>
      <div id={id} className="timeline-user-content">
        <div
          ref={content}
          className="timeline-user-preview"
          data-expanded={open || undefined}
          aria-hidden={open || undefined}
        >
          {text.replace(/\n\s*\n/g, '\n')}
        </div>
        {open && <TimelineMarkdown text={text} />}
        {truncated && <span className="timeline-meta">{t('timeline.truncated')}</span>}
      </div>
      {overflow && (
        <Button
          variant="ghost"
          className="timeline-user-toggle"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => onChange(!open)}
        >
          {t(open ? 'timeline.showLess' : 'timeline.showMore')}
        </Button>
      )}
    </TaskMessage>
  );
}
function ToolTitle({ entry, project }: { entry: AgentTimelineEntry; project?: string | null }) {
  const title = toolTitle(entry);
  if (entry.path && !entry.command)
    return (
      <span className="timeline-entry-title">
        <span className="task-file-chip">
          <FilePath path={entry.path} project={project || entry.cwd} cwd={entry.cwd} />
        </span>
      </span>
    );
  return (
    <HoverHelp text={title}>
      <span className="timeline-entry-title mono">
        {title ||
          t(
            entry.type === 'command'
              ? 'activity.phase.command'
              : entry.type === 'file'
                ? 'activity.phase.file'
                : 'activity.phase.tool',
          )}
      </span>
    </HoverHelp>
  );
}
function ToolDetails({ entry, project }: { entry: AgentTimelineEntry; project?: string | null }) {
  return (
    <div className="timeline-output">
      {entry.cwd && (
        <section>
          <span className="timeline-meta">{t('timeline.cwd')}</span>
          <div>
            <FilePath path={entry.cwd} full />
          </div>
        </section>
      )}
      {entry.path && (
        <section>
          <span className="timeline-meta">{t('timeline.path')}</span>
          <div>
            <FilePath path={entry.path} project={project} cwd={entry.cwd} full />
          </div>
        </section>
      )}
      {!!entry.changes?.length && (
        <section>
          <span className="timeline-meta">{t('timeline.changes')}</span>
          <ul className="timeline-files" aria-label={t('timeline.changes')}>
            {entry.changes.map((change, index) => (
              <li key={`${change.path}:${index}`}>
                <FilePath path={change.path} project={project || entry.cwd} cwd={entry.cwd} />
              </li>
            ))}
          </ul>
        </section>
      )}
      {entry.input?.text && (
        <section>
          <span className="timeline-meta">{t('timeline.input')}</span>
          <pre>{entry.input.text}</pre>
        </section>
      )}
      {(entry.output?.text || entry.text) && (
        <section>
          <span className="timeline-meta">{t('timeline.output')}</span>
          <pre>{entry.output?.text || entry.text}</pre>
        </section>
      )}
      {entry.exitCode !== undefined && (
        <div className="timeline-meta">{t('timeline.exitCode', { code: entry.exitCode })}</div>
      )}
      {(entry.truncated || entry.input?.truncated || entry.output?.truncated) && (
        <span className="timeline-meta">{t('timeline.truncated')}</span>
      )}
    </div>
  );
}
function CopyReply({ text }: { text: string }) {
  const [error, setError] = useState('');
  return (
    <>
      <IconButton
        compact
        icon={Copy}
        label={t('detail.copyReply')}
        onClick={() => void copyText(text).catch(() => setError(t('copyFailedSelectAndCopyTheTextManually')))}
      />
      {error && <span role="alert">{error}</span>}
    </>
  );
}
function InteractionAnchor({
  entry,
  agent,
  session,
}: {
  entry: AgentTimelineEntry;
  agent: string;
  session: AgentActivitySession;
}) {
  const submissions = activityApprovals.use();
  const receipt =
    submissions[interactionKey(agent, { ...session, phaseSince: entry.startedAt, interaction: entry.interaction })];
  const saved = entry.response;
  const own = !!saved || receipt?.status === 'submitted';
  const resolved = own || entry.status === 'completed';
  const answer = saved
    ? answerLabel({ op: 'codex_respond', args: { result: saved.result } })
    : receipt?.status === 'submitted'
      ? answerLabel(receipt.payload)
      : '';
  const decision = saved?.result?.decision;
  const verdict = !own
    ? 'timeline.resolved'
    : saved
      ? saved.skipped
        ? 'detail.skipped'
        : decision
          ? ['decline', 'cancel', 'denied'].includes(decision)
            ? 'detail.verdict.reject'
            : 'detail.verdict.approved'
          : answer
            ? 'timeline.answered'
            : 'detail.skipped'
      : receipt?.decision === 'deny'
        ? 'detail.verdict.reject'
        : receipt?.decision === 'allow'
          ? 'detail.verdict.approved'
          : receipt?.decision === 'cancel'
            ? 'detail.skipped'
            : 'timeline.answered';
  const by = saved?.answeredBy;
  const source = by?.kind === 'source' ? { id: by.sourceId, kind: by.brand, label: by.label } : undefined;
  const byLabel = by?.kind === 'local-ui' ? 'ARC' : source ? dispatchSourceLabel(source) : '';
  const target = entry.interaction?.command || entry.interaction?.path || interactionSummary(entry.interaction);
  return (
    <RailStep icon={resolved ? ShieldCheck : ShieldAlert} phase={resolved ? 'completed' : 'interaction'}>
      <div className="task-interaction-anchor" data-pending={!resolved || undefined}>
        <div className="task-interaction-line">
          {source && <SourceBadge inline source={source} />}
          <strong>
            {resolved
              ? byLabel && verdict === 'detail.verdict.approved'
                ? t('relay.approvedBy', { source: byLabel })
                : t(verdict)
              : t('detail.needsYou')}
          </strong>
          <span aria-hidden="true">·</span>
          <HoverHelp text={target}>
            <span className="task-interaction-target mono">{target}</span>
          </HoverHelp>
        </div>
        {answer && !decision && <span>{answer}</span>}
      </div>
    </RailStep>
  );
}
function PlanEntry({ entry, settled }: { entry: AgentTimelineEntry; settled: boolean }) {
  const steps = entry.plan ?? [];
  return (
    <PlanContent label={t('timeline.plan')} settled={settled}>
      <ol>
        {steps.map((step, index) => (
          <li key={index} data-state={step.status}>
            <Icon icon={step.status === 'completed' ? CircleCheck : CircleDot} size={14} />
            <span>{step.content.text}</span>
          </li>
        ))}
      </ol>
    </PlanContent>
  );
}
function ThoughtEntry({ entry }: { entry: AgentTimelineEntry }) {
  const [open, setOpen] = useState(false);
  return (
    <RailStep icon={Brain} phase="thinking">
      <Fold
        className="relay-thought"
        open={open}
        onChange={setOpen}
        summary={
          <>
            <span>{thoughtLine(entry.text || entry.title || '')}</span>
            {entry.durationMs !== undefined && <time>{durationText(entry.durationMs)}</time>}
          </>
        }
      >
        <TimelineMarkdown text={entry.text || entry.title || ''} />
      </Fold>
    </RailStep>
  );
}
function Prompt({
  entry,
  agent,
  followup = false,
  summary,
}: {
  entry: AgentTimelineEntry;
  agent: string;
  followup?: boolean;
  summary?: DispatchSummary;
}) {
  const [open, setOpen] = useState(false);
  const { controlSource: source, callerAgent } = resolveEffectiveSource({
    ...summary,
    controlSource: entry.controlSource ?? summary?.controlSource,
  });
  return (
    <div className="relay-message">
      {source ? (
        <RelayRoute
          source={source}
          callerAgent={callerAgent}
          agent={agent}
          label={t(followup ? 'relay.followup' : 'relay.dispatch')}
        />
      ) : (
        <div className="relay-local-route">
          <Icon icon={UserRound} size={13} />
          <strong>{t('relay.prompt')}</strong>
        </div>
      )}
      <UserMessage text={entry.text ?? ''} truncated={entry.truncated} open={open} onChange={setOpen} />
    </div>
  );
}
function ProcessEntry({
  entry,
  agent,
  session,
  streaming,
}: {
  entry: AgentTimelineEntry;
  agent: string;
  session: AgentActivitySession;
  streaming?: boolean;
}) {
  if (entry.type === 'notice' || entry.type === 'plan') return null;
  if (entry.type === 'thinking') return <ThoughtEntry entry={entry} />;
  if (entry.type === 'text')
    return (
      <RailStep>
        <article className="relay-narration" data-streaming={streaming || undefined}>
          <TimelineMarkdown text={entry.text ?? ''} />
        </article>
      </RailStep>
    );
  if (entry.type === 'user')
    return (
      <RailStep icon={UserRound}>
        <Prompt entry={entry} agent={agent} followup />
      </RailStep>
    );
  if (entry.type === 'interaction') return <InteractionAnchor entry={entry} agent={agent} session={session} />;
  return (
    <RailStep icon={CircleX} phase="failed">
      <p className="timeline-error">
        {taskErrorText(entry.text || entry.title, 'detail.failureUnknown').split('\n')[0]}
      </p>
    </RailStep>
  );
}
export function TimelinePlanDock({ entry }: { entry: AgentTimelineEntry }) {
  const [open, setOpen] = useState(false);
  const steps = entry.plan ?? [],
    completed = steps.filter((step) => step.status === 'completed').length;
  const current =
    steps.find((step) => ['in_progress', 'inProgress', 'running'].includes(step.status)) ??
    steps.find((step) => step.status !== 'completed');
  return (
    <CollapsiblePrimitive.Root className="relay-plan-dock" open={open} onOpenChange={setOpen}>
      <CollapsiblePrimitive.Panel data-state={open ? 'open' : 'closed'}>
        <PlanEntry entry={entry} settled={false} />
      </CollapsiblePrimitive.Panel>
      <CollapsiblePrimitive.Trigger className="timeline-summary" data-state={open ? 'open' : 'closed'} type="button">
        <Icon icon={ListChecks} size={14} />
        <span className="relay-plan-count">
          {t('timeline.plan')} {completed}/{steps.length}
        </span>
        <span className="relay-plan-current">{current?.content.text}</span>
        <span
          role="progressbar"
          aria-label={t('timeline.plan')}
          aria-valuemin={0}
          aria-valuenow={completed}
          aria-valuemax={steps.length}
          className="relay-plan-progress"
        >
          <span style={{ width: `${steps.length ? (completed / steps.length) * 100 : 0}%` }} />
        </span>
        <Icon icon={ChevronRight} size={14} className="timeline-chevron" />
      </CollapsiblePrimitive.Trigger>
    </CollapsiblePrimitive.Root>
  );
}
function ToolEntry({
  entry,
  rail = false,
  project,
}: {
  entry: AgentTimelineEntry;
  rail?: boolean;
  project?: string | null;
}) {
  const [open, setOpen] = useState(false);
  const hasDetails = !!(
    entry.output?.text ||
    entry.input?.text ||
    entry.text ||
    entry.cwd ||
    entry.path ||
    entry.changes?.length ||
    entry.truncated ||
    entry.input?.truncated ||
    entry.output?.truncated
  );
  return (
    <div className="task-tool-row" data-failed={entry.status === 'failed' || undefined}>
      <Fold
        className="task-tool-entry"
        open={open}
        onChange={setOpen}
        expandable={hasDetails}
        summary={
          <>
            {!rail && <Icon icon={stepIcons[entry.type]} />}
            <ToolTitle entry={entry} project={project} />
            <span className="task-added">
              {entry.changes?.some((c) => c.added !== undefined) &&
                `+${entry.changes.reduce((n, c) => n + (c.added ?? 0), 0)}`}
            </span>
            <span className="task-removed">
              {entry.changes?.some((c) => c.removed !== undefined) &&
                `−${entry.changes.reduce((n, c) => n + (c.removed ?? 0), 0)}`}
            </span>
            <span>{entry.exitCode !== undefined && t('timeline.exitCode', { code: entry.exitCode })}</span>
          </>
        }
      >
        {!!entry.changes?.length && <ChangedFiles entries={[entry]} project={project || entry.cwd} cwd={entry.cwd} />}
        <ToolDetails entry={entry} project={project} />
      </Fold>
      {entry.status === 'failed' && (
        <p className="relay-error-line">
          {(entry.output?.text || entry.text || entry.title || '').split('\n').find((line) => line.trim())}
        </p>
      )}
    </div>
  );
}
function ToolSummary({ entries }: { entries: AgentTimelineEntry[] }) {
  const { parts, more, failed } = toolSummary(entries);
  const changes = entries.flatMap((entry) => entry.changes ?? []);
  const labels = parts.map(({ kind, count }) => t(`detail.tools.${kind}`, { count }));
  if (more) labels.push(t('detail.tools.more', { count: more }));
  return (
    <span className="task-tool-counts">
      <span className="task-tool-categories">{labels.join(' · ')}</span>
      {changes.some((change) => change.added !== undefined) && (
        <span className="task-added">+{changes.reduce((sum, change) => sum + (change.added ?? 0), 0)}</span>
      )}
      {changes.some((change) => change.removed !== undefined) && (
        <span className="task-removed">−{changes.reduce((sum, change) => sum + (change.removed ?? 0), 0)}</span>
      )}
      {failed > 0 && (
        <span className="task-tool-count" data-failed>
          {t('detail.tools.failed', { count: failed })}
        </span>
      )}
    </span>
  );
}
function ToolRun({ entries, project }: { entries: AgentTimelineEntry[]; project?: string | null }) {
  const [open, setOpen] = useState(false);
  if (entries.length === 1) {
    const single = entries[0];
    const icon =
      single.status === 'failed'
        ? CircleX
        : single.type === 'file'
          ? single.operation === 'read'
            ? FileSearch
            : FilePenLine
          : stepIcons[single.type];
    return (
      <RailStep icon={icon} phase={single.status === 'failed' ? 'failed' : single.type}>
        <ToolEntry entry={single} project={project} rail />
      </RailStep>
    );
  }
  return (
    <RailStep icon={Wrench} phase="tool">
      <Fold className="task-tool-run" open={open} onChange={setOpen} summary={<ToolSummary entries={entries} />}>
        <div className="task-tool-rows">
          {entries.map((entry) => (
            <ToolEntry key={entry.id} entry={entry} project={project} />
          ))}
        </div>
      </Fold>
    </RailStep>
  );
}
function liveToolLabel(entry: AgentTimelineEntry, project?: string | null) {
  if (entry.path && !entry.command)
    return <FilePath path={entry.path} project={project || entry.cwd} cwd={entry.cwd} />;
  return (
    toolTitle(entry) ||
    t(
      entry.type === 'file'
        ? 'activity.phase.file'
        : entry.type === 'command'
          ? 'activity.phase.command'
          : 'activity.phase.tool',
    )
  );
}
function LiveTool({ entry, now, project }: { entry: AgentTimelineEntry; now: number; project?: string | null }) {
  const [open, setOpen] = useState(true);
  const output = (entry.output?.text || entry.text || '').split('\n').slice(-8).join('\n').trim();
  const elapsed = entryDuration(entry, now);
  const phase = entry.type as 'command' | 'file' | 'tool';
  return (
    <RailStep icon={LoaderCircle} phase={phase} live>
      <div className="task-live-row" data-phase={phase}>
        <Fold
          open={open}
          onChange={setOpen}
          expandable={!!output}
          summary={
            <>
              <span className="task-live-label mono">
                <PhaseLabel phase={phase}>{liveToolLabel(entry, project)}</PhaseLabel>
              </span>
              {elapsed !== undefined && <time className="task-live-meta">{durationText(elapsed)}</time>}
            </>
          }
        >
          <pre className="task-live-log">{output}</pre>
        </Fold>
      </div>
    </RailStep>
  );
}
function LiveActivity({
  activity,
  now,
  project,
  elapsed,
}: {
  activity: NonNullable<ReturnType<typeof projectTurn>['activity']>;
  now: number;
  project?: string | null;
  elapsed?: number;
}) {
  if (activity.running.length) {
    const last = activity.running.at(-1)!;
    const entry =
      activity.running.length === 1
        ? last
        : {
            ...last,
            command: undefined,
            path: undefined,
            title: activity.running
              .map((row) => row.command || row.path || row.title)
              .filter(Boolean)
              .join(' · '),
            startedAt: activity.running[0].startedAt,
            output: {
              ...last.output!,
              text: activity.running
                .map((row) => row.output?.text || row.text || '')
                .filter(Boolean)
                .join('\n'),
            },
          };
    return <LiveTool entry={entry} now={now} project={project} />;
  }
  return (
    <RailStep icon={Brain} phase="thinking" live>
      <div className="task-live-row" data-phase="thinking">
        <div className="timeline-fold">
          <div className="timeline-summary">
            <span className="task-live-label" role="status">
              <PhaseLabel phase="thinking">{activity.thought || t('activity.phase.thinking')}</PhaseLabel>
            </span>
            {elapsed !== undefined && <time className="task-live-meta">{durationText(elapsed)}</time>}
          </div>
        </div>
      </div>
    </RailStep>
  );
}
function processLabel(duration?: number) {
  return duration === undefined ? t('detail.worked') : t('detail.workedFor', { duration: durationText(duration) });
}

type TurnProps = {
  narrow?: boolean;
  group: TimelineGroup;
  index: number;
  latest: boolean;
  current: boolean;
  live: boolean;
  agent: string;
  session: AgentActivitySession & { selectedTurnId?: string };
  now: number;
  status?: string;
  timing?: TurnTiming;
  summary?: DispatchSummary;
  onResume?: () => void;
  onRetry?: () => void;
  continuing?: boolean;
};
const sameEntries = (a: readonly AgentTimelineEntry[], b: readonly AgentTimelineEntry[]) =>
  a.length === b.length && a.every((entry, index) => entry === b[index]);
function sameTurn(a: TurnProps, b: TurnProps) {
  return (
    !a.live &&
    !b.live &&
    a.group.id === b.group.id &&
    sameEntries(a.group.entries, b.group.entries) &&
    a.index === b.index &&
    a.narrow === b.narrow &&
    a.latest === b.latest &&
    a.current === b.current &&
    a.agent === b.agent &&
    a.status === b.status &&
    a.timing?.startedAt === b.timing?.startedAt &&
    a.timing?.endedAt === b.timing?.endedAt &&
    a.session.id === b.session.id &&
    a.session.project === b.session.project &&
    a.session.selectedTurnId === b.session.selectedTurnId &&
    a.summary?.controlSource === b.summary?.controlSource &&
    a.summary?.caller?.agent === b.summary?.caller?.agent &&
    a.onResume === b.onResume &&
    a.onRetry === b.onRetry &&
    a.continuing === b.continuing
  );
}
const TurnCard = memo(function TurnCard({
  narrow,
  group,
  index,
  latest,
  current,
  live,
  agent,
  session,
  now,
  status,
  timing,
  summary,
  onResume,
  onRetry,
  continuing,
}: TurnProps) {
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const submissions = activityApprovals.use();
  const change = (id: string) => (open: boolean) => setExpanded((previous) => ({ ...previous, [id]: open }));
  const pending = live && pendingSessions(agent, session, group.entries, submissions).length > 0;
  const state = presentTaskState(status, live, pending);
  const outcomeIcon = state === 'failed' ? CircleX : state === 'interrupted' ? CirclePause : CircleCheck;
  const projection = projectTurn(group.entries, state);
  const { prompt, final, rows, activity } = projection;
  const duration = turnDuration(
    group.entries,
    now,
    live,
    latest && current ? session.turnStartedAt : undefined,
    timing,
  );
  const { controlSource: source, callerAgent } = resolveEffectiveSource({
    ...summary,
    controlSource: prompt?.controlSource ?? summary?.controlSource,
  });
  const workId = `process:${state}`,
    turnOpen =
      (session.selectedTurnId ? group.turnId === session.selectedTurnId : latest) ||
      pending ||
      (expanded.turn ?? false);
  const visibleRows = rows.filter(
    (row) =>
      row.kind !== 'entry' ||
      !(pending && row.entry.type === 'interaction' && !row.entry.response && row.entry.status !== 'completed'),
  );
  const newestNarration = [...group.entries].reverse().find((entry) => entry.type === 'text');
  const blocks: ReactNode[] = [];
  for (let i = 0; i < visibleRows.length; i++) {
    const row = visibleRows[i];
    if (row.kind !== 'tools') {
      blocks.push(
        <ProcessEntry
          key={row.id}
          entry={row.entry}
          agent={agent}
          session={session}
          streaming={live && row.entry === newestNarration && row.entry.status === 'running'}
        />,
      );
      continue;
    }
    blocks.push(<ToolRun key={row.id} entries={row.entries} project={session.project} />);
  }
  const agentLabel = name(orderedAgents().find((row) => row.agent === agent) ?? { agent });
  const process = (
    <section className="relay-work">
      {live && (
        <header className="relay-work-header">
          <span className="relay-work-brand">{icons[agent] && <BrandMark markup={icons[agent]} size={16} />}</span>
          <span className="relay-work-status">
            <strong>{agentLabel}</strong>
            {state === 'running' && <span className="relay-work-dot" aria-hidden="true" />}
            <span>{`${t(`detail.state.${state}`)}${duration !== undefined ? ` · ${durationText(duration)}` : ''}`}</span>
          </span>
        </header>
      )}
      <ol className="task-process-rows">
        {blocks}
        {activity && !pending && (
          <LiveActivity activity={activity} now={now} project={session.project} elapsed={duration} />
        )}
      </ol>
    </section>
  );
  const processSummary = (
    <span className="task-process-summary">
      <span>{processLabel(duration)}</span>
      <span>{t('detail.process.actions', { count: projection.actions })}</span>
      {!!projection.failed && state !== 'failed' && (
        <span data-failed>{t('detail.tools.failed', { count: projection.failed })}</span>
      )}
    </span>
  );
  const processOpenState = live || processOpen(state, expanded[workId]);
  const processTrigger = (
    <CollapsiblePrimitive.Trigger
      className="timeline-summary task-process-trigger"
      data-state={processOpenState ? 'open' : 'closed'}
      data-state-outcome={state}
      type="button"
    >
      <Icon icon={outcomeIcon} size={14} />
      {processSummary}
      <Icon icon={ChevronRight} size={12} className="timeline-chevron" />
    </CollapsiblePrimitive.Trigger>
  );
  const hasProcess = !!visibleRows.length || !!activity;
  return (
    <CollapsiblePrimitive.Root
      open={processOpenState}
      onOpenChange={change(workId)}
      render={
        <section
          className="task-turn"
          data-timeline-id={group.id}
          data-turn-collapsed={!turnOpen || undefined}
          onClick={(event) => {
            if (!turnOpen && !(event.target as Element).closest('button, a, input')) change('turn')(true);
          }}
        />
      }
    >
      {!latest && (
        <div className="task-turn-heading">
          <button
            type="button"
            className="task-previous-turn"
            data-state={state}
            aria-expanded={turnOpen}
            onClick={() => change('turn')(!turnOpen)}
          >
            <span className="task-previous-turn-badge">{t('relay.turn', { count: index + 1 })}</span>
            <RelayRoute source={source} callerAgent={callerAgent} agent={agent} marksOnly />
            {!turnOpen && (
              <span className="task-previous-turn-result">
                {final?.text?.trim().split('\n')[0] ||
                  [...group.entries]
                    .reverse()
                    .find((entry) => entry.type === 'error' || entry.status === 'failed')
                    ?.text?.split('\n')[0] ||
                  t(`detail.state.${state}`)}
              </span>
            )}
            {!turnOpen && <Icon icon={outcomeIcon} size={14} className="task-previous-turn-status" />}
            <time>{duration !== undefined && durationText(duration)}</time>
            <Icon icon={ChevronRight} size={14} className="timeline-chevron" />
          </button>
          {turnOpen && !!visibleRows.length && processTrigger}
        </div>
      )}
      {turnOpen && (
        <div className="task-turn-content">
          {prompt && <Prompt entry={prompt} agent={agent} followup={index > 0} summary={summary} />}
          {hasProcess &&
            (live ? (
              process
            ) : (
              <div className="task-process">
                {latest && processTrigger}
                <CollapsiblePrimitive.Panel data-state={processOpenState ? 'open' : 'closed'}>
                  {process}
                </CollapsiblePrimitive.Panel>
              </div>
            ))}
          {pending && (
            <TaskNeedsYou
              agent={agent}
              session={session}
              entries={group.entries}
              source={source}
              callerAgent={callerAgent}
              narrow={!!narrow}
              inline
            />
          )}
          {(state === 'failed' || state === 'interrupted') && (
            <TaskOutcome
              state={state}
              entries={group.entries}
              project={session.project}
              onResume={latest && current ? onResume : undefined}
              onRetry={latest && current ? onRetry : undefined}
              continuing={continuing}
              agent={agent}
              source={source}
            />
          )}
          <TaskReceiptHistory agent={agent} id={session.id} turnId={group.turnId} latest={latest} />
          {final && state !== 'failed' && state !== 'interrupted' && (
            <TaskReplyCard>
              <header>
                <RelayRoute
                  source={source}
                  callerAgent={callerAgent}
                  agent={agent}
                  reverse
                  tone="success"
                  label={t('relay.reply')}
                />
                <CopyReply text={final.text ?? ''} />
              </header>
              <TimelineMarkdown text={final.text ?? ''} />
              {final.truncated && <span className="timeline-meta">{t('timeline.truncated')}</span>}
              <footer>
                <ChangedFiles entries={group.entries} project={session.project} />
              </footer>
            </TaskReplyCard>
          )}
        </div>
      )}
    </CollapsiblePrimitive.Root>
  );
}, sameTurn);
export default function TimelineEntries({
  narrow,
  entries,
  agent,
  session,
  now,
  running = false,
  turnStatuses,
  turnTimings,
  turnDispatchSummaries,
  currentDispatchSummary,
  status,
  onResume,
  onRetry,
  continuing,
}: {
  narrow?: boolean;
  entries: AgentTimelineEntry[];
  agent: string;
  session: AgentActivitySession & { selectedTurnId?: string };
  now: number;
  running?: boolean;
  turnDispatchSummaries?: Record<string, DispatchSummary>;
  currentDispatchSummary?: DispatchSummary;
  turnStatuses?: Record<string, string>;
  status?: string;
  turnTimings?: Record<string, TurnTiming>;
  onResume?: () => void;
  onRetry?: () => void;
  continuing?: boolean;
}) {
  const groups = timelineGroups(entries);
  return (
    <TimelineResources agent={agent} id={session.id}>
      {groups.map((group, index) => {
        const latest = index === groups.length - 1;
        const current = !session.turnId || !group.turnId || group.turnId === session.turnId;
        const live = latest && current && running;
        return (
          <TurnCard
            narrow={narrow}
            key={group.id}
            group={group}
            index={index}
            latest={latest}
            current={current}
            live={live}
            agent={agent}
            session={session}
            now={live ? now : 0}
            status={
              (group.turnId ? turnStatuses?.[group.turnId] : undefined) ?? (latest && current ? status : undefined)
            }
            summary={
              (group.turnId ? turnDispatchSummaries?.[group.turnId] : undefined) ??
              (current ? currentDispatchSummary : undefined)
            }
            timing={group.turnId ? turnTimings?.[group.turnId] : undefined}
            onResume={latest && current ? onResume : undefined}
            onRetry={latest && current ? onRetry : undefined}
            continuing={latest && current ? continuing : undefined}
          />
        );
      })}
    </TimelineResources>
  );
}
