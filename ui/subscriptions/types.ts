export interface QuotaWindow {
  id: string;
  poolId: string;
  label: string;
  scope?: string;
  usedPercent: number;
  resetsAt?: string;
  exhausted?: boolean;
}
export interface ProviderSnapshot {
  providerId: string;
  agentId: string;
  agentIds: string[];
  name: string;
  eligible: boolean;
  state: string;
  refreshing: boolean;
  rawUsage?: Record<string, unknown> | null;
  plan?: string;
  availableResetCount?: number | null;
  creditBalance?: number;
  resetCredits?: { expiresAt?: string; count?: number }[];
  productUsage?: { basis: 'consumed' | 'allowance'; shared: boolean; rows: { label: string; percent: number }[] };
  observedAt?: string;
  lastAttemptAt?: string;
  windows: QuotaWindow[];
  displayWindowId?: string;
  accountBlocked?: boolean;
  blockedPoolIds: string[];
  source?: string;
  error?: { code: string; message?: string; retryAt?: string };
  hasCredential: boolean;
  acceptsKey: boolean;
  credentialSource?: string;
}
export interface Settings {
  enabled: boolean;
  refreshMinutes: number;
  agentProviders: Record<string, string[]>;
}
export interface Snapshot {
  instanceId: string;
  revision: number;
  settings: Settings;
  providers: ProviderSnapshot[];
}
export function remaining(w?: QuotaWindow) {
  return w ? Math.min(100, Math.max(0, 100 - w.usedPercent)) : undefined;
}
