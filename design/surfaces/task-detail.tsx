import { Frame } from "adg";
import { BrandMark } from "../components/brand-mark";
import { DispatchSpec } from "../components/dispatch-spec";
import { IconButton } from "../components/icon-button";
import { PanelShell } from "../components/panel";
import { ProjectLabel } from "../components/project-path";
import { Tag } from "../components/tag";
import { RelayTimeline, StatePill, TimelineRail } from "../modules/timeline";
import { relayForms, taskDetailLayoutPreview } from "../fixtures/timeline";

import { EmptyTaskBody } from "../modules/tasks";

const existing = () => relayForms.map(({ name, state }) => (
  <Frame name={name} fixture={name} capture={{ selector: ".dialog:has(.task-detail-layer)", viewport: "1280x1100" }}>
    <RelayTimeline state={state} />
  </Frame>
));

function TaskDetailLayoutPreview() {
  const { title, elapsed, project, owner, steps } = taskDetailLayoutPreview;
  return (
    <PanelShell viewportHeight={800} height={646} className="overflow-hidden px-5 pt-[14px]">
      <header className="shrink-0">
        <div className="flex h-[34px] items-center gap-[6px]">
          <IconButton icon="arrow-left" label="返回" compact />
          <BrandMark brand="codex" size={14} />
          <span className="text-meta font-semibold text-text">Codex</span>
          <div className="ml-auto flex items-center gap-1.5">
            <IconButton icon="arrow-up-right" label="打开 Codex" />
            <IconButton icon="maximize-2" label="展开弹窗" />
          </div>
        </div>
        <div className="mt-[10px] flex min-w-0 items-baseline gap-3" data-adg-id="task-detail-title-row">
          <h2 className="min-w-0 flex-1 truncate text-body leading-6 font-[650] text-text">{title}</h2>
          <time className="shrink-0 whitespace-nowrap text-meta tabular-nums text-text-tertiary">{elapsed}</time>
        </div>
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <StatePill state="running">运行中</StatePill>
          <DispatchSpec model="GPT-6.2-Sol" effort="Medium" position={{ count: 5, index: 2 }} tier="ultrafast" />
          <ProjectLabel label="项目" name={project} path="/workspace/demo" />
          <span title={owner.detail} className="inline-flex min-w-0 max-w-full
            [&>[data-slot=badge]]:min-w-0 [&>[data-slot=badge]]:max-w-full
            [&>[data-slot=badge]]:rounded-pill [&>[data-slot=badge]]:px-[9px]">
            <Tag form="ownership" icon="monitor"><span className="truncate">{owner.label}</span></Tag>
          </span>
        </div>
        <div className="mt-3 flex gap-[6px] border-b border-border pb-3" aria-label="任务进度">
          <span className="h-1 flex-1 rounded-full bg-success" role="img" aria-label="第 1 轮已完成" />
          <span className="h-1 flex-1 rounded-full bg-success" role="img" aria-label="第 2 轮已完成" />
          <span className="h-1 flex-1 rounded-full bg-accent-text" role="img" aria-label="第 3 轮运行中" />
        </div>
      </header>
      <div data-adg-id="task-detail-timeline" className="flex min-h-0 flex-1 flex-col justify-end overflow-hidden py-4">
        <TimelineRail steps={steps} />
      </div>
    </PanelShell>
  );
}

export default () => [
  ...existing(),
  <Frame name="task-detail-empty-body" width={512} locale="zh-CN" fixture="task-detail-empty-body" capture={{ selector: '.timeline-entries > .task-empty-body', viewport: '1040x720' }}>
    <div className="flex h-[256px] w-full bg-surface-raised"><EmptyTaskBody state="empty" detail /></div>
  </Frame>,
  <Frame name="task-detail-running-layout" width={560} locale="zh-CN" fixture="task-detail-running-layout"
    capture={{ selector: ".dialog:has(.task-detail-layer)", viewport: "1280x800" }}>
    <TaskDetailLayoutPreview />
  </Frame>,
];
