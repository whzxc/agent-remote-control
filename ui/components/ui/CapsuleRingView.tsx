import type { AgentIconReading } from '../../subscriptions/agent-icon';

const ranges = {
  1: [[0, 360]],
  2: [
    [-8, -172],
    [8, 172],
  ],
  3: [
    [8, 112],
    [128, 232],
    [248, 352],
  ],
} as const;

function stadium(width: number) {
  const radius = 21;
  const halfStraight = (width - 48) / 2;
  const arc = Math.PI * radius;
  const rightEnd = halfStraight + arc;
  const leftStart = rightEnd + 2 * halfStraight;
  const leftEnd = leftStart + arc;
  const total = leftEnd + halfStraight;
  const at = (distance: number) => {
    const d = ((distance % total) + total) % total;
    if (d < halfStraight) return [width / 2 + d, 3, 0, -1];
    if (d < rightEnd) {
      const angle = (d - halfStraight) / radius;
      return [width - 24 + radius * Math.sin(angle), 24 - radius * Math.cos(angle), Math.sin(angle), -Math.cos(angle)];
    }
    if (d < leftStart) return [width - 24 - (d - rightEnd), 45, 0, 1];
    if (d < leftEnd) {
      const angle = (d - leftStart) / radius;
      return [24 - radius * Math.sin(angle), 24 + radius * Math.cos(angle), -Math.sin(angle), Math.cos(angle)];
    }
    return [24 + (d - leftEnd), 3, 0, -1];
  };
  const path = (from: number, to: number) => {
    const remainingTurns = [-total, 0, total];
    const joints = remainingTurns.flatMap((offset) =>
      [halfStraight, rightEnd, leftStart, leftEnd].map((joint) => joint + offset),
    );
    const clockwise = to >= from;
    const between = [...new Set(joints.filter((joint) => joint > Math.min(from, to) && joint < Math.max(from, to)))];
    const stops = [from, ...(clockwise ? between : between.reverse()), to];
    return stops
      .map((stop, index) => {
        const [x, y] = at(stop);
        const command =
          index === 0
            ? 'M'
            : at((stops[index - 1] + stop) / 2)[2] === 0
              ? 'L'
              : `A${radius} ${radius} 0 0 ${clockwise ? 1 : 0}`;
        return `${command} ${x} ${y}`;
      })
      .join(' ');
  };
  return { total, at, path };
}

export function CapsuleRingView({
  width,
  readings = [],
  used = false,
  mirrored = false,
  className,
}: {
  width: number;
  readings?: readonly AgentIconReading[];
  used?: boolean;
  mirrored?: boolean;
  className?: string;
}) {
  const ring = stadium(width);
  const distance = (angle: number) => (ring.total * angle) / 360;
  const segments = ranges[readings.length as keyof typeof ranges];
  return (
    <svg
      data-free
      className={className}
      width={width}
      height={48}
      viewBox={`0 0 ${width} 48`}
      style={mirrored ? { transform: 'scaleX(-1)' } : undefined}
      fill="none"
      strokeWidth={3}
      strokeLinecap="round"
      aria-hidden="true"
    >
      {!segments && <path d={ring.path(0, ring.total)} stroke="var(--border-strong)" />}
      {segments?.map(([start, end], index) => {
        const { id, value, color, elapsed } = readings[index];
        const [fillStart, fillEnd] = readings.length === 2 && !used ? [end, start] : [start, end];
        const quotaEnd = fillStart + ((fillEnd - fillStart) * value) / 100;
        const time = elapsed !== undefined && readings.length === 1 && !used ? 1 - elapsed : (elapsed ?? 0);
        const [x, y, nx, ny] = ring.at(distance(start + (end - start) * time));
        return (
          <g key={id}>
            <path d={ring.path(distance(start), distance(end))} stroke="var(--border-strong)" />
            {value > 0 && <path d={ring.path(distance(fillStart), distance(quotaEnd))} stroke={color} />}
            {elapsed !== undefined && (
              <path
                d={`M${x + nx * 2} ${y + ny * 2}L${x - nx * 2} ${y - ny * 2}`}
                stroke="var(--text-secondary)"
                strokeWidth={1.5}
              />
            )}
          </g>
        );
      })}
    </svg>
  );
}
