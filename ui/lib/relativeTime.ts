import type { Locale } from '../i18nMessage';

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ['day', 86_400_000],
  ['hour', 3_600_000],
  ['minute', 60_000],
];

export function relativeTime(value: string | null | undefined, now: number, locale: Locale, justNow: string) {
  const time = value ? Date.parse(value) : NaN;
  if (!Number.isFinite(time)) return '';
  const delta = time - now;
  if (Math.abs(delta) < 60_000) return justNow;
  const format = new Intl.RelativeTimeFormat(locale, { numeric: 'auto', style: 'short' });
  for (const [unit, size] of units)
    if (Math.abs(delta) >= size || unit === 'minute') return format.format(Math.round(delta / size), unit);
  return '';
}

export function dayKey(value: string) {
  const date = new Date(value);
  return Number.isFinite(date.getTime()) ? `${date.getFullYear()}-${date.getMonth()}-${date.getDate()}` : '';
}
