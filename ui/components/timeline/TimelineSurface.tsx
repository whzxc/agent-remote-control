import type { ComponentProps } from 'react';
import './TimelineSurface.css';

export function TimelineSurface({ className = '', ...props }: ComponentProps<'section'>) {
  return <section {...props} className={`task-detail-layer ${className}`} />;
}
export function ActivityHeading({ className = '', ...props }: ComponentProps<'div'>) {
  return <div {...props} className={`agent-panel-heading ${className}`} />;
}
export function TaskFeedSection({ className = '', ...props }: ComponentProps<'section'>) {
  return <section {...props} className={`homepage-task-section ${className}`} />;
}
export function TaskFilter({ className = '', ...props }: ComponentProps<'div'>) {
  return <div {...props} className={`homepage-task-filter ${className}`} />;
}
