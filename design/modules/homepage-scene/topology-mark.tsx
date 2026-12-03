import { ringCopy, recoveryForms } from '../../fixtures/topology-mark';
import { hubMarkGeometry } from '@/topology/geometry';
import { hubDots } from '@/topology/solve';
import { IconButton } from '../../components/icon-button';
import { Dialog } from '../../components/panel';
import { Button } from '../../components/button';

type ArcHealth = "healthy" | "unhealthy";

export function TopologyMark({
  size = 240,
  remote = "healthy",
  core = "healthy",
  revealed = false,
}: {
  size?: number;
  remote?: ArcHealth;
  core?: ArcHealth;
  revealed?: boolean;
}) {
  const { dotSource, dotAgent } = hubDots(revealed);
  const arcs = hubMarkGeometry(dotSource, dotAgent);
  const mark = (
    <svg
      data-free width={size} height={size} viewBox="4 4 92 92" fill="none" role="img"
      aria-label={`${ringCopy.remote.status[remote]}. ${ringCopy.core.status[core]}.`}
    >
      <path d={arcs.top} fill="none" stroke={remote === "healthy" ? "var(--role-source)" : "var(--danger)"} strokeWidth={9} strokeLinecap="round" />
      <path d={arcs.bottom} fill="none" stroke={core === "healthy" ? "var(--role-agent)" : "var(--danger)"} strokeWidth={9} strokeLinecap="round" />
      <g transform={`translate(18 50) scale(${dotSource})`}>
        <circle r={10} fill="var(--role-source)" />
        {revealed && <path d="M-3.6 0H3.6M0-3.6V3.6" stroke="var(--canvas)" strokeWidth={3} strokeLinecap="round" />}
      </g>
      <g transform={`translate(82 50) scale(${dotAgent})`}>
        <circle r={10} fill="var(--role-agent)" />
        {revealed && [-1, 0, 1].map(i => <circle key={i} cx={i * 6} r={1.5} fill="var(--canvas)" />)}
      </g>
    </svg>
  );
  if (!revealed) return mark;
  const remoteActions = remote === "unhealthy" ? [ringCopy.remote.healthy, ringCopy.remote.unhealthy] : [ringCopy.remote.healthy];
  const coreActions = [{ icon: "laptop", label: "Device link" }, ringCopy.core[core]];
  return (
    <div className="relative flex justify-center py-4" style={{ width: size }}>
      {mark}
      {[remoteActions, coreActions].map((actions, index) => (
        <div key={index} className={`absolute left-1/2 flex -translate-x-1/2 gap-2 ${index === 0 ? "top-0" : "bottom-0"}`}>
          {actions.map(action => <IconButton key={action.label} {...action} compact active />)}
        </div>
      ))}
    </div>
  );
}

export function ArcRecovery({ form }: { form: typeof recoveryForms[number]["form"] }) {
  const { title, reason, impact, secondary, primary } = ringCopy.recovery[form];
  return (
    <Dialog title={title}>
      <div className="flex flex-col gap-2">
        <p className="text-small leading-5">{reason}</p>
        {impact && <p className="text-meta leading-5 text-text-secondary">{impact}</p>}
      </div>
      <div className="flex flex-wrap justify-end gap-2">
        {secondary && <Button>{secondary}</Button>}
        <Button variant="primary">{primary}</Button>
      </div>
    </Dialog>
  );
}
