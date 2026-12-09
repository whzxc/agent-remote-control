import './GraphFeedback.css';
import type { ComponentProps } from 'react';

import '../ui/Feedback.css';
export function GraphFeedback(props: ComponentProps<'div'>) {
  return <div {...props} className="graph-error" />;
}
