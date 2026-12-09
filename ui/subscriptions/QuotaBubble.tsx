import { QuotaHistory, QuotaBreakdown } from './QuotaDetail';
import { Tooltip as HoverHelp } from '../components/ui/index';
import { useSensitiveText } from '../components/Sensitive';
import { useState } from 'react';
import { icons } from '../state/agents';
import { RefreshCw, TriangleAlert, CircleAlert, Flame } from 'lucide-react';
import { t, locale } from '../i18n';
import { openUrl } from '../platform';
import { useNow } from '../state/hooks';
import { refreshSubscription } from '../state/subscriptions';
import { Button, IconButton, Icon } from '../components/ui';
import { quotaDisplay, resetDisplay } from './displayPreferences';
import { windowLabel, subscriptionLabel } from './labels';
import { compactAge, preciseTime, errorLabels, isSoftProviderError } from './presentation';
import { quotaPace } from './pace';
import { usageLink } from './usageLinks';
import type { ProviderSnapshot } from './types';
import UsageHistory from './UsageHistory';
import ResetCreditDetails from './ResetCreditDetails';
import { QuotaCard, QuotaCards, QuotaDetailAction } from '../components/ui/QuotaCard';
import './bubble.css';
export default function QuotaBubble({
  provider,
  onRefresh,
  link = true,
  refreshable = true,
}: {
  provider: ProviderSnapshot;
  onRefresh?: () => Promise<void>;
  link?: boolean;
  refreshable?: boolean;
}) {
  const protect = useSensitiveText();
  const now = useNow();
  quotaDisplay.use();
  resetDisplay.use();
  const [requesting, setRequesting] = useState(false),
    [error, setError] = useState('');
  const usageUrl = link ? usageLink(provider) : undefined,
    notices: string[] = [];
  if (error) notices.push(error);
  if (provider.error) notices.push(provider.error.message || t(errorLabels[provider.error.code] || 'usageUnavailable'));
  if (provider.rawUsage?.sharedUsageError) notices.push(t('usageSharedUnavailable'));
  if (provider.accountBlocked) notices.push(t('usageAccountBlocked'));
  if (provider.state === 'stale') notices.push(t('usageStale'));
  for (const w of provider.windows)
    if (w.exhausted || provider.blockedPoolIds.includes(w.poolId))
      notices.push(`${windowLabel(w.label)}: ${t('usagePoolBlocked')}`);
  const ageText = compactAge(provider.observedAt, now);
  async function refresh() {
    setRequesting(true);
    setError('');
    try {
      await (onRefresh ? onRefresh() : refreshSubscription(provider.providerId));
    } catch (e) {
      setError(String(e));
    } finally {
      setRequesting(false);
    }
  }
  const readings = provider.windows.map((w) => ({
    w,
    pace: quotaPace(w, provider, now),
  }));
  const hasError =
    !!error || !!provider.accountBlocked || (!!provider.error && !isSoftProviderError(provider.error.code));
  const productRows = provider.productUsage?.rows ?? [];
  const productRemainder =
    provider.productUsage?.basis === 'allowance'
      ? Math.max(0, 100 - productRows.reduce((sum, row) => sum + row.percent, 0))
      : 0;
  function detail(key: string) {
    if (key.startsWith('product:')) {
      const row = productRows[Number(key.slice(8))];
      return row
        ? `${row.label} · ${new Intl.NumberFormat(locale.get(), { maximumFractionDigits: 1 }).format(row.percent)}%`
        : null;
    }
    if (key === 'productRemaining')
      return `${t('usageRemaining')} · ${new Intl.NumberFormat(locale.get(), { maximumFractionDigits: 1 }).format(productRemainder)}%`;

    const reading = readings.find((r) => 'reading:' + r.w.id === key);
    if (key === 'notices')
      return (
        <>
          {notices.map((notice, i) => (
            <div key={i}>{protect(notice)}</div>
          ))}
        </>
      );
    if (reading)
      return (
        <>
          {[reading.pace?.tooltip].filter(Boolean).map((line, i) => (
            <div key={i}>{line}</div>
          ))}
        </>
      );
    if (key === 'resets') return <ResetCreditDetails credits={provider.resetCredits} now={now} />;
    return null;
  }
  return (
    <section className="quota-provider">
      <UsageHistory detail={detail}>
        {({ register, hover, focus, expanded, displayed, highlighted }) => (
          <>
            <QuotaCards
              heading={
                <header className="quota-provider-heading">
                  <span
                    className="provider-logo"
                    dangerouslySetInnerHTML={{ __html: icons[provider.agentId] }}
                    aria-hidden="true"
                  />
                  <span className="subscription-heading">
                    {usageUrl ? (
                      <a
                        className="subscription-link"
                        href={usageUrl}
                        draggable={false}
                        onClick={(e) => {
                          e.preventDefault();
                          void openUrl(usageUrl).catch((e) => setError(String(e)));
                        }}
                      >
                        {subscriptionLabel(provider)}
                      </a>
                    ) : (
                      <strong>{subscriptionLabel(provider)}</strong>
                    )}
                    {provider.plan && provider.agentId !== 'codex' && (
                      <span className="provider-plan">{provider.plan}</span>
                    )}
                    {notices.length > 0 && (
                      <span
                        ref={(node) => register('notices', node)}
                        onPointerEnter={(event) => event.pointerType !== 'touch' && hover('notices')}
                        onPointerLeave={(event) => event.pointerType !== 'touch' && hover('')}
                        onFocus={() => focus('notices')}
                        onBlur={() => focus('')}
                        tabIndex={0}
                        aria-expanded={expanded && displayed === 'notices'}
                        className={`subscription-notice ${hasError ? 'error' : ''}`}
                        role="img"
                        aria-label={protect(notices.join(' · '))}
                      >
                        <Icon icon={hasError ? CircleAlert : TriangleAlert} />
                      </span>
                    )}
                  </span>
                  <HoverHelp text={preciseTime(provider.observedAt)}>
                    <time className="refresh-age" dateTime={provider.observedAt}>
                      {!refreshable && <Icon icon={RefreshCw} size={13} />}
                      {ageText}
                    </time>
                  </HoverHelp>
                  {refreshable && (
                    <IconButton
                      compact
                      icon={RefreshCw}
                      size={16}
                      label={t('usageRefresh')}
                      busy={requesting || provider.refreshing}
                      disabled={!provider.eligible}
                      onClick={() => void refresh()}
                    />
                  )}
                </header>
              }
            >
              {readings.map(({ w }) => {
                const key = 'reading:' + w.id;
                return (
                  <QuotaCard
                    key={w.id}
                    window={w}
                    provider={provider}
                    now={now}
                    detail={(pace, label) => (
                      <QuotaDetailAction
                        ref={(node) => register(key, node)}
                        onPointerEnter={(event) => event.pointerType !== 'touch' && hover(key)}
                        onPointerLeave={(event) => event.pointerType !== 'touch' && hover('')}
                        onClick={() => focus(key)}
                        onFocus={() => focus(key)}
                        onBlur={() => focus('')}
                        aria-expanded={expanded && displayed === key}
                        aria-label={`${windowLabel(w.label)} · ${label}`}
                      >
                        {pace.flame && <Icon icon={Flame} size={12} />} {label}
                      </QuotaDetailAction>
                    )}
                  />
                );
              })}
            </QuotaCards>
            {((provider.creditBalance ?? 0) > 0 ||
              provider.availableResetCount != null ||
              !!provider.productUsage?.rows.length) && (
              <QuotaHistory className="usage-history" activeKey={highlighted}>
                {(provider.creditBalance ?? 0) > 0 && (
                  <div className="history-period">
                    <span>{t('usageCreditBalance')}</span>
                    <span>
                      {new Intl.NumberFormat(locale.get()).format(Math.ceil(provider.creditBalance!))} credits
                    </span>
                  </div>
                )}
                {provider.availableResetCount != null && (
                  <div className="history-period">
                    <span>{t('usageResetCount')}</span>
                    <QuotaDetailAction
                      ref={(node) => {
                        register('resets', node);
                      }}
                      data-hover-target="resets"
                      onPointerEnter={(event) => event.pointerType !== 'touch' && hover('resets')}
                      onPointerLeave={(event) => event.pointerType !== 'touch' && hover('')}
                      onClick={() => focus('resets')}
                      onFocus={() => focus('resets')}
                      onBlur={() => focus('')}
                      aria-expanded={expanded && displayed === 'resets'}
                    >
                      <span>
                        {t('usageResetCountValue', {
                          count: provider.availableResetCount,
                        })}
                      </span>
                    </QuotaDetailAction>
                  </div>
                )}
                {!!provider.productUsage?.rows.length && (
                  <QuotaBreakdown
                    className="product-usage"
                    aria-label={t(provider.productUsage.shared ? 'usageSharedProducts' : 'usageWeeklyProducts')}
                  >
                    <div className="product-usage-title">
                      {t(provider.productUsage.shared ? 'usageSharedProducts' : 'usageWeeklyProducts')}
                    </div>
                    <div className="product-usage-bar">
                      {productRows.map((row, index) => {
                        const key = `product:${index}`;
                        return (
                          <Button
                            key={row.label}
                            variant="ghost"
                            className="product-usage-segment"
                            style={{ flexGrow: row.percent, background: `var(--chart-${(index % 8) + 1})` }}
                            aria-label={`${row.label} · ${row.percent}%`}
                            ref={(node) => register(key, node)}
                            onPointerEnter={(event) => event.pointerType !== 'touch' && hover(key)}
                            onPointerLeave={(event) => event.pointerType !== 'touch' && hover('')}
                            onFocus={() => focus(key)}
                            onBlur={() => focus('')}
                            onClick={() => focus(key)}
                            aria-expanded={expanded && displayed === key}
                          />
                        );
                      })}
                      {productRemainder > 0 && (
                        <Button
                          variant="ghost"
                          className="product-usage-segment product-usage-remaining"
                          style={{ flexGrow: productRemainder }}
                          aria-label={`${t('usageRemaining')} · ${productRemainder}%`}
                          ref={(node) => register('productRemaining', node)}
                          onPointerEnter={(event) => event.pointerType !== 'touch' && hover('productRemaining')}
                          onPointerLeave={(event) => event.pointerType !== 'touch' && hover('')}
                          onFocus={() => focus('productRemaining')}
                          onBlur={() => focus('')}
                          onClick={() => focus('productRemaining')}
                          aria-expanded={expanded && displayed === 'productRemaining'}
                        />
                      )}
                    </div>
                  </QuotaBreakdown>
                )}
              </QuotaHistory>
            )}
          </>
        )}
      </UsageHistory>
    </section>
  );
}
