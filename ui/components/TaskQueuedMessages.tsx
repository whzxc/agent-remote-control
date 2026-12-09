import { useEffect, useRef, useState } from 'react';
import { UserRound } from 'lucide-react';
import RelayRoute from './RelayRoute';
import { Icon } from './ui';
import { t } from '../i18n';
import type { useTaskQueue } from '../state/taskQueue';
import { taskErrorText } from '../state/taskErrors';
export default function TaskQueuedMessages({
  queue,
  agent,
}: {
  agent: string;
  queue: ReturnType<typeof useTaskQueue>;
}) {
  const previous = useRef(new Map<string, string>()),
    [announcement, setAnnouncement] = useState('');
  useEffect(() => {
    const changes = queue.items.filter((row) => previous.current.get(row.queueId) !== row.state);
    if (changes.length)
      setAnnouncement(changes.map((row) => `${t(`detail.queueState.${row.state}`)}: ${row.preview}`).join('. '));
    previous.current = new Map(queue.items.map((row) => [row.queueId, row.state]));
  }, [queue.items]);
  return (
    <>
      <span className="sr-only" role="status" aria-live="polite" aria-atomic="true">
        {announcement}
      </span>
      {[...queue.items]
        .reverse()
        .filter((row) => row.state !== 'sent' && row.state !== 'cancelled')
        .map((row) => (
          <article
            className="relay-message relay-queued"
            key={row.queueId}
            aria-label={t(`detail.queueState.${row.state}`)}
          >
            {row.controlSource ? (
              <RelayRoute source={row.controlSource} agent={agent} tone="warning" label={t('relay.queued')} />
            ) : (
              <div className="relay-local-route">
                <Icon icon={UserRound} size={13} />
                <strong>{t('relay.prompt')}</strong>
                <span className="relay-route-label" data-tone="warning">
                  {t('relay.queued')}
                </span>
              </div>
            )}
            <p>{row.text ?? row.preview}</p>
            <span>{t(`detail.queueState.${row.state}`)}</span>
            {!!row.error && <p role="alert">{taskErrorText(row.error, 'detail.queueDeliveryFailed')}</p>}
          </article>
        ))}
      {}
      {queue.error && !/\bSOURCE_REVOKED\b/.test(queue.error) && (
        <p className="task-queue-error" role="alert">
          {taskErrorText(queue.error, 'detail.queueReadFailed')}
        </p>
      )}
    </>
  );
}
