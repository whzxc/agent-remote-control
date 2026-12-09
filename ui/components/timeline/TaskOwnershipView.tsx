import type { ComponentProps } from 'react';
import { Monitor } from 'lucide-react';
import './TaskOwnershipView.css';

export function OwnershipTag(props: ComponentProps<'span'>) {
  return <span {...props} className="ownership-tag" />;
}

export function DispatchBackendTag({
  backend,
  label,
  reason,
}: {
  backend: 'arc' | 'shared';
  label: string;
  reason?: string;
}) {
  return (
    <OwnershipTag data-dispatch-backend={backend}>
      <Monitor size={16} strokeWidth={1.75} absoluteStrokeWidth aria-hidden="true" className="icon" />
      <span>
        {label}
        {reason && (
          <>
            {' '}
            · <strong className="dispatch-backend-reason">{reason}</strong>
          </>
        )}
      </span>
    </OwnershipTag>
  );
}
