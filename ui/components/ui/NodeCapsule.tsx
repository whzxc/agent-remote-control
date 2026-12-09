export type { NodeTaskState } from '../../state/activityModel';
import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { integrateSpring } from '../../topology/spring';
import {
  Brain,
  CirclePause,
  CircleX,
  Clock3,
  Ellipsis,
  FilePenLine,
  FileSearch,
  Loader,
  ShieldAlert,
  Terminal,
  Wrench,
} from 'lucide-react';
import { Icon, Tooltip } from './index';
import { useMedia } from '../../state/hooks';
import { t } from '../../i18n';
import type { AgentIconReading } from '../../subscriptions/agent-icon';
import { capsuleItems, type NodeTaskState } from '../../state/activityModel';
import { CapsuleRingView } from './CapsuleRingView';
import './NodeCapsule.css';

export const taskPhaseIcons = {
  reading: FileSearch,
  editing: FilePenLine,
  command: Terminal,
  tool: Wrench,
  thinking: Brain,
  waiting: Clock3,
  running: Loader,
};
export function NodeCapsule({
  label,
  state,
  graphic,
  mark,
  neutralRing,
  readings,
  used,
  compact = false,
  wing = 'right',
  expanded,
  onOpen,
  onTasks,
  onWidth,
  onMove,
}: {
  neutralRing?: boolean;
  label: string;
  state: NodeTaskState;
  graphic: ReactNode;
  mark?: ReactNode;
  readings?: readonly AgentIconReading[];
  used?: boolean;
  compact?: boolean;
  wing?: 'left' | 'right';
  expanded?: boolean;
  onOpen: () => void;
  onTasks: () => void;
  onWidth?: (width: number) => void;
  onMove?: (by: number) => void;
}) {
  const items = capsuleItems(state, compact),
    target = 48 + 28 * items.length;
  const reduced = useMedia('(prefers-reduced-motion: reduce)');
  const spring = useRef({ x: target, v: 0, t: target });
  const [animatedWidth, setAnimatedWidth] = useState(target);
  useLayoutEffect(() => {
    spring.current.t = target;
    if (reduced) {
      spring.current = { x: target, v: 0, t: target };
      setAnimatedWidth(target);
      return;
    }
    let frame = 0,
      previous = performance.now();
    const step = (now: number) => {
      const moving = integrateSpring(spring.current, Math.min(0.032, (now - previous) / 1000), 210, 26);
      previous = now;
      setAnimatedWidth(Math.max(48, spring.current.x));
      if (moving) frame = requestAnimationFrame(step);
    };
    frame = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame);
  }, [target, reduced]);
  const width = reduced ? target : animatedWidth;
  useLayoutEffect(() => onWidth?.(width), [width, onWidth]);
  const summary = [
    state.attention ? t('homepage.attentionCount', { count: state.attention }) : '',
    state.exception ? t(`detail.state.${state.exception}`) : '',
    state.running ? t('homepage.runningCount', { count: state.running }) : '',
    state.unread ? t('homepage.unreadCount', { count: state.unread }) : '',
    ...state.steps.map((step) => t(`homepage.${step ?? 'running'}`)),
  ]
    .filter(Boolean)
    .join(', ');
  const mirror = wing === 'left',
    active = target > 48 || width > 48.1;
  const quota = readings?.map((reading) => reading.label).join(' · ') || undefined;
  return (
    <span className="node-capsule-anchor" data-wing={wing}>
      <span className="node-capsule" style={{ width, transform: mirror ? 'scaleX(-1)' : undefined }}>
        {(active || neutralRing) && (
          <>
            {active && <span className="node-capsule-fill" />}
            <CapsuleRingView
              className="node-capsule-ring"
              width={width}
              readings={readings}
              used={used}
              mirrored={mirror}
            />
          </>
        )}
        <Tooltip text={active ? quota : undefined}>
          <button
            type="button"
            className="node-capsule-logo"
            data-panel-anchor
            data-layer-switcher
            aria-label={label}
            aria-expanded={expanded}
            aria-description={active ? quota : undefined}
            onClick={onOpen}
            aria-keyshortcuts={onMove ? 'ArrowUp ArrowDown' : undefined}
            onKeyDown={(event) => {
              if (onMove && (event.key === 'ArrowUp' || event.key === 'ArrowDown')) {
                event.preventDefault();
                onMove(event.key === 'ArrowUp' ? -1 : 1);
              }
            }}
            style={{ transform: mirror ? 'scaleX(-1)' : undefined }}
          >
            {active ? <span className="node-capsule-mark">{mark ?? graphic}</span> : graphic}
          </button>
        </Tooltip>
        {items.length > 0 && (
          <Tooltip text={summary}>
            <button
              type="button"
              className="node-capsule-tasks"
              aria-label={`${label}. ${summary}. ${t('homepage.openTasks')}`}
              onClick={onTasks}
            >
              <span
                className="node-capsule-items"
                style={{ opacity: Math.max(0, Math.min(1, (width - 48) / Math.max(1, target - 48))) }}
              >
                {items.map((item, index) => (
                  <span
                    key={index}
                    className="node-capsule-disc"
                    data-kind={item.kind}
                    data-phase={item.kind === 'step' ? (item.step ?? 'running') : undefined}
                    style={{ left: 24 + (index + 1) * 28 - 10 - 40, transform: mirror ? 'scaleX(-1)' : undefined }}
                  >
                    <Icon
                      size={item.kind === 'overflow' ? 13 : 12}
                      icon={
                        item.kind === 'attention'
                          ? ShieldAlert
                          : item.kind === 'overflow'
                            ? Ellipsis
                            : item.kind === 'failed'
                              ? CircleX
                              : item.kind === 'interrupted'
                                ? CirclePause
                                : taskPhaseIcons[item.step ?? 'running']
                      }
                    />
                  </span>
                ))}
              </span>
            </button>
          </Tooltip>
        )}
      </span>
    </span>
  );
}
