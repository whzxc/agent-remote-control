import type { ReactNode } from "react";
import { Tag } from "../components/tag";
import { Card } from '../components/card';
export function TaskReplyCard({ children }: { children: ReactNode }) {
  return <Card variant="reply" padded className="border border-border bg-transparent text-small leading-[22px]">{children}</Card>;
}
export function ContentProse({ children }: { children: ReactNode }) {
  return <div className="min-w-0 text-small leading-[22px]">{children}</div>;
}
export function PlanContent({ children }: { children: ReactNode }) {
  return <section className="text-small text-text-secondary">{children}</section>;
}
import { stateForms, messageForms, messageExample } from '../fixtures/task-presentation';
export type TaskState = "running" | "waiting" | "done" | "failed" | "stopped";
export function StatePill({
  state,
  children,
  className: extra = "",
}: {
  state: TaskState;
  children?: ReactNode;
  className?: string;
}) {
  const paint = {
    running:
      "relative isolate border border-accent-text/20 before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] " +
      "before:bg-accent-text before:opacity-15 text-accent-text",
    waiting:
      "relative isolate border border-warning/25 before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] " +
      "before:bg-warning before:opacity-15 text-warning",
    done:
      "relative isolate border border-success/25 before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] " +
      "before:bg-success before:opacity-15 text-success",
    failed:
      "relative isolate border border-danger/25 before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] " +
      "before:bg-danger before:opacity-15 text-danger",
    stopped:
      "relative isolate border border-border before:absolute before:inset-0 before:-z-10 before:rounded-[inherit] " +
      "before:bg-text-tertiary before:opacity-12 text-text-tertiary",
  };
  return (
    <span
      className={`inline-flex items-center gap-[5px] h-6 pl-[9px] pr-[10px] rounded-(--radius-pill)
        text-meta font-semibold ${paint[state]} ${extra}`}
    >
      <span className="size-[6px] rounded-[3px] bg-current" />
      {children}
    </span>
  );
}
export function TaskMessage({
  text,
  children,
  queued = false,
  status,
  className: extra = "",
}: {
  text?: string;
  children?: ReactNode;
  queued?: boolean;
  status?: string;
  className?: string;
}) {
  return (
    <div
      className={`flex w-full flex-col gap-[18px] rounded-card bg-surface-sunken px-4 py-[15px] text-text ${extra}`}
    >
      <p className="text-small leading-4">{text ?? children}</p>
      {(status || queued) && (
        <span className="self-end text-meta leading-[14px] text-text-secondary">
          {status || "Queued"}
        </span>
      )}
    </div>
  );
}

export function TimelineRailStep({ children }: { children: ReactNode }) {
  return <li className="relative flex gap-[10px] min-w-0"><span className="grid size-5 shrink-0 place-items-center rounded-full bg-surface-raised text-phase-command"><Icon name="terminal" size={13}/></span><div className="flex-1 min-w-0">{children}</div></li>;
}
export function TurnProgress() {
  return <div className="flex gap-1"><div className="h-[3px] flex-1 rounded bg-success"/><div className="h-[3px] flex-1 rounded bg-accent-text"/></div>;
}
export function TimelineSurface({ children, className: extra = '' }: { children: ReactNode; className?: string }) { return <section className={extra}>{children}</section>; }

import { Frame, Icon } from "adg";
import { PanelShell } from "../components/panel";
import { BrandMark } from "../components/brand-mark";
import { IconButton } from "../components/icon-button";
import { Button } from "../components/button";
import { FilePath, ProjectLabel } from "../components/project-path";
import { DispatchSpec } from '../components/dispatch-spec';
import { PermissionCard, RequestRouting } from '../components/request';
import { timelineTask as task, relayParties, relayCopy, relayTurns, relaySteps, relayPlan, relayReply, relayFailure } from '../fixtures/timeline';
import { taskDispatch } from "../fixtures/task-presentation";

export type RelayKind = 'dispatch' | 'followup' | 'queued' | 'local';
export type RelayStep = { kind: 'thought' | 'say' | 'tools' | 'edit' | 'failed' | 'live' | 'thinking' | 'request' | 'answered'; label?: string; meta?: string; detail?: string[]; target?: string; added?: number; removed?: number; expanded?: boolean; streaming?: boolean; by?: string };
type RelayParty = { name: string; brand: "claude" | "codex" };
const { source, agent } = relayParties;

/** Directional address shared by relay messages, replies, requests and the task header. */
export function RelayRoute({ from = source, to = agent, label, time, tone }: {
  from?: RelayParty; to?: RelayParty; label?: string; time?: string; tone?: "warning" | "danger" | "success";
}) {
  const pill = tone === "danger"
    ? "border border-danger/25 bg-danger/10 text-danger"
    : tone === "warning"
      ? "border border-warning/25 bg-warning/10 text-warning"
      : tone === "success"
        ? "border border-success/25 bg-success/10 text-success"
        : "bg-surface-sunken text-text-secondary";
  return (
    <div className="flex min-w-0 flex-1 items-center gap-[6px] text-meta leading-4 text-text-secondary"
      aria-label={`${from.name} → ${to.name}${label ? ` · ${label}` : ""}`}>
      <BrandMark brand={from.brand} size={14} />
      <strong className="font-semibold text-text">{from.name}</strong>
      <Icon name="arrow-right" size={11} className="text-text-tertiary" />
      <BrandMark brand={to.brand} size={14} />
      <span className="text-text">{to.name}</span>
      {label && (
        <span className={`rounded-full px-[7px] py-[1px] text-caption leading-4 font-semibold ${pill}`}>
          {label}
        </span>
      )}
      {time && <span className="ml-auto tabular-nums text-text-tertiary">{time}</span>}
    </div>
  );
}

/** A controller instruction with a directional route. */
export function RelayMessage({ kind = "followup", text = relayTurns.second.prompt, time = relayTurns.second.time }: {
  kind?: RelayKind; text?: string; time?: string;
}) {
  const local = kind === "local", queued = kind === "queued";
  return (
    <article className={`overflow-hidden rounded-card px-4 py-3 ${
      queued
        ? "border border-dashed border-warning/45 bg-warning/5"
        : "border border-border bg-surface-subtle"
    }`}>
      {local ? (
        <div className="flex items-center gap-[6px] text-meta leading-4 text-text-secondary">
          <Icon name="user-round" size={13} className="text-text-tertiary" />
          <span className="font-semibold text-text">{relayCopy.kind.local}</span>
          <span className="ml-auto tabular-nums text-text-tertiary">{time}</span>
        </div>
      ) : <RelayRoute label={relayCopy.kind[kind]} tone={queued ? "warning" : undefined} time={time} />}
      <p className={`mt-2 text-small leading-6 ${queued ? "text-text-secondary" : "text-text"}`}>{text}</p>
    </article>
  );
}

const stepIcon: Record<RelayStep["kind"], [string, string]> = {
  thought: ["brain", "bg-phase-thinking/15 text-phase-thinking"],
  thinking: ["brain", "bg-phase-thinking/15 text-phase-thinking"],
  say: ["", "bg-role-agent/15"],
  tools: ["file-search", "bg-phase-file/15 text-phase-file"],
  edit: ["file-pen-line", "bg-phase-file/15 text-phase-file"],
  failed: ["circle-x", "bg-danger/15 text-danger"],
  live: ["loader-circle", "bg-role-agent/15 text-role-agent"],
  request: ["shield-alert", "bg-warning/15 text-warning"],
  answered: ["shield-check", "bg-success/15 text-success"],
};

/** One executor row on the work rail: thought, narration, tool, edit, failure, live work or request. */
export function TimelineStep({ step }: { step: RelayStep }) {
  const [icon, paint] = stepIcon[step.kind];
  const live = step.kind === "live" || step.kind === "thinking";
  const disclose = step.kind !== "say" && !live && step.kind !== "request";
  return (
    <li className="relative flex gap-[10px] not-last:after:absolute not-last:after:left-[9px] not-last:after:top-[22px]
      not-last:after:-bottom-[10px] not-last:after:w-[2px] not-last:after:rounded-[1px] not-last:after:bg-border-strong/75">
      <span className={`relative z-1 grid shrink-0 place-items-center rounded-full ${paint} ${
        step.kind === "say" ? "m-[3px] mt-[5px] size-[14px]" : "size-5"
      }`}>
        {step.kind === "say" ? <span className="size-[6px] rounded-full bg-role-agent" /> :
          <Icon name={icon} size={12} className="[stroke-width:2.5]" />}
      </span>
      <div className="flex min-w-0 flex-1 flex-col">
        {step.kind === "say" ? (
          <p className="text-small leading-6 text-text">
            {step.label}
            {step.streaming && <span aria-hidden="true"
              className="ml-[2px] inline-block h-[15px] w-[2px] translate-y-[2px] rounded-[1px] bg-role-agent" />}
          </p>
        ) : (
          <div className="flex min-h-5 min-w-0 items-center gap-2 text-small leading-5">
            <span className={`flex min-w-0 flex-1 items-center gap-[6px]
              ${step.kind === "failed" ? "text-danger" : step.kind === "request" ? "text-warning" : "text-text-secondary"}`}>
              {step.kind === "answered" && step.by && <BrandMark brand={source.brand} size={13} />}
              {step.kind === "request" || step.kind === "answered" || step.kind === "edit"
                ? <span className={`shrink-0 ${step.kind === "request" ? "font-semibold" : ""}`}>
                  {step.by ? `${step.by} ${step.label}` : step.label}</span> : null}
              {step.kind === "request" || step.kind === "answered" ? <span className="shrink-0">·</span> : null}
              {step.target ? (
                <code className={`min-w-0 truncate font-mono text-meta ${
                  step.kind === "failed"
                    ? "text-danger font-medium"
                    : step.kind === "edit"
                      ? "rounded-disclosure bg-surface-sunken px-[6px] py-[1px] text-text"
                      : step.kind === "live"
                        ? "font-semibold text-text"
                        : "text-text"
                }`}>{step.target}</code>
              ) : step.kind !== "edit" && step.kind !== "request" && step.kind !== "answered" && (
                <span className={`min-w-0 truncate ${step.kind === "thinking" ? "font-semibold text-text" : "text-text"}`}>
                  {step.label}
                </span>
              )}
              {step.added !== undefined && <span className="shrink-0 font-mono text-meta text-success">+{step.added}</span>}
              {step.removed !== undefined && <span className="shrink-0 font-mono text-meta text-danger">−{step.removed}</span>}
            </span>
            {step.meta && (
              <span className={`shrink-0 tabular-nums text-meta ${
                live
                  ? "rounded-full bg-role-agent/12 px-[7px] py-[1px] font-mono text-caption font-semibold text-role-agent"
                  : step.kind === "failed"
                    ? "text-danger"
                    : "text-text-tertiary"
              }`}>{step.meta}</span>
            )}
            {disclose && <Icon name={step.expanded ? "chevron-down" : "chevron-right"} size={12}
              className="shrink-0 text-text-tertiary" />}
          </div>
        )}
        {step.detail && (step.kind !== "thought" || step.expanded) && (
          <div className={`mt-[6px] flex flex-col font-mono text-meta leading-5 ${
            step.kind === "thought"
              ? "border-l-2 border-phase-thinking/35 pl-3 font-sans text-small leading-5 text-text-secondary"
              : step.kind === "failed"
                ? "rounded-field border border-danger/25 bg-danger/8 px-3 py-2 text-danger"
                : step.kind === "live"
                  ? "rounded-field border border-role-agent/25 bg-surface-subtle px-3 py-2 text-text-secondary"
                  : "rounded-field bg-surface-sunken px-3 py-2 text-text-tertiary"
          }`}>
            {step.detail.map((line) => <span className="truncate">{line}</span>)}
          </div>
        )}
      </div>
    </li>
  );
}

/** The executor's work stream between a relay message and its reply. */
export function TimelineRail({ steps, status, live = false }: {
  steps: readonly RelayStep[]; status?: string; live?: boolean;
}) {
  return (
    <section className="flex flex-col gap-3" aria-label={`${agent.name} ${status ?? ""}`}>
      {status && (
        <header className="flex h-5 items-center gap-[10px]">
          <span className="grid size-5 place-items-center"><BrandMark brand={agent.brand} size={16} /></span>
          <span className="flex items-center gap-[6px] text-meta leading-4 text-text-secondary">
            <strong className="font-semibold text-text">{agent.name}</strong>
            {live && <span className="size-[6px] rounded-full bg-role-agent" />}
            <span>{status}</span>
          </span>
        </header>
      )}
      <ol className="flex flex-col gap-3">
        {steps.map((step) => <TimelineStep step={step} />)}
      </ol>
    </section>
  );
}

/** Completed or failed work collapses to duration and counts; opening it reveals the rail. */
export function TimelineFold({ failed = false, expanded = false }: { failed?: boolean; expanded?: boolean }) {
  return (
    <button aria-expanded={expanded} className={`flex w-fit items-center gap-2 rounded-full border px-[10px] py-1 text-meta leading-4 ${
      failed
        ? "border-danger/25 bg-danger/8 text-danger"
        : "border-border bg-surface-subtle/75 text-text-secondary"
    }`}>
      <Icon name={failed ? "circle-x" : "circle-check"} size={14} className={failed ? "text-danger" : "text-success"} />
      <span>{failed ? relayCopy.failedFold : relayCopy.worked}</span>
      <Icon name={expanded ? "chevron-down" : "chevron-right"} size={12} className="text-text-tertiary" />
    </button>
  );
}

function RelayChanges() {
  return (
    <div className="flex items-center gap-[6px] text-meta leading-4 text-text-secondary">
      <Icon name="git-compare-arrows" size={14} className="shrink-0 text-text-tertiary" />
      <span>{relayCopy.changes}</span>
      <span className="text-text-tertiary">·</span>
      <span className="rounded-disclosure bg-surface-sunken px-[6px] py-[1px] text-text">
        <FilePath directory="" filename={relayReply.file} fullPath={`/workspace/acceptance/${relayReply.file}`} />
      </span>
      <span className="font-mono text-success">+12</span>
      <span className="font-mono text-danger">−3</span>
    </div>
  );
}

/** The executor's final reply, addressed back to the controller. */
export function RelayReply() {
  return (
    <article className="relative overflow-hidden rounded-card border border-border bg-surface p-4 shadow-sm">
      <header className="flex items-center gap-2">
        <RelayRoute from={agent} to={source} label={relayCopy.reply} tone="success" />
        <IconButton icon="copy" label={relayCopy.copy} compact />
      </header>
      <p className="mt-2 text-small leading-6 text-text">{relayReply.lead}</p>
      <div className="mt-3 overflow-hidden rounded-field border border-border bg-surface-subtle/60">
        <table className="w-full text-small leading-4">
          <tbody>
            {relayReply.results.map((row, i) => (
              <tr className={i === 0 ? "border-b border-border bg-surface-subtle font-semibold text-text" : "border-t border-border/60"}>
                {row.map((cell) => <td className="w-1/2 px-3 py-2">{cell}</td>)}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <ul className="mt-3 flex flex-col gap-1 pl-4 text-small leading-6 text-text">
        {relayReply.bullets.map((line) => <li className="list-disc">{line}</li>)}
      </ul>
      <footer className="mt-3 border-t border-border pt-3"><RelayChanges /></footer>
    </article>
  );
}

/** A request travels back to the controller unless someone answers it here first. */
export function RelayRequest() {
  return (
    <article className="flex flex-col gap-3 overflow-hidden rounded-card border border-warning/35 bg-surface-subtle/75 p-3">
      <div className="px-1 pt-[2px]">
        <RelayRoute from={agent} to={source} label={relayCopy.request} tone="warning" />
      </div>
      <PermissionCard />
      <div className="px-1">
        <RequestRouting inline status={relayCopy.routing} resumeLabel={relayCopy.pause}
          handoffLabel={relayCopy.handoff} />
      </div>
    </article>
  );
}

/** Turn failure stays in the turn and keeps the failed command one click away. */
export function RelayFailure() {
  return (
    <article className="flex flex-col gap-3 overflow-hidden rounded-card border border-danger/40 bg-surface p-4 shadow-sm">
      <RelayRoute from={agent} to={source} label={relayCopy.failed} tone="danger" />
      <p className="text-small leading-6 text-text">{relayFailure.message}</p>
      <div className="flex flex-col gap-2 rounded-field bg-surface-subtle px-3 py-[10px]">
        <p className="text-meta leading-5 text-text-secondary">{relayFailure.retained}</p>
        <RelayChanges />
      </div>
      <div className="flex gap-2 pt-1">
        <Button className="px-5">{relayCopy.retry}</Button>
        <Button variant="ghost">{relayCopy.copyLog}</Button>
      </div>
    </article>
  );
}

/** Live plan pinned to the panel footer while a turn runs; it expands upward. */
export function TimelinePlanDock({ expanded = false }: { expanded?: boolean }) {
  const plan = relayPlan;
  return (
    <div className="flex flex-col gap-2 border-t border-border pt-3">
      {expanded && (
        <ol className="flex flex-col gap-[6px] rounded-field border border-border bg-surface-subtle/70 px-3 py-[10px]"
          aria-label={relayCopy.plan}>
          {plan.items.map((item) => (
            <li className="flex items-center gap-2 text-small leading-5">
              <Icon size={14} name={item.status === "completed" ? "circle-check" : "circle-dot"}
                className={item.status === "completed" ? "text-success" : "text-role-agent"} />
              <span className={item.status === "completed" ? "text-text-secondary" : "font-semibold text-text"}>
                {item.text}
              </span>
            </li>
          ))}
        </ol>
      )}
      <button aria-expanded={expanded} className="flex h-6 w-full items-center gap-3">
        <Icon name="list-checks" size={14} className="text-role-agent" />
        <span className="shrink-0 text-meta tabular-nums text-text-secondary">
          {relayCopy.plan} {plan.completed}/{plan.total}
        </span>
        <span className="min-w-0 flex-1 truncate text-left text-small font-semibold text-text">{plan.current}</span>
        <span role="progressbar" aria-valuenow={plan.completed} aria-valuemax={plan.total}
          className="h-1 w-16 overflow-hidden rounded-full bg-surface-sunken">
          <span className="block h-full rounded-full bg-role-agent" style={{ width: `${(plan.completed / plan.total) * 100}%` }} />
        </span>
        <Icon name={expanded ? "chevron-down" : "chevron-up"} size={14} className="text-text-secondary" />
      </button>
    </div>
  );
}

/** Earlier turns collapse to one row: route, outcome and duration. */
export function TimelineEarlierTurn({ state = "done", turn = relayCopy.turn }: { state?: "done" | "failed" | "interrupted"; turn?: string } = {}) {
  const outcome = {
    done: { icon: "circle-check", color: "text-success", result: relayTurns.first.result },
    failed: { icon: "circle-x", color: "text-danger", result: relayTurns.first.failed },
    interrupted: { icon: "circle-pause", color: "text-warning", result: relayCopy.state.interrupted },
  } as const;
  const { icon, color, result } = outcome[state];
  const time = state === "interrupted" ? relayCopy.interruptedTurnTime : relayCopy.turnTime;
  return (
    <button aria-expanded="false"
      className="flex w-full items-center gap-[10px] rounded-field border border-border/70 bg-surface-subtle/80 px-3 py-[9px] text-left">
      <span className="shrink-0 rounded-disclosure bg-surface-sunken px-[6px] py-[2px]
        text-caption font-semibold tabular-nums text-text-secondary">
        {turn}
      </span>
      <span className="flex shrink-0 items-center gap-[3px]" aria-label={`${source.name} → ${agent.name}`}>
        <BrandMark brand={source.brand} size={12} />
        <Icon name="arrow-right" size={10} className="text-text-tertiary" />
        <BrandMark brand={agent.brand} size={12} />
      </span>
      <span className="min-w-0 flex-1 truncate text-small text-text">{result}</span>
      <Icon name={icon} size={14} className={`shrink-0 ${color}`} />
      <span className="shrink-0 text-meta tabular-nums text-text-tertiary">{time}</span>
      <Icon name="chevron-right" size={14} className="shrink-0 text-text-secondary" />
    </button>
  );
}

const s = relaySteps;
/** Task detail: relay header, flat work rail and directional messages. */
export function HandbackStatus({ state }: { state: "running" | "held" | "returned" }) {
  return <>
    <Tag form="ownership" icon="monitor">{state === "running" ? "窗口已关闭，任务仍在运行" :
      state === "held" ? "写入锁仍被占用 · 共享 App Server，客户端未知" : "已交还"}</Tag>
    {state === "running" && <Button>重新打开窗口</Button>}
  </>;
}
export function RelayTimeline({ state, handback }: { state: "running" | "waiting" | "done" | "failed"; handback?: "running" | "held" | "returned" }) {
  const failed = state === "failed", done = state === "done", waiting = state === "waiting";
  const bars = failed ? ["bg-danger"] : ["bg-success", done ? "bg-success" : waiting ? "bg-warning" : "bg-accent-text"];
  return (
    <PanelShell viewportHeight={1100} className="overflow-hidden px-6 pb-5 pt-[13px]">
      <header className="flex h-[34px] shrink-0 items-center gap-2">
        <Icon name="arrow-left" size={16} />
        <RelayRoute />
        <IconButton icon="maximize-2" label="Expand" />
      </header>
      <div className="mt-[10px] flex min-w-0 shrink-0 items-baseline gap-3">
        <h2 className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap text-body leading-6 font-[650] [scrollbar-width:none]">
          {task.title}
        </h2>
        <time className="shrink-0 whitespace-nowrap text-meta tabular-nums text-text-tertiary">{relayCopy.duration[state]}</time>
      </div>
      <div className="mt-3 flex shrink-0 flex-wrap items-center gap-2">
        <StatePill className="pr-[10px]" state={state}>{relayCopy.state[state]}</StatePill>
        <DispatchSpec {...taskDispatch} />
        {handback && <HandbackStatus state={handback} />}
        <ProjectLabel label="项目" name={agent.workspace} path="/workspace/acceptance" />
      </div>
      <div className="mt-3 flex shrink-0 gap-[6px] border-b border-border pb-3">
        {bars.map((paint) => <span className={`h-1 flex-1 rounded-full ${paint}`} />)}
      </div>
      <TimelineSurface className="mt-4 flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto">
        {!failed && <TimelineEarlierTurn />}
        <RelayMessage kind={failed ? "dispatch" : "followup"} text={failed ? relayTurns.second.prompt : undefined} />
        {state === "running" && (
          <TimelineRail live status={`${relayCopy.working} · 1 分 12 秒`}
            steps={[s.thought, s.say, s.tools, s.edit, s.failed, s.recover, s.live]} />
        )}
        {waiting && (
          <>
            <TimelineRail status={`${relayCopy.state.waiting} · 1 分 43 秒`}
              steps={[s.thought, s.say, s.tools, s.edit, s.request]} />
            <RelayRequest />
          </>
        )}
        {done && (<><TimelineFold /><RelayReply /></>)}
        {failed && (
          <>
            <TimelineFold failed expanded />
            <TimelineRail steps={[s.thought, s.tools, s.edit, { ...s.stopped }]} />
            <RelayFailure />
          </>
        )}
      </TimelineSurface>
      {(state === "running" || waiting) && <div className="mt-4 shrink-0"><TimelinePlanDock /></div>}
    </PanelShell>
  );
}

export default () => [
  <Frame name="desktop-backend-arc" width={200} fixture="task-owner-backend-arc" capture={{selector:'[data-dispatch-backend="arc"]'}}>
    <Tag form="ownership" icon="monitor">ARC App Server</Tag>
  </Frame>,
  <Frame name="desktop-backend-shared" width={340} fixture="task-owner-backend-shared" capture={{selector:'[data-dispatch-backend="shared"]'}}>
    <Tag form="ownership" icon="monitor">共享 Codex 后台 · 无法连接 ARC App Server</Tag>
  </Frame>,
  <Frame name="desktop-handback-running" width={440}>
    <div className="flex items-center gap-2"><HandbackStatus state="running" /></div>
  </Frame>,
  <Frame name="desktop-handback-held" width={440}><HandbackStatus state="held" /></Frame>,

  <Frame name="relay-route" width={420}><RelayRoute label={relayCopy.kind.dispatch} time="13:58" /></Frame>,
  ...(["dispatch", "queued", "local"] as const).map((kind) => (
    <Frame name={`relay-message-${kind}`} width={512}>
      <div className="w-full bg-surface-raised">
        <RelayMessage kind={kind} text={kind === "queued" ? relayTurns.queued.prompt : undefined}
          time={kind === "queued" ? relayTurns.queued.time : undefined} />
      </div>
    </Frame>
  )),
  ...([
    ["thought", s.thought], ["thought-expanded", { ...s.thought, expanded: true }], ["thinking", s.thinking],
    ["say", s.say], ["say-streaming", s.streaming], ["tools", s.tools], ["edit", s.edit], ["failed", s.failed],
    ["live", s.live], ["request", s.request], ["answered", s.answered], ["answered-unknown", s.answeredUnknown],
  ] as const).map(([name, step]) => (
    <Frame name={`timeline-step-${name}`} width={512}>
      <ol className="w-full bg-surface-raised"><TimelineStep step={step} /></ol>
    </Frame>
  )),
  <Frame name="timeline-rail" width={512}>
    <div className="w-full bg-surface-raised">
      <TimelineRail live status={`${relayCopy.working} · 1 分 12 秒`} steps={[s.thought, s.say, s.tools, s.edit, s.live]} />
    </div>
  </Frame>,
  <Frame name="timeline-fold" width={512}><div className="w-full bg-surface-raised"><TimelineFold /></div></Frame>,
  <Frame name="timeline-fold-failed" width={512}>
    <div className="w-full bg-surface-raised"><TimelineFold failed expanded /></div>
  </Frame>,
  <Frame name="relay-reply" width={512}><div className="w-full bg-surface-raised"><RelayReply /></div></Frame>,
  <Frame name="relay-request" width={512}><div className="w-full bg-surface-raised"><RelayRequest /></div></Frame>,
  <Frame name="relay-failure" width={512}><div className="w-full bg-surface-raised"><RelayFailure /></div></Frame>,
  <Frame name="timeline-plan-dock" width={512}><div className="w-full bg-surface-raised"><TimelinePlanDock /></div></Frame>,
  <Frame name="timeline-plan-dock-expanded" width={512}>
    <div className="w-full bg-surface-raised"><TimelinePlanDock expanded /></div>
  </Frame>,
  <Frame name="timeline-earlier-turn" width={512}>
    <div className="w-full bg-surface-raised"><TimelineEarlierTurn /></div>
  </Frame>,
  <Frame name="timeline-earlier-turn-failed" width={310} fixture="timeline-history-outcomes"
    capture={{ selector: '.task-turn:has(.task-previous-turn[data-state="failed"])', viewport: "390x844" }}>
    <div className="w-full bg-surface-raised"><TimelineEarlierTurn state="failed" /></div>
  </Frame>,
  <Frame name="timeline-earlier-turn-interrupted" width={310} fixture="timeline-history-outcomes"
    capture={{ selector: '.task-turn:has(.task-previous-turn[data-state="interrupted"])', viewport: "390x844" }}>
    <div className="w-full bg-surface-raised"><TimelineEarlierTurn state="interrupted" turn={relayCopy.secondTurn} /></div>
  </Frame>,
];
