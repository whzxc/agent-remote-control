import { t } from '../i18n';
import { quotaTiming } from './quotaTiming';
import { locale } from '../i18n';
import { type QuotaWindow, type ProviderSnapshot } from './types';
export { usageColors } from '../colors';
import { usageColors } from '../colors';
export function readingStatus(w: QuotaWindow | undefined, p: ProviderSnapshot, now = Date.now()) {
  const valid = p.state === 'ready' && !p.error;
  const blocked = valid && (p.accountBlocked || (!!w && (w.exhausted || p.blockedPoolIds.includes(w.poolId))));
  const used = valid && w && Number.isFinite(w.usedPercent) ? w.usedPercent : undefined;
  const exhausted = blocked || (used !== undefined && used >= 100);
  const warning = used !== undefined && !!w && quotaTiming(w, p, now)?.warning === true;
  return {
    alert: !!exhausted || warning,
    rank: exhausted ? 4 : used === undefined ? 0 : warning ? 3 : used >= 50 ? 2 : 1,
    color: exhausted
      ? usageColors.exhausted
      : used === undefined
        ? usageColors.unknown
        : warning
          ? usageColors.warning
          : used >= 50
            ? usageColors.caution
            : usageColors.good,
  };
}
export function quotaColor(w: QuotaWindow | undefined, p: ProviderSnapshot, now = Date.now()) {
  return readingStatus(w, p, now).color;
}
export function duration(minutes: number, showMinutes = true) {
  const total = Math.max(0, Math.floor(minutes)),
    d = Math.floor(total / 1440),
    h = Math.floor((total % 1440) / 60),
    min = total % 60;
  return (
    [
      d ? `${d}${t('durationDays')}` : '',
      h ? `${h}${t('durationHours')}` : '',
      showMinutes && min ? `${min}${t('durationMinutes')}` : '',
    ]
      .filter(Boolean)
      .join(' ') || `0${t(showMinutes ? 'durationMinutes' : 'durationHours')}`
  );
}
export function resetText(value: string | undefined, now: number, showMinutes = false) {
  if (!value) return '—';
  const minutes = Math.ceil((Date.parse(value) - now) / 60000);
  return Number.isFinite(minutes) ? duration(Math.max(0, minutes), showMinutes) : '—';
}
export const preciseTime = (value?: string) => (value ? new Date(value).toLocaleString(locale.get()) : '');
export function compactAge(value: string | undefined, now: number) {
  const minutes = Math.max(0, Math.floor((now - Date.parse(value ?? '')) / 60000));
  if (!Number.isFinite(minutes)) return '—';
  const format = new Intl.RelativeTimeFormat(locale.get(), { numeric: 'auto' });
  if (minutes < 60) return format.format(-minutes, 'minute');
  if (minutes < 1440) return format.format(-Math.floor(minutes / 60), 'hour');
  return format.format(-Math.floor(minutes / 1440), 'day');
}
export const softErrorCodes = new Set([
  'no-subscription',
  'no-limits-reported',
  'unsupported-platform',
  'client-not-running',
]);
export const isSoftProviderError = (code?: string) => !!code && softErrorCodes.has(code);
export const errorLabels: Record<string, string> = {
  'credentials-missing': 'usageCredentialsMissing',
  'authentication-failed': 'usageAuthenticationFailed',
  'request-forbidden': 'usageRequestForbidden',
  'request-failed': 'usageRequestFailed',
  'credential-access-denied': 'usageCredentialDenied',
  'no-subscription': 'usageNoSubscription',
  'no-limits-reported': 'usageNoLimits',
  'client-not-running': 'usageClientNotRunning',
  'rate-limited': 'usageRateLimited',
  'network-error': 'usageNetworkError',
  'invalid-response': 'usageInvalidResponse',
  'unsupported-platform': 'usageUnsupported',
};

export function compactReset(value: string | undefined, now: number) {
  const minutes = Math.max(0, Math.ceil((Date.parse(value || '') - now) / 60000));
  if (!Number.isFinite(minutes)) return '—';
  const days = Math.floor(minutes / 1440),
    hours = Math.floor((minutes % 1440) / 60);
  return days ? `${days}d ${hours}h` : hours ? `${hours}h ${minutes % 60}m` : `${minutes}m`;
}
