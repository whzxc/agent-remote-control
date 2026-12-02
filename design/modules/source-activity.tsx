import type { ReactNode } from "react";
import { Frame } from "adg";
import { Notice as KitNotice, cn } from "@/components/kit";
import { noticeExample } from "../fixtures/feedback";
import { TaskCard } from '../components/task-card';
import { origins } from "../fixtures/tasks";
import { sourceDispatches, sourceHistory, attentionGroupTitles } from "../fixtures/source-activity";
import { Button } from "../components/button";

export function SourceTaskGroups({ history = false }: { history?: boolean }) {
  return (
    <div className="flex flex-col gap-4">
      {(history ? sourceHistory : sourceDispatches).map(group => {
        const headingPaint = attentionGroupTitles.includes(group.title) ? "text-warning" : "text-text-secondary";
        return (
          <section className="flex flex-col gap-2">
            <h3 className={`flex gap-[6px] text-meta leading-4 font-semibold ${headingPaint}`}>
              {group.title}<span className="text-text-tertiary">{group.rows.length}</span>
            </h3>
            {group.rows.map(([title, meta, tone, icon]) => (<>
              <TaskCard form={group.title === 'Yesterday' ? 'summary' : 'detail'} task={{
                id: title, title, node: 'codex', group: tone === 'thinking' || tone === 'file' ? 'running' : tone === 'warning' ? 'needs-me' : 'recent',
                state: meta, icon, origin: meta.startsWith('claude') ? origins.localClaude : origins.local,
                detail: title.startsWith('Submission') || title === 'Prepare Desktop for dispatch' ? '' : meta.split(' · ')[1],
                activity: title.startsWith('Submission') || title === 'Prepare Desktop for dispatch' ? meta.split(' · ')[1] : undefined,
                phase: tone === 'thinking' ? 'thinking' : tone === 'file' ? 'file' : undefined,
              }} />
              {title === 'Prepare Desktop for dispatch' && <Notice title={title} tone="warning" actionBelow action={
                <div className="flex flex-wrap gap-2">
                  <Button>Cancel</Button><Button>Restart Desktop</Button><Button>Use independent instance once</Button>
                </div>
              }>Restarting Desktop (PID 123) can interrupt running tasks.</Notice>}
            </>))}
          </section>
        );
      })}
    </div>
  );
}

export function Notice({
  children,
  title,
  tone = "danger",
  action,
  actionBelow = false,
  layout = "inline",
  compact = false,
  elevated = false,
  className: extra = "",
}: {
  children?: ReactNode;
  title?: ReactNode;
  tone?: "danger" | "warning" | "success";
  action?: ReactNode;
  actionBelow?: boolean;
  layout?: "inline" | "stacked";
  compact?: boolean;
  elevated?: boolean;
  className?: string;
}) {
  return (
    <KitNotice
      tone={tone}
      title={title}
      action={action}
      actionBelow={actionBelow}
      layout={layout}
      compact={compact}
      elevated={elevated}
      className={cn(layout === "stacked" && "w-auto", extra)}
    >
      {children}
    </KitNotice>
  );
}

export default () => [
  ...[false, true].map((history) => (
  <Frame name={history ? "history" : "dispatches"} width={440}>
    <div className="w-full bg-surface-raised"><SourceTaskGroups history={history} /></div>
  </Frame>
)),
  <Frame key="danger" name="notice-danger" width={560}>
    <Notice
      title={noticeExample.title}
      action={<Button icon="copy">{noticeExample.copy}</Button>}
    >
      <p className="text-text">{noticeExample.detail}</p>
      <div className="mt-[2px] font-mono text-caption leading-4 text-text-secondary">
        {noticeExample.diagnostic.map((line, i) => (
          <div key={i}>{line}</div>
        ))}
      </div>
    </Notice>
  </Frame>,
];
