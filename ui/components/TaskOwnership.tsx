import { AppWindow, Monitor } from 'lucide-react';
import { t } from '../i18n';
import type { TaskOwnership as Ownership } from '../types';
import { Icon } from './ui';

import { DispatchBackendTag, OwnershipTag } from './timeline/TaskOwnershipView';

export default function TaskOwnership({ ownership }: { ownership?: Ownership }) {
  const route = ownership?.dispatchBackend;
  return (
    <>
      {route && (
        <DispatchBackendTag
          backend={route.backend}
          label={t(`detail.backend.${route.backend}`)}
          reason={
            route.reason
              ? t(route.reason === 'private-start-failed' ? 'detail.backend.startFailed' : 'detail.backend.unreachable')
              : undefined
          }
        />
      )}
      <WriterOwnership ownership={ownership} />
    </>
  );
}

function WriterOwnership({ ownership }: { ownership?: Ownership }) {
  const owner = ownership?.owner ?? ownership?.currentOwner;
  const handback = ownership?.handback;
  const current = ownership?.state === 'held' ? ownership : undefined;
  const holder = handback?.holder ?? handback?.descendants?.find((child) => child.holder)?.holder ?? current;
  const process = holder?.processes?.[0];
  const origin = holder?.origin ?? owner;
  const originKey =
    origin === 'arc-app-server' || origin === 'connector'
      ? 'arc'
      : origin === 'shared-app-server'
        ? 'shared'
        : origin === 'main-desktop'
          ? 'mainDesktop'
          : origin === 'terminal' || origin === 'unknown'
            ? origin
            : origin === 'ssh'
              ? 'ssh'
              : origin === 'desktop-profile' || origin === 'desktop'
                ? 'desktop'
                : 'external';
  const executable = process?.executable.split(/[\\/]/).pop();
  const processName = process && executable && `${executable} (${process.pid})`;
  const source =
    origin === 'terminal'
      ? [holder?.terminalApp?.split('/').pop(), holder?.tty]
      : origin === 'unknown' && holder?.parentExecutable
        ? [t('detail.handback.parentProcess', { name: holder.parentExecutable.split('/').pop() })]
        : [];
  const holderLabel = [t(`detail.handback.${originKey}`), ...source, processName].filter(Boolean).join(' · ');
  const writer =
    originKey === 'arc'
      ? 'connector'
      : originKey === 'shared'
        ? 'unconfirmed'
        : originKey === 'desktop' || originKey === 'mainDesktop' || /^codex(?:\.exe)?$/i.test(executable ?? '')
          ? 'desktop'
          : !origin || originKey === 'unknown'
            ? 'unconfirmed'
            : 'external';
  if (handback && ['handed-back', 'running', 'unconfirmed', 'subtree-held', 'held'].includes(handback.state)) {
    const state = t(`detail.handback.${handback.state}`);
    const label = holder && handback.state === 'held' ? t(`detail.owner.${writer}`) : state;
    const drop = handback.ownHold;
    const evidence =
      drop &&
      t('detail.handback.drop', {
        time: drop.observedAt,
        reason: drop.reason,
        evidence: drop.nativeStatus || drop.evidence,
      });
    const detail = [state, holder && holderLabel, evidence].filter(Boolean).join(' · ');
    return (
      <OwnershipTag aria-description={detail} title={detail}>
        <Icon icon={Monitor} />
        <span>{label}</span>
      </OwnershipTag>
    );
  }
  if (!current) return null;
  const label = t(`detail.owner.${writer}`);
  return (
    <OwnershipTag aria-label={t('detail.owner', { owner: label })} aria-description={holderLabel} title={holderLabel}>
      <Icon icon={writer === 'connector' ? AppWindow : Monitor} />
      <span>{label}</span>
    </OwnershipTag>
  );
}
