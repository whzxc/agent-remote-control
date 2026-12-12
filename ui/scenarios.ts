import { deviceView } from './devices/state';
import { homepageMode, homepageTaskFocus } from './state/homepage';
import { deviceScenario, type DeviceFixture } from './devices/scenario';
import { readOnlyBrowser } from './browserMode';
import { mcpScenario, type McpFixture } from './mcp/scenario';
import { coordinationScenario, type CoordinationFixture } from './scenarioCoordination';
import { resetBoardObservation, centerView, boardOpen } from './coordination/state';
import { srcConversationsScenario } from './scenarioSrcConversations';
import {
  installTopologyAccounts,
  installDenseTopologyAccounts,
  installDevicePortraitAccounts,
} from './topology/scenarioAccounts';
import { nodeKey } from './topology/animate';
import { sourcePlatformNodeId } from './topology/accounts';
import { setPrivacy } from './state/privacy';
import { accountScenario } from './scenarioAccounts';
import { beginScenario, finishScenario, missingScenarioRoute, scenarioReadiness } from './state/scenarioReadiness';
import { updates, checkUpdate, type UpdateView } from './state/updates';
import releaseHistory from '../tooling/acceptance/fixtures/release-history.json';
import { onboarding, connectionSetup, type SourceSetup, type ConnectionSetup } from './state/onboarding';
import { navigation, type Page } from './state/navigation';
import type { RelayProgress } from './state/relay';
import { connector } from './state/connector';
import { agents, type Agent } from './state/agents';
import type { CatalogModel } from './state/dispatchCatalog';
import { acceptActivity, resetActivityCore } from './state/activity';
import { refreshTasks, tasks } from './state/tasks';
import { permissions } from './state/permissions';
import { subscriptions } from './state/subscriptions';
import { acceptPreferences } from './state/store';
import { openSnapshotPanel, settledViewModel, type PanelRequest } from './acceptance';
import type {
  AccountsResult,
  AgentActivitySnapshot,
  AgentActivitySession,
  AgentConversation,
  AgentInteraction,
  AgentTimeline,
  AgentTimelineEntry,
  DispatchSummary,
} from './types';
import type { Snapshot } from './subscriptions/types';
import { selectAgentPanel } from './state/overviewPanels';
import type { ControlSource, HubHealth, Status } from './state/types';
import { controlSourcePlatform } from './controlSources';
import config from '../shared/core/ingress-config.json';
import { acceptTaskExecution, resetTaskExecutions } from './state/taskExecution';
import { taskScenario } from './scenarioTasks';
import type { RequestRouting } from './state/requestRouting';
import { taskPanelSnapshot } from './state/taskPanel';

type TimelineRow = Pick<AgentTimelineEntry, 'type' | 'status'> & Partial<AgentTimelineEntry>;

type Fixture = {
  coldTaskPreviews?: boolean;
  homepage?: { mode: 'topology' | 'tasks'; check?: string; remoteTaskCount?: number };
  deviceLink?: DeviceFixture;
  expandedSources?: string[];
  claudeQuota?: boolean;
  sourceProducts?: string[];
  dispatchModels?: CatalogModel[];
  agentInventory?: Agent[];
  agentDiscoveryError?: string;
  platformAgent?: string;
  mcpHub?: McpFixture;
  coordination?: CoordinationFixture;
  ingressStates?: string[];
  hubCore?: HubHealth['core'];
  hubRemoteFailure?: boolean;
  hubRemoteCheckFailed?: boolean;
  statusUnavailable?: boolean;
  relayHosting?: boolean;
  topologyTuning?: boolean;
  settingsExperimental?: boolean;
  bothThemes?: boolean;
  historyRows?: number;
  historyDelayMs?: number;
  slowDock?: 'accounts' | 'dispatches';
  metadataOnlyHistory?: boolean;
  maxVisibleAgents?: number;
  topologyAccounts?: boolean | 'dense' | 'device-portrait';
  reviewUnavailable?: boolean;
  dispatchHistory?: boolean;
  update?: Partial<UpdateView>;
  updatePanel?: boolean;
  panelHistory?: boolean;
  quota?: boolean | 'session-week-month' | 'single-ring-pace' | 'antigravity';
  quotaDisplay?: 'remaining' | 'used';
  resetDisplay?: 'countdown' | 'time';
} & {
  timeline?: 'multi-turn';
  previousTurnOutcomes?: ('failed' | 'cancelled' | null)[];
  detailTask?: number;
  bubbles?: {
    density?: 'compact' | 'standard' | 'detailed';
    width?: 'narrow' | 'medium' | 'wide';
    autoCompact?: boolean;
  };
  theme: 'light' | 'dark';
  language: 'en' | 'zh-CN';
  agents: string[];
  tasks: {
    originController?: boolean;
    originSource?: boolean;
    agent: string;
    spec?: Pick<DispatchSummary, 'model' | 'effort' | 'serviceTier'>;
    parent?: number;
    relationKind?: AgentActivitySession['relationKind'];
    direct?: boolean;
    assignment?: string;
    previewFailure?: boolean;
    previewDelayMs?: number;
    unconfirmed?: boolean;
    phase: AgentActivitySession['phase'];
    title: string;
    headline: string;
    approval?: boolean;
    question?: boolean;
    interaction?: AgentInteraction;
    completed?: boolean;
    historyDate?: string;
    projectName?: string;
    turnCount?: number;
    outcome?: 'failed' | 'cancelled';
    finalAnswer?: AgentTimelineEntry['text'];
    entries?: TimelineRow[];
    elapsedSeconds?: number;
    ownership?: AgentTimeline['ownership'];
    requestRouting?: RequestRouting['state'];
  }[];
  panel?: PanelRequest;
  localAntigravity?: 'available' | 'unavailable' | 'revoked';
  remoteLink?: {
    url?: string;
    empty?: boolean;
    pending?: boolean;
    connected?: boolean;
    joined?: boolean;
    local?: boolean;
  };
  remoteSourceId?: string;
  sourceSetup?: SourceSetup;
  connectionSetup?: ConnectionSetup;
  page?: Page;
  connectionsOpen?: boolean;
  remoteConnectionId?: string;
  relayProgress?: RelayProgress;
};
const fixtures = import.meta.glob('../tooling/acceptance/scenarios/*.json', { import: 'default' });
let responses: Record<string, unknown> = {};
let motionOverride: boolean | undefined;
export function setScenarioReducedMotion(value: boolean | undefined) {
  motionOverride = value;
}
let mcpResponse = mcpScenario();
let deviceResponse = deviceScenario();
let conversations: Record<string, AgentConversation[]> = {};
let accountResponse: ReturnType<typeof accountScenario> | undefined;
let coordinationResponse = coordinationScenario();
let taskResponse: ReturnType<typeof taskScenario> | undefined;
let srcConversationResponse = srcConversationsScenario();
function readTimeline(timeline: AgentTimeline, recent: boolean) {
  if (!recent || !responses.timelineRecent) return structuredClone(timeline);
  const latest = timeline.entries.at(-1)?.turnId;
  return structuredClone({
    ...timeline,
    preview: true,
    coverage: { state: 'partial', truncated: false, reason: 'recent-preview' },
    entries: timeline.entries.filter((entry) => entry.turnId === latest),
  });
}
export function scenarioResponse(path: string, method: string, body?: unknown): unknown {
  const reads = responses.livePreviewReads as boolean[] | undefined;
  if (reads) {
    if (path === 'fixture/live-preview-reads' && method === 'POST') {
      const result = reads.splice(0);
      return result;
    }
    if (path === 'fixture/live-preview-update' && method === 'POST') {
      const timeline = responses['agents/timeline/fixture-task-0'] as AgentTimeline;
      const last = timeline.entries.at(-1)!;
      timeline.entries.push({
        ...last,
        id: 'fixture-live-update',
        phase: undefined,
        text: 'Synthetic live update sentinel',
        cursor: timeline.cursor + 1,
        position: (last.position ?? 0) + 1,
      });
      timeline.cursor++;
      return {};
    }
    if (path === 'agents/conversations/timeline' && method === 'POST')
      reads.push((body as { recent?: boolean }).recent === true);
  }
  try {
    const result = respondToScenario(path, method, body);
    const slow = responses.slowDock;
    return ((slow === 'accounts' && path === 'accounts') || (slow === 'dispatches' && path === 'tasks')) &&
      method === 'GET'
      ? new Promise((resolve) => setTimeout(() => resolve(result), 1500))
      : result;
  } catch (error) {
    if (/SCENARIO_(ROUTE|ACTION|TIMELINE)_UNAVAILABLE/.test(String(error))) missingScenarioRoute(path, method);
    throw error;
  }
}
function respondToScenario(path: string, method: string, body?: unknown): unknown {
  if (path === 'task-settings' && method === 'PUT') {
    const setting = (body as Pick<Status, 'desktopRecovery'>).desktopRecovery;
    const status = responses.status as Status;
    if (setting) status.desktopRecovery = setting;
    return { desktopRecovery: status.desktopRecovery ?? 'prompt' };
  }
  if (path === 'updates/history' && method === 'GET') return structuredClone(responses[path] ?? releaseHistory);
  const deviceResult = deviceResponse(path, method, body);
  if (deviceResult !== undefined) return deviceResult;
  const mcpResult = mcpResponse(path, method, body);
  if (mcpResult !== undefined) return mcpResult;
  const coordinationResult = coordinationResponse(path, method, body);
  if (coordinationResult !== undefined) return structuredClone(coordinationResult);
  if (path === 'status' && responses.statusUnavailable)
    throw new Error('Connection status is unavailable in this fixture.');
  if (path === 'runtime/health' && method === 'GET') return structuredClone(responses.hubHealth);
  if (path === 'runtime/core' && method === 'POST') {
    const action = (body as { action: string }).action;
    const health = responses.hubHealth as HubHealth;
    return (responses.hubHealth = {
      ...health,
      core: action === 'stop' ? 'stopped' : 'ready',
      remoteFaults: action === 'stop' && responses.expectedRemote ? [responses.expectedRemote] : [],
    });
  }
  if (path === 'ingress/fixture-remote/restart' && method === 'POST' && responses.expectedRemote) {
    const health = responses.hubHealth as HubHealth;
    responses.hubHealth = { ...health, remoteFaults: [] };
    const status = responses.status as Status;
    const remote = status.ingresses.find((entry) => entry.id === 'fixture-remote')!;
    remote.state = 'ready';
    remote.running = true;
    remote.error = '';
    return structuredClone(remote);
  }
  if (
    path === 'local-access/install' &&
    method === 'POST' &&
    (responses.localAntigravity === 'available' || responses.localAntigravity === 'revoked') &&
    (body as { target?: string }).target === 'antigravity'
  ) {
    const status = responses.status as Status;
    const ingressId = 'local-antigravity';
    if (!status.ingresses.some((ingress) => ingress.id === ingressId)) {
      status.ingresses.push({
        ...status.ingresses[0],
        id: ingressId,
        name: 'Antigravity',
        controlSource: 'gemini',
        transport: 'local',
        auth: 'none',
        url: '',
        sources: [],
        oauth: { pending: [], grants: [] },
      });
    }
    const ingress = status.ingresses.find((entry) => entry.id === ingressId)!;
    const sources = (responses.source as { sources: ControlSource[] }).sources;
    if (!sources.some((source) => source.ingressId === ingressId && source.state !== 'revoked')) {
      const source: ControlSource = {
        id: 'fixture-antigravity-authorized',
        ingressId,
        credential: { type: 'local' },
        product: 'gemini',
        platform: 'google',
        label: 'Antigravity',
        state: 'disconnected',
        createdAt: '2026-01-01T00:00:00Z',
        connectedAt: null,
        lastSeenAt: null,
      };
      ingress.sources = [...(ingress.sources ?? []), source];
      sources.push(source);
    }
    (responses['local-access/status'] as { antigravityInstalled: boolean }).antigravityInstalled = true;
    return { ingressId, installed: true };
  }
  if (path === 'app/env' && method === 'GET') {
    const now = Date.now();
    return {
      active: motionOverride !== undefined,
      expiresAt: motionOverride === undefined ? null : now + 60000,
      realNowMs: now,
      overrides: { reducedMotion: motionOverride },
      clock: { value: { nowMs: now, speed: 1 }, source: 'system' },
    } satisfies import('./state/appEnvModel').EnvSample;
  }
  if (path === 'tool-catalog' && method === 'GET')
    return {
      groups: [{ id: 'codex', label: { en: 'Tasks', 'zh-CN': 'Tasks' } }],
      required: ['guide'],
      tools: [
        {
          name: 'guide',
          description: 'Read the fixture operation guide',
          via: 'query',
          group: 'codex',
          presets: ['common', 'readOnly'],
          requires: [],
        },
        {
          name: 'task_timeline',
          description: 'Read a sample task timeline',
          via: 'query',
          group: 'codex',
          presets: ['common', 'readOnly'],
          requires: [],
        },
        {
          name: 'task_mark_read',
          description: 'Mark a sample task as read',
          via: 'act',
          group: 'codex',
          presets: ['common'],
          requires: [],
        },
      ],
    } satisfies import('./toolPolicy').ToolCatalog;
  const srcResult = srcConversationResponse(path, method, body);
  if (srcResult !== undefined) return structuredClone(srcResult);
  const accountResult = accountResponse?.(path, method, body);
  if (accountResult !== undefined) return structuredClone(accountResult);
  if (path === 'preferences' && method === 'PUT')
    return (responses.preferences = {
      ...(responses.preferences as Record<string, string>),
      ...(body as { values: Record<string, string> }).values,
    });
  if (path === 'preferences' || path === 'preferences/import') return responses.preferences;
  if (path === 'storage/status' && method === 'GET')
    return (
      responses['storage/status'] ?? {
        policy: { outputsMaxAgeDays: 7, archiveRetentionDays: 0 },
        hot: {
          receipts: { files: 120, bytes: 640000, archivable: 24 },
          coordination: { files: 180, bytes: 120000, archivable: 18, capacity: 8192 },
          dispatches: { files: 40, bytes: 96000, archivable: 6 },
          changes: { files: 30, bytes: 42000, archivable: 4 },
          notifications: { files: 12, bytes: 18000, archivable: 0 },
          controlMetrics: { files: 8, bytes: 512000, compressible: 2 },
          outputs: { files: 4, bytes: 32000, prunable: 1, prunableBytes: 12000 },
        },
        archives: { files: 2, bytes: 480000 },
        legacy: { files: 0, bytes: 0, directories: {} },
        warnings: [],
      }
    );
  if (path === 'storage/archive' && method === 'POST') {
    if (responses['storage/archive']) return responses['storage/archive'];
    const applied = !!(body as { apply?: boolean })?.apply;
    return {
      applied,
      dryRun: !applied,
      categories: {
        receipts: { eligible: 24, archived: applied ? 24 : 0, bytes: 128000 },
        controlMetrics: { eligible: 2, compressed: applied ? 2 : 0, bytes: 64000 },
      },
      summary: {
        eligibleArchive: 24,
        archived: applied ? 24 : 0,
        eligibleCompress: 2,
        compressed: applied ? 2 : 0,
      },
    };
  }
  if (path === 'storage/prune' && method === 'POST') {
    if (responses['storage/prune']) return responses['storage/prune'];
    const applied = !!(body as { apply?: boolean })?.apply;
    const includeOutputs = !!(body as { includeOutputs?: boolean })?.includeOutputs;
    return {
      applied,
      dryRun: !applied,
      olderThanDays: (body as { olderThanDays?: number })?.olderThanDays ?? 90,
      includeLegacy: !!(body as { includeLegacy?: boolean })?.includeLegacy,
      includeOutputs,
      archives: { eligible: 0, removed: 0, bytes: 0 },
      outputs: {
        eligible: includeOutputs ? 1 : 0,
        removed: applied && includeOutputs ? 1 : 0,
        bytes: includeOutputs ? 12000 : 0,
      },
      legacy: { directories: [], removed: 0, bytes: 0 },
    };
  }
  if (path === 'agents/dispatch-catalog' && method === 'POST')
    return {
      authoritative: true,
      source: 'fixture',
      models: responses.dispatchModels ?? [
        { model: 'gpt-6.1-sol', displayName: 'GPT-6.1 Sol', efforts: ['low', 'medium', 'high', 'max'] },
        { model: 'gpt-5.6-sol', displayName: 'GPT-5.6 Sol', efforts: ['low', 'medium', 'high'] },
      ],
    };
  if (path === 'agents/dispatch-defaults/read' && method === 'POST') {
    const { agent } = body as { agent: string };
    return {
      agent,
      model: null,
      ...(agent === 'codex' ? { effort: null } : {}),
      ...(responses[`dispatch-defaults/${agent}`] as object),
    };
  }
  if (path === 'tasks/dispatch-defaults/read' && method === 'POST') {
    const { threadId } = body as { threadId: string };
    return { threadId, model: null, effort: null, ...(responses[`task-dispatch/${threadId}`] as object) };
  }
  if (path === 'tasks/dispatch-defaults' && method === 'POST') {
    const { threadId, ...values } = body as { threadId: string; model: string | null; effort: string | null };
    return { threadId, ...(responses[`task-dispatch/${threadId}`] = values) };
  }
  if (path === 'agents/dispatch-defaults' && method === 'POST') {
    const { agent, ...values } = body as { agent: string; model: string | null; effort?: string | null };
    return { agent, ...(responses[`dispatch-defaults/${agent}`] = values) };
  }
  if (path === 'agents/conversations/timeline' && method === 'POST') {
    const { id, recent } = body as { id: string; recent?: boolean };
    const timeline = responses[`agents/timeline/${id}`] as AgentTimeline | undefined;
    if (recent && responses[`preview-failure/${id}`]) {
      delete responses[`preview-failure/${id}`];
      throw new Error('SCENARIO_PREVIEW_READ_FAILED');
    }
    const delay = responses[`preview-delay/${id}`];
    if (timeline && recent && typeof delay === 'number')
      return new Promise((resolve) => setTimeout(() => resolve(readTimeline(timeline, true)), delay));
    if (timeline) return readTimeline(timeline, recent === true);
    throw new Error('SCENARIO_TIMELINE_UNAVAILABLE');
  }
  if (path === 'agents/conversations' && method === 'POST') {
    const {
      agent,
      cursor,
      limit = 20,
      includeSubagents,
    } = body as { agent?: string; cursor?: string; limit?: number; includeSubagents?: boolean };
    const start = Number(cursor?.replace('fixture-page-', '') ?? 0);
    const rows = agent
      ? (conversations[agent] ?? [])
      : Object.values(conversations)
          .flat()
          .sort((a, b) => (b.updatedAt ?? b.createdAt ?? '').localeCompare(a.updatedAt ?? a.createdAt ?? ''));
    const visible = rows.filter((row) => row.agent !== 'codex' || includeSubagents || row.relationKind !== 'subagent');
    const size = Math.max(1, Math.min(50, limit));
    const page = {
      data: structuredClone(visible.slice(start, start + size)),
      nextCursor: start + size < visible.length ? `fixture-page-${start + size}` : null,
      scope: agent === 'codex' ? 'native-unarchived' : agent ? 'arc-tasks' : 'native-and-arc-tasks',
    };
    const delay = !cursor && responses.historyDelayMs;
    return typeof delay === 'number' ? new Promise((resolve) => setTimeout(() => resolve(page), delay)) : page;
  }
  if (path === 'tasks/reviews' && responses.reviewUnavailable) throw new Error('SCENARIO_REVIEW_UNAVAILABLE');
  if (method === 'POST') {
    const result = taskResponse?.(path, body);
    if (result !== undefined) return structuredClone(result);
  }
  if (method !== 'GET') throw new Error(`SCENARIO_ACTION_UNAVAILABLE: ${path}`);
  if (path.startsWith('accounts/')) {
    const account = (responses.accounts as AccountsResult | undefined)?.accounts.find(
      (account) => account.id === decodeURIComponent(path.slice('accounts/'.length)),
    );
    if (account) return structuredClone(account);
  }
  const route = path.split('?')[0];
  if (route.startsWith('agents/timeline/') && responses[route]) {
    return readTimeline(responses[route] as AgentTimeline, path.endsWith('?recent=1'));
  }
  if (Object.hasOwn(responses, route)) return structuredClone(responses[route]);
  if (path.startsWith('tasks/runtime/')) {
    const id = path.slice('tasks/runtime/'.length);
    return {
      title: Object.values(conversations)
        .flat()
        .find((row) => row.id === id)?.title,
      runtimeStatus: ['running', 'inProgress'].includes(
        (responses[`agents/timeline/${id}`] as AgentTimeline)?.status ?? '',
      )
        ? 'active'
        : 'idle',
      observedAt: new Date().toISOString(),
    };
  }
  throw new Error(`SCENARIO_ROUTE_UNAVAILABLE: ${path}`);
}
export async function installScenario(name: string) {
  const [scenario, fixtureTheme] = name.split('@');
  const load = fixtures[`../tooling/acceptance/scenarios/${scenario}.json`];
  if (!load) throw new Error(`Unknown acceptance scenario: ${name}`);
  const data = (await load()) as Fixture;
  motionOverride = undefined;
  const requestedTheme = new URLSearchParams(window.location.search).get('theme') ?? fixtureTheme ?? data.theme;
  const fixture = { ...data, theme: requestedTheme === 'dark' ? ('dark' as const) : ('light' as const) };
  mcpResponse = mcpScenario(fixture.mcpHub);
  coordinationResponse = coordinationScenario(fixture.coordination);
  resetBoardObservation();
  boardOpen.set(false);
  centerView.set({ view: 'current', filter: 'all', resource: '' });
  beginScenario(name, fixture.detailTask === undefined ? undefined : `fixture-task-${fixture.detailTask}`);
  localStorage.setItem('arc-page', 'overview');
  const preferences = {
    'arc.topology-tuning': String(!!fixture.topologyTuning),
    'topology-layout': 'auto',
    'arc.homepage-mode': JSON.stringify(fixture.homepage?.mode ?? 'topology'),
    'arc.controller-sources': 'false',
    'device-link': fixture.deviceLink?.enabled === false || !fixture.deviceLink ? 'off' : 'on',
    'mcp-services': fixture.mcpHub ? 'on' : 'off',
    'arc.relay-hosting': String(!!fixture.relayHosting),
    'update-skipped-version': '',
    'arc.privacy': fixture.deviceLink ? 'false' : 'true',
    theme: fixture.theme,
    language: fixture.language,
    'arc.agent-order': JSON.stringify(fixture.agents),
    'agents-max-visible': String(fixture.maxVisibleAgents ?? 4),
    'quota-display': fixture.quotaDisplay ?? 'remaining',
    'quota-reset-display': fixture.resetDisplay ?? 'countdown',
    'task-bubble-density': fixture.bubbles?.density ?? 'standard',
    'task-bubble-width': fixture.bubbles?.width ?? 'medium',
    'task-bubble-auto-compact': fixture.bubbles?.autoCompact === false ? 'off' : 'on',
  };
  const now = new Date().toISOString();
  const defaults = Object.fromEntries(Object.entries(config.fields).map(([key, field]) => [key, field.default]));
  const status = {
    diagnostics: { findings: [] },
    ingresses: [
      {
        sources: [
          {
            id: 'fixture-source',
            ingressId: 'fixture-source',
            credential: { type: 'local' },
            product: 'claude',
            platform: 'anthropic',
            label: 'Claude',
            createdAt: now,
            connectedAt: 1,
            lastSeenAt: 1,
            state: 'connected',
          },
        ],
        id: 'fixture-source',
        name: 'Claude',
        controlSource: 'claude',
        transport: 'local',
        state: 'ready',
        running: true,
        error: '',
        enabled: true,
        auth: 'local',
        toolPolicy: 'all',
        config: { ...defaults, configured: true },
        url: '',
        oauth: { pending: [], grants: [] },
        verification: { verifiedAt: now },
      },
    ],
    ingressSummary: { running: 1, ready: 1, total: 1 },
    taskApprovalEnabled: true,
    autoOpenCodex: true,
    notificationsEnabled: false,
    core: {
      backendSession: 'acceptance-fixture',
      version: 'fixture',
      desktop: { state: 'ready', supported: true, message: '' },
      appServer: { state: 'ready', resources: {} },
      account: { state: 'ready' },
      resources: {},
      activeTurns: fixture.tasks.filter((task) => !task.completed && !task.outcome).length,
      activeWrites: 0,
      pendingInteractions: 0,
      logs: [],
    },
    deviceName: 'Acceptance',
    platform: 'darwin',
    version: 'fixture',
    connector: { state: 'ready' },
    tunnel: { state: 'ready' },
    config: defaults,
    logs: [],
  } as unknown as Status;
  if (fixture.coordination?.startsWith('ax')) {
    status.ingresses[0].sources!.push({
      ...status.ingresses[0].sources![0],
      id: 'fixture-codex',
      label: 'Codex',
      product: 'codex',
      platform: 'openai',
    });
  }
  if (fixture.sourceProducts) {
    const base = status.ingresses[0],
      source = base.sources![0];
    base.sources = fixture.sourceProducts.map((product, index) => {
      const meta = controlSourcePlatform(product);
      return {
        ...source,
        id: index === 0 ? source.id : `fixture-source-${product}`,
        product,
        platform: meta.id,
        label: fixture.expandedSources?.includes(meta.id) && product === 'claude' ? 'Claude account' : meta.displayName,
      };
    });
    const collapsed = base.sources
      .filter((source) => !fixture.expandedSources?.includes(source.platform))
      .map((source) => [nodeKey(-1, sourcePlatformNodeId(source.platform)), true]);
    Object.assign(preferences, {
      'arc.topology-mode': JSON.stringify(fixture.expandedSources ? 'tree' : 'flat'),
      'arc.topology-collapsed': JSON.stringify(Object.fromEntries(collapsed)),
      'arc.source-order': JSON.stringify(base.sources.map((source) => source.id)),
    });
  }
  homepageTaskFocus.set(undefined);
  homepageMode.set(fixture.homepage?.mode ?? 'topology');
  acceptPreferences(preferences);
  deviceResponse = deviceScenario(fixture.deviceLink);
  if (fixture.homepage && fixture.deviceLink)
    deviceView.set({ side: fixture.deviceLink.state.startsWith('member-') ? 'member' : 'controller' });
  if (fixture.remoteLink) {
    const base = status.ingresses[0];
    const remote = fixture.remoteLink;
    const source = {
      ...base.sources![0],
      id: 'source-personal',
      ingressId: 'relay-main',
      credential: { type: 'oauth-grant' as const, grantId: 'grant-personal' },
      label: 'Claude · Personal',
    };
    const pendingSource = {
      ...source,
      id: 'source-new',
      label: 'Claude',
      credential: { type: 'oauth-grant' as const, grantId: 'request-new' },
      connectedAt: remote.connected ? 1 : null,
      lastSeenAt: remote.connected ? 1 : null,
    };
    status.ingresses = remote.empty
      ? []
      : [
          {
            ...base,
            id: 'relay-main',
            transport: 'relay',
            auth: 'oauth',
            name: 'My relay',
            url: remote.url ?? 'https://relay.example.com/mcp',
            sources: [source, ...(remote.pending || remote.connected ? [pendingSource] : [])],
            oauth: {
              grants: [
                {
                  id: 'grant-personal',
                  clientName: 'Claude',
                  clientId: 'client-personal',
                  connectedAt: 1,
                  registeredAt: 1,
                },
              ],
              pending: remote.pending
                ? [
                    {
                      id: 'request-new',
                      sourceId: 'source-new',
                      product: 'claude',
                      clientName: 'Claude',
                      redirectUri: 'https://claude.ai/api/mcp/auth_callback',
                      resource: 'https://relay.example.com/mcp',
                      pairingCode: '4F7K',
                      status: 'pending',
                    },
                  ]
                : [],
            },
          },
          {
            ...base,
            id: 'secure-tunnel',
            name: 'ChatGPT tunnel',
            transport: 'openai-tunnel',
            controlSource: 'chatgpt',
            auth: 'openai',
            url: '',
            sources: [],
          },
        ];
    if (remote.local)
      status.ingresses = [
        {
          ...base,
          id: 'local-claude-code',
          name: 'Claude Code',
          sources: [
            {
              ...base.sources![0],
              id: 'local-source',
              ingressId: 'local-claude-code',
              connectedAt: null,
              lastSeenAt: null,
            },
          ],
        },
      ];
  }
  if (fixture.localAntigravity === 'revoked') {
    const base = status.ingresses[0];
    status.ingresses = [
      {
        ...base,
        id: 'local-antigravity',
        name: 'Antigravity',
        controlSource: 'gemini',
        sources: [
          {
            ...base.sources![0],
            id: 'fixture-antigravity',
            ingressId: 'local-antigravity',
            product: 'gemini',
            platform: 'google',
            label: 'Antigravity',
            state: 'revoked',
          },
        ],
      },
    ];
  }
  if (fixture.ingressStates) {
    const base = status.ingresses[0];
    status.ingresses = fixture.ingressStates.map((state, index) => ({
      ...structuredClone(base),
      id: index ? `fixture-connection-${index}` : base.id,
      state,
      running: ['ready', 'starting', 'stopping', 'degraded'].includes(state),
      error: ['error', 'degraded'].includes(state) ? 'Fixture connection failed.' : '',
      sources: index
        ? []
        : base.sources?.map((source) => ({
            ...source,
            state: state === 'ready' ? ('connected' as const) : ('disconnected' as const),
            connectedAt: state === 'ready' ? 1 : null,
          })),
    }));
  }
  const expectedRemote = fixture.hubRemoteFailure ? { id: 'fixture-remote', name: 'ARC HTTPS' } : undefined;
  if (expectedRemote) {
    const base = status.ingresses[0];
    status.ingresses.push({
      ...base,
      ...expectedRemote,
      transport: 'https',
      sources: [],
      state: 'error',
      running: false,
      error: 'Fixture remote tunnel failed.',
    });
  }
  const hubHealth: HubHealth = {
    core: fixture.hubCore ?? 'ready',
    remoteFaults: expectedRemote ? [expectedRemote] : [],
    remoteUnavailable: !!fixture.hubRemoteCheckFailed,
  };
  status.ingressSummary = {
    total: status.ingresses.length,
    running: status.ingresses.filter((entry) => entry.running).length,
    ready: status.ingresses.filter((entry) => entry.state === 'ready').length,
  };
  const sources = status.ingresses.flatMap((i) => i.sources ?? []);
  if (fixture.homepage && fixture.deviceLink?.state === 'member-controlled')
    sources.push({
      id: 'fixture-controller-source',
      ingressId: `peer:${'b10c'.repeat(16)}`,
      credential: { type: 'peer', deviceId: 'b10c'.repeat(16) },
      product: 'custom',
      platform: 'custom',
      label: 'Anchor Mac',
      createdAt: now,
      connectedAt: 1,
      lastSeenAt: 1,
      state: 'connected',
    });
  const inventory: Agent[] =
    fixture.agentInventory ??
    fixture.agents.map((agent) => ({
      agent,
      installed: true,
      available: true,
      enabled: true,
      status: 'ready',
      ...(agent === 'antigravity'
        ? { protocol: 'antigravity-stream-json', version: '1.5.14' }
        : { version: 'fixture' }),
    }));
  const activity: AgentActivitySnapshot = {
    observedAt: now,
    activeAgents: fixture.agents,
    agents: Object.fromEntries(fixture.agents.map((a) => [a, { sessions: [] }])),
  };
  const history = fixture.tasks.map(
    (_, index) =>
      fixture.previousTurnOutcomes ??
      (fixture.coordination && index === 1 ? ['failed' as const] : fixture.timeline ? [undefined] : []),
  );
  fixture.tasks.forEach((task, index) => {
    const createdAt = task.historyDate ?? now;
    activity.agents[task.agent].sessions.push({
      id: `fixture-task-${index}`,
      ...(task.parent === undefined
        ? {}
        : { parentSessionId: `fixture-task-${task.parent}`, relationKind: task.relationKind ?? 'subagent' }),
      source: task.direct ? 'transcript' : task.agent === 'codex' ? 'codex-thread' : 'arc-task',
      title: task.title,
      headline: task.headline,
      phase: task.phase,
      turnId: `fixture-turn-${index}-${history[index].length + 1}`,
      project: '/workspace/acceptance',
      projectName: task.projectName,
      turnCount: task.turnCount,
      phaseSince: now,
      turnStartedAt: new Date(Date.parse(createdAt) - (task.elapsedSeconds ?? 83) * 1000).toISOString(),
      startedAt: createdAt,
      timeline: true,
      ...(task.originController
        ? {
            origin: {
              sourceId: 'fixture-controller-source',
              sourceLabel: 'Anchor Mac',
              deviceId: 'b10c'.repeat(16),
              peerOrigin: { sourceId: 'fixture-upstream-source', sourceLabel: 'ChatGPT', controlSource: 'chatgpt' },
            },
          }
        : task.originSource
          ? { origin: { sourceId: sources[0]?.id } }
          : {}),
      recentSteps: ['thinking', 'command', 'file'],
      recentContent: ['Reviewed project files', task.headline],
      dispatchSummary: {
        ...(!task.direct ? { controlSource: { id: 'fixture-source', label: 'Claude', kind: 'claude' } } : {}),
        ...(task.spec ?? { model: 'gpt-6.1-sol', effort: 'high', serviceTier: 'priority' }),
      },
      ...(task.approval
        ? {
            interaction: {
              kind: 'permission' as const,
              summary: 'Read README.md',
              command: 'cat README.md',
              canRespond: true,
              respond: {
                via: 'act' as const,
                op: 'codex_respond' as const,
                args: { id: `fixture-interaction-${index}`, backendSession: 'fixture' },
              },
            },
          }
        : {}),
      ...(task.question
        ? {
            interaction: {
              kind: 'question' as const,
              method: 'item/tool/requestUserInput',
              summary: 'Select a fixture option',
              questions: [
                { id: 'choice', question: 'Choose an option', options: [{ label: 'Alpha' }, { label: 'Beta' }] },
              ],
              canRespond: true,
              respond: {
                op: 'codex_respond' as const,
                args: { id: `fixture-interaction-${index}`, backendSession: 'fixture' },
              },
            },
          }
        : {}),
      ...(task.interaction ? { interaction: task.interaction } : {}),
    });
  });
  const portraitAccounts = fixture.topologyAccounts === 'dense';
  const topologyAccounts =
    fixture.topologyAccounts === 'device-portrait'
      ? installDevicePortraitAccounts(status, activity)
      : portraitAccounts
        ? installDenseTopologyAccounts(status, activity)
        : fixture.topologyAccounts || name === 'topology-accounts'
          ? installTopologyAccounts(status, activity)
          : [];
  if (topologyAccounts.length) sources.splice(0, sources.length, ...status.ingresses.flatMap((i) => i.sources ?? []));
  if (fixture.topologyAccounts === 'device-portrait')
    acceptPreferences({
      'arc.topology-mode': JSON.stringify('tree'),
      'arc.source-order': JSON.stringify(sources.map((source) => source.id)),
    });
  if (portraitAccounts) acceptPreferences({ 'arc.source-order': JSON.stringify(sources.map((source) => source.id)) });
  const timelines: Record<string, AgentTimeline> = {};
  fixture.tasks.forEach((task, taskIndex) => {
    const session = activity.agents[task.agent].sessions.find((session) => session.id === `fixture-task-${taskIndex}`)!;
    const entries: AgentTimelineEntry[] = [];
    const summaries: NonNullable<AgentTimeline['turnDispatchSummaries']> = {};
    const turnStatuses: Record<string, string> = {};
    const count = history[taskIndex].length + 1;
    for (let turnIndex = 1; turnIndex <= count; turnIndex++) {
      const turnId = `fixture-turn-${taskIndex}-${turnIndex}`;
      const outcome = turnIndex === count ? task.outcome : history[taskIndex][turnIndex - 1];
      const live = !task.completed && !outcome && turnIndex === count;
      turnStatuses[turnId] = task.unconfirmed ? 'unknown' : (outcome ?? (live ? 'running' : 'completed'));
      const start = Date.parse(session.turnStartedAt!) - (count - turnIndex) * 180000;
      const rows: TimelineRow[] = task.entries
        ? structuredClone(task.entries)
        : [
            {
              type: 'user',
              status: 'completed',
              text:
                turnIndex === 1
                  ? 'Review the project and check the configuration.\n\nKeep the existing behavior while making the requested changes.'
                  : 'Apply the changes and run the project checks.',
            },
            {
              type: 'thinking',
              status: 'completed',
              text: 'I will read the current configuration and preserve its documented behavior.',
              durationMs: 3200,
            },
            {
              type: 'command',
              status: 'completed',
              command: 'cat package.json',
              cwd: '/workspace/acceptance',
              output: {
                state: 'available',
                text: '{ "scripts": { "check": "tsc --noEmit" } }',
                truncated: false,
                sha256: 'fixture',
                hashScope: 'excerpt',
              },
              durationMs: 300,
              exitCode: 0,
            },
            {
              type: 'thinking',
              status: 'completed',
              text: 'The existing check command covers the changed TypeScript files.',
              durationMs: 2800,
            },
            {
              type: 'text',
              status: 'completed',
              text: 'The project configuration is ready. I am applying the change next.',
            },
            {
              type: 'file',
              status: 'completed',
              path: '/workspace/acceptance/config.json',
              operation: 'edit',
              changes: [{ path: '/workspace/acceptance/config.json', operation: 'edit' }],
              durationMs: 1400,
            },
            { type: 'tool', status: 'completed', title: 'Read project metadata', durationMs: 600 },
            {
              type: 'plan',
              status: 'completed',
              plan: [
                {
                  content: {
                    state: 'available',
                    text: 'Verify project changes',
                    truncated: false,
                    sha256: 'fixture',
                    hashScope: 'excerpt',
                  },
                  status: live ? 'in_progress' : 'completed',
                },
              ],
            },
            (task.approval || task.question || task.interaction) && live
              ? { type: 'interaction', status: 'pending', interaction: session.interaction }
              : {
                  type: 'command',
                  status: outcome ?? (live ? 'running' : 'completed'),
                  command: 'npm run check',
                  cwd: '/workspace/acceptance',
                  ...(live
                    ? {}
                    : {
                        durationMs: 1700,
                        ...(outcome === 'failed' ? { exitCode: 1 } : outcome ? {} : { exitCode: 0 }),
                      }),
                },
          ];
      if (!task.entries && outcome === 'failed')
        rows.push({ type: 'error', status: 'failed', text: 'The sample verification command failed.' });
      if (!task.entries && !live && !outcome)
        rows.push({
          type: 'text',
          status: 'completed',
          phase: 'final_answer',
          text:
            task.finalAnswer ??
            'The requested changes are complete.\n\n| Check | Result |\n| --- | --- |\n| Configuration | Updated |\n| TypeScript | Passed |\n\n- Preserved existing behavior.\n- Verified the changed files.',
        });
      if (name.startsWith('relay-')) {
        const edit = rows.find((row) => row.type === 'file');
        if (edit?.changes?.[0]) Object.assign(edit.changes[0], { added: 12, removed: 3 });
        rows.splice(3, 0, {
          type: 'interaction',
          status: 'completed',
          interaction: { kind: 'permission', summary: 'Read project files', respond: {} },
          response: {
            result: { decision: 'accept' },
            origin: {},
            answeredBy: { kind: 'source', sourceId: 'fixture-claude', label: 'Claude', brand: 'claude' },
            resolvedAt: now,
          },
        });
        const narration = rows.find((row) => row.type === 'text');
        if (narration && live && !task.approval) narration.status = 'running';
        const command = [...rows].reverse().find((row) => row.type === 'command');
        if (command)
          command.output = {
            state: 'available',
            text:
              outcome === 'failed'
                ? 'Type error: expected a string.\nCheck config.json.'
                : 'Checking configuration…\nValidating project types…',
            truncated: false,
            sha256: 'fixture',
            hashScope: 'excerpt',
          };
      }
      for (const [index, row] of rows.entries()) {
        const at = new Date(start + index * 4000).toISOString();
        entries.push({
          id: `${turnId}-entry-${index}`,
          turnId,
          cursor: entries.length + 1,
          position: entries.length,
          startedAt: at,
          updatedAt: at,
          ...(['completed', 'failed', 'cancelled'].includes(row.status)
            ? { endedAt: new Date(Date.parse(at) + (row.durationMs ?? 1000)).toISOString() }
            : {}),
          ...row,
        });
      }
      summaries[turnId] =
        turnIndex === 1 && count > 1
          ? { controlSource: { kind: 'local-cli' }, model: 'gpt-5.6-sol', effort: 'medium' }
          : session.dispatchSummary!;
    }
    for (const turnId of Object.keys(summaries)) {
      const prompt = entries.find((entry) => entry.turnId === turnId && entry.type === 'user');
      if (prompt && !task.direct) prompt.controlSource = summaries[turnId]?.controlSource;
    }
    timelines[`agents/timeline/${session.id}`] = {
      sessionId: session.id,
      status: task.unconfirmed ? 'unknown' : (task.outcome ?? (task.completed ? 'completed' : 'running')),
      entries,
      cursor: entries.length,
      executionEvidence: true,
      coverage: { state: 'complete', truncated: false },
      dispatchSummary: session.dispatchSummary,
      turnDispatchSummaries: summaries,
      turnStatuses,
      ownership: task.ownership,
    };
  });
  conversations = Object.fromEntries(
    fixture.agents.map((agent) => {
      const current = activity.agents[agent].sessions.map((session) => {
        const task = fixture.tasks[Number(session.id.replace('fixture-task-', ''))];
        return {
          id: session.id,
          parentSessionId: session.parentSessionId,
          relationKind: session.relationKind,
          preview: task?.assignment,
          source: session.source as AgentConversation['source'],
          title: session.title,
          project: session.project,
          projectName: session.projectName,
          turnCount: session.turnCount,
          createdAt: session.startedAt ?? null,
          ...(task?.historyDate
            ? {
                status: 'completed',
                updatedAt: task.historyDate,
                dispatchSummary: session.dispatchSummary,
                turnId: session.turnId,
                turnStartedAt: session.turnStartedAt,
                turnEndedAt: task.historyDate,
              }
            : {}),
        };
      });
      const today = new Date(now);
      today.setHours(0, 0, 0, 0);
      const history: AgentConversation[] = fixture.panelHistory
        ? Array.from({ length: fixture.historyRows ?? 24 }, (_, index) => {
            const id = `fixture-history-${agent}-${index}`,
              title = `Review project change ${index + 1}`;
            const start =
              index < 3
                ? Math.max(today.getTime(), Date.parse(now) - (index + 1) * 60000)
                : today.getTime() - (index - 2) * 86400000;
            const createdAt = new Date(start).toISOString(),
              endedAt = new Date(start + 83000).toISOString(),
              turnId = `${id}-turn`;
            const status = fixture.metadataOnlyHistory
              ? ['completed', 'failed', 'cancelled', null][index % 4]
              : undefined;
            if (!fixture.metadataOnlyHistory || start >= today.getTime())
              timelines[`agents/timeline/${id}`] = {
                sessionId: id,
                status: status ?? 'completed',
                entries: [
                  {
                    id: `${id}-prompt`,
                    turnId,
                    type: 'user',
                    status: 'completed',
                    startedAt: createdAt,
                    updatedAt: createdAt,
                    text: title,
                    cursor: 1,
                    position: 0,
                  },
                  {
                    id: `${id}-answer`,
                    turnId,
                    type: 'text',
                    status: 'completed',
                    phase: 'final_answer',
                    startedAt: endedAt,
                    updatedAt: endedAt,
                    endedAt,
                    text: 'The project changes have been reviewed.',
                    cursor: 2,
                    position: 1,
                  },
                ],
                cursor: 2,
                executionEvidence: true,
                coverage: { state: 'complete', truncated: false },
                turnStatuses: { [turnId]: status ?? 'completed' },
              };
            return {
              id,
              source: agent === 'codex' ? 'codex-thread' : 'arc-task',
              title,
              project: '/workspace/acceptance',
              createdAt,
              status,
            };
          })
        : [];
      return [agent, [...current, ...history].map((row) => ({ ...row, agent }))];
    }),
  );
  const records: import('./state/tasks').TaskRecord[] = fixture.tasks.flatMap((task, index) => {
    if (task.direct) return [];
    const session = activity.agents[task.agent].sessions.find((s) => s.id === `fixture-task-${index}`)!;
    return [
      {
        agent: task.agent,
        turnId: session.turnId ?? undefined,
        requestId: `fixture-request-${index}`,
        threadId: `fixture-task-${index}`,
        state: task.approval ? 'awaiting-approval' : 'completed',
        createdAt: session.startedAt ?? now,
        updatedAt: session.startedAt ?? now,
        origin: {
          ingressId: 'fixture-source',
          sourceId: 'fixture-source',
          ...(topologyAccounts.length ? session.origin : {}),
        },
        approval: { decision: 'automatic', source: 'remote', at: now },
        task: {
          kind: 'create',
          title: task.title,
          prompt: task.headline,
          input: [],
          directory: '/workspace/acceptance',
          settings: {},
        },
      },
    ];
  });
  if (['source-panel-turn-preview', 'source-panel-live-preview'].includes(name) && records[0]) {
    const original = records[0];
    for (let turn = 1; turn <= 4; turn++) {
      records.push({
        ...original,
        requestId: `fixture-older-dispatch-${turn}`,
        turnId: `fixture-turn-0-${turn}`,
        ...(turn === 1 ? { error: { code: -32603, message: 'Synthetic historical error' } } : {}),
        task: { ...original.task, kind: 'send', title: `Earlier completed dispatch ${turn}` },
      });
    }
    for (const entry of timelines['agents/timeline/fixture-task-0'].entries) {
      if (entry.phase === 'final_answer') {
        entry.text = `Synthetic answer for ${entry.turnId}`;
        if (name === 'source-panel-live-preview' && entry.turnId === 'fixture-turn-0-21') {
          entry.phase = undefined;
          entry.text = 'Synthetic running answer';
        }
      }
    }
  }
  if (fixture.dispatchHistory && records[0]) {
    records.push({
      ...records[0],
      requestId: 'fixture-historical-dispatch',
      turnId: 'fixture-turn-0-1',
      createdAt: new Date(Date.parse(now) - 86400000).toISOString(),
      task: { ...records[0].task, title: 'Earlier completed dispatch' },
    });
    for (const [index, state] of ['awaiting-approval', 'reserved', 'not-executed', 'unconfirmed', 'failed'].entries()) {
      records.push({
        ...records[0],
        requestId: `fixture-submission-${index}`,
        turnId: undefined,
        state,
        ...(state === 'reserved' ? { submissionStage: 'desktop-preparing' } : {}),
        ...(state === 'failed' ? { error: { code: 'DESKTOP_SNAPSHOT_VERSION_UNSUPPORTED', version: 99 } } : {}),
        task: { ...records[0].task, title: `Submission ${state}` },
      });
    }
    records.unshift({
      ...records[0],
      requestId: 'fixture-desktop-recovery',
      turnId: undefined,
      threadId: undefined,
      state: 'awaiting-approval',
      desktopRecovery: {
        state: 'waiting-for-local',
        decisionId: '00000000-0000-4000-8000-000000000001',
        reason: 'activity-unconfirmed',
        target: { pid: 123 },
      },
      task: { ...records[0].task, title: 'Prepare Desktop for dispatch' },
    });
  }
  const routingByTask: Record<string, RequestRouting> = Object.fromEntries(
    fixture.tasks.flatMap((task, index) =>
      task.requestRouting
        ? [
            [
              `fixture-task-${index}`,
              {
                state: task.requestRouting,
                deferUntil: task.requestRouting === 'deferred' ? Date.parse(now) + 15000 : null,
                pausedBy: task.requestRouting === 'paused' ? 'user' : null,
                reason: {
                  deferred: 'user-present',
                  paused: 'explicit-or-dock-interaction',
                  routed: 'handoff-now',
                  'not-routable': 'no-source-binding',
                }[task.requestRouting],
              },
            ],
          ]
        : [],
    ),
  );
  taskResponse = taskScenario(
    timelines,
    activity,
    records,
    () => {
      activity.observedAt = new Date().toISOString();
      const visible = {
        ...activity,
        agents: Object.fromEntries(
          Object.entries(activity.agents).map(([agent, group]) => [
            agent,
            {
              sessions: group.sessions.filter((session) =>
                ['running', 'inProgress'].includes(timelines[`agents/timeline/${session.id}`]?.status ?? ''),
              ),
            },
          ]),
        ),
      };
      responses['agents/activity'] = visible;
      acceptActivity(structuredClone(visible));
    },
    routingByTask,
  );
  const permissionData = { items: [], observedAt: now };
  const subscriptionData: Snapshot = {
    instanceId: 'fixture',
    revision: 1,
    settings: { enabled: !!fixture.quota, refreshMinutes: 30, agentProviders: {} },
    providers: fixture.quota
      ? [
          {
            providerId: 'codex',
            agentId: 'codex',
            agentIds: ['codex'],
            name: 'ChatGPT',
            eligible: true,
            state: 'ready',
            refreshing: false,
            observedAt: new Date(Date.parse(now) - 120000).toISOString(),
            blockedPoolIds: [],
            hasCredential: true,
            acceptsKey: false,
            displayWindowId: 'weekly',
            windows: [
              {
                id: 'five-hour',
                poolId: 'main',
                label: 'five_hour',
                usedPercent: 73,
                resetsAt: new Date(Date.parse(now) + 2 * 3600000).toISOString(),
              },
              {
                id: 'weekly',
                poolId: 'main',
                label: 'weekly',
                usedPercent: 68,
                resetsAt: new Date(Date.parse(now) + 3 * 86400000).toISOString(),
              },
              ...(fixture.quota === 'session-week-month'
                ? [
                    {
                      id: 'monthly',
                      poolId: 'main',
                      label: 'monthly',
                      usedPercent: 0,
                      resetsAt: new Date(Date.parse(now) + 8 * 86400000).toISOString(),
                    },
                  ]
                : []),
            ],
          },
        ]
      : [],
  };
  if (fixture.quota === 'single-ring-pace') {
    const template = subscriptionData.providers[0];
    const week = 7 * 86400000;
    subscriptionData.providers = [
      { agent: 'codex', usedPercent: 75, timeRemaining: 0.55 },
      { agent: 'cursor', usedPercent: 45, timeRemaining: 0.55 },
      { agent: 'opencode', usedPercent: 27, timeRemaining: 3 / 7 },
    ].map(({ agent, usedPercent, timeRemaining }) => ({
      ...template,
      providerId: agent,
      agentId: agent,
      agentIds: [agent],
      name: agent,
      windows: [
        {
          id: 'weekly',
          poolId: 'main',
          label: 'weekly',
          usedPercent,
          resetsAt: new Date(Date.parse(now) + week * timeRemaining).toISOString(),
        },
      ],
    }));
  }
  if (fixture.quota === 'antigravity') {
    const minutesAfter = (minutes: number) => new Date(Date.parse(now) + minutes * 60000).toISOString();
    const template = subscriptionData.providers[0];
    subscriptionData.providers = [
      {
        ...template,
        providerId: 'antigravity',
        agentId: 'antigravity',
        agentIds: ['antigravity'],
        name: 'Antigravity',
        observedAt: minutesAfter(-1),
        displayWindowId: 'gemini-week',
        windows: [
          {
            id: 'gemini-session',
            poolId: 'gemini',
            scope: 'Gemini',
            label: 'five_hour',
            usedPercent: 15,
            resetsAt: minutesAfter(174),
          },
          {
            id: 'other-session',
            poolId: 'other',
            scope: 'Claude/GPT',
            label: 'five_hour',
            usedPercent: 0,
            resetsAt: minutesAfter(300),
          },
          {
            id: 'gemini-week',
            poolId: 'gemini',
            scope: 'Gemini',
            label: 'weekly',
            usedPercent: 4,
            resetsAt: minutesAfter(9960),
          },
          {
            id: 'other-week',
            poolId: 'other',
            scope: 'Claude/GPT',
            label: 'weekly',
            usedPercent: 0,
            resetsAt: minutesAfter(9300),
          },
        ],
      },
    ];
  }
  if (fixture.claudeQuota) {
    subscriptionData.settings.enabled = true;
    subscriptionData.providers.push({
      providerId: 'claude-code',
      agentId: 'claude',
      agentIds: ['claude'],
      name: 'Claude',
      eligible: true,
      state: 'ready',
      refreshing: false,
      observedAt: now,
      blockedPoolIds: [],
      hasCredential: true,
      acceptsKey: false,
      displayWindowId: 'seven-day',
      windows: [
        {
          id: 'five-hour',
          poolId: 'subscription',
          label: 'five_hour',
          usedPercent: 31,
          resetsAt: new Date(Date.parse(now) + 2 * 3600000).toISOString(),
        },
        {
          id: 'seven-day',
          poolId: 'subscription',
          label: 'seven_day',
          usedPercent: 64,
          resetsAt: new Date(Date.parse(now) + 3 * 86400000).toISOString(),
        },
      ],
    });
  }
  const observed = {
    ...activity,
    agents: Object.fromEntries(
      Object.entries(activity.agents).map(([agent, group]) => [
        agent,
        {
          sessions: group.sessions.filter(
            (session) => !fixture.tasks[Number(session.id.replace('fixture-task-', ''))]?.historyDate,
          ),
        },
      ]),
    ),
  };
  const initialActivity = {
    ...observed,
    agents: Object.fromEntries(
      Object.entries(observed.agents).map(([agent, group]) => [
        agent,
        {
          sessions: group.sessions.filter((session) => {
            const task = fixture.tasks[Number(session.id.replace('fixture-task-', ''))];
            return !task?.outcome && !task?.unconfirmed;
          }),
        },
      ]),
    ),
  };
  responses = {
    dispatchModels: fixture.dispatchModels,
    reviewUnavailable: fixture.reviewUnavailable,
    ...timelines,
    status,
    source: { sources },
    agents: { agents: inventory },
    'agents/activity': initialActivity,
    tasks: { records },
    permissions: permissionData,
    subscriptions: subscriptionData,
    preferences,
    'relay/list': {
      relays:
        fixture.remoteLink && !fixture.remoteLink.empty && !fixture.remoteLink.local
          ? [
              {
                id: 'relay-host',
                ingressId: 'relay-main',
                name: 'My relay',
                url: 'https://relay.example.com',
                owner: !fixture.remoteLink.joined,
                workerVersion: 'fixture',
              },
            ]
          : [],
      version: 'fixture',
    },
    'relay/progress': fixture.relayProgress ?? { phase: 'idle' },
    'codex/login': { state: 'authenticated' },
    'local-access/status': {
      codeAvailable: true,
      desktopAvailable: true,
      antigravityAvailable: fixture.localAntigravity !== 'unavailable',
      antigravityInstalled: false,
    },
    localAntigravity: fixture.localAntigravity,
  };
  responses.historyDelayMs = fixture.historyDelayMs;
  responses.slowDock = fixture.slowDock;
  responses.timelineRecent = name === 'timeline-recent' || name === 'source-panel-live-preview';
  responses.livePreviewReads = name === 'source-panel-live-preview' ? [] : undefined;
  responses.statusUnavailable = fixture.statusUnavailable;
  responses.hubHealth = hubHealth;
  responses.expectedRemote = expectedRemote;
  responses['accounts'] = { accounts: topologyAccounts, login: null } satisfies AccountsResult;
  srcConversationResponse = srcConversationsScenario();
  fixture.tasks.forEach((task, index) => {
    if (task.previewFailure) responses[`preview-failure/fixture-task-${index}`] = true;
    if (task.previewDelayMs) responses[`preview-delay/fixture-task-${index}`] = task.previewDelayMs;
  });
  if (name.startsWith('agent-platform-') || fixture.deviceLink) setPrivacy(false);
  accountResponse =
    ['accounts', 'source-panel'].includes(name) || name.startsWith('agent-platform-')
      ? accountScenario(status, sources, name)
      : undefined;
  updates.set((old) => ({ ...old, checked: true, error: '' }));
  responses['service'] = { supported: true, enabled: false };
  connector.set({
    status,
    hubHealth: readOnlyBrowser ? undefined : hubHealth,
    sources,
    sourcesLoaded: true,
    busy: '',
    loading: false,
    error: fixture.statusUnavailable ? 'Connection status is unavailable in this fixture.' : '',
    feedback: [],
  });
  agents.set({ items: inventory, loaded: true, loading: false, saving: '', error: fixture.agentDiscoveryError ?? '' });
  if (status.core.backendSession) resetActivityCore(status.core.backendSession);
  resetTaskExecutions();
  acceptActivity(observed);
  acceptActivity(initialActivity);
  if (!fixture.coldTaskPreviews)
    for (const [agent, data] of Object.entries(observed.agents))
      for (const session of data.sessions)
        acceptTaskExecution(agent, session.id, timelines[`agents/timeline/${session.id}`]);
  tasks.set({
    records: fixture.slowDock === 'dispatches' ? [] : records,
    loading: fixture.slowDock === 'dispatches',
    error: '',
  });
  permissions.set({ data: permissionData, loading: false, error: '' });
  subscriptions.set({ snapshot: subscriptionData, error: '' });
  return async () => {
    if (fixture.tasks.some((task) => task.completed)) {
      await settledViewModel();
      const finished = {
        ...observed,
        agents: Object.fromEntries(
          Object.entries(observed.agents).map(([agent, data]) => [
            agent,
            {
              sessions: data.sessions.filter((session) => {
                const task = fixture.tasks[Number(session.id.replace('fixture-task-', ''))];
                return !task?.completed && !task?.outcome && !task?.unconfirmed;
              }),
            },
          ]),
        ),
      };
      responses['agents/activity'] = finished;
      acceptActivity(finished);
      if (!fixture.coldTaskPreviews)
        for (const [agent, data] of Object.entries(observed.agents))
          for (const session of data.sessions)
            acceptTaskExecution(agent, session.id, timelines[`agents/timeline/${session.id}`]);
    }
    openSnapshotPanel(fixture.panel);
    if (fixture.slowDock === 'dispatches') void refreshTasks();
    if (fixture.platformAgent) selectAgentPanel({ type: 'platform', agent: fixture.platformAgent });
    if (fixture.detailTask !== undefined) {
      await settledViewModel();
      const task = fixture.tasks[fixture.detailTask];
      const session = activity.agents[task.agent].sessions.find(
        (session) => session.id === `fixture-task-${fixture.detailTask}`,
      )!;
      selectAgentPanel({
        type: 'task',
        agent: task.agent,
        session: {
          ...session,
          orderAt: Date.parse(session.startedAt!),
          observed: !task.completed && !task.outcome && !task.unconfirmed,
          ...(task.outcome || task.completed ? { status: task.outcome ?? 'completed', endedAt: Date.parse(now) } : {}),
        },
      });
    }
    if (fixture.sourceSetup) onboarding.set(fixture.sourceSetup);
    if (fixture.connectionSetup) connectionSetup.set(fixture.connectionSetup);
    if (fixture.page)
      navigation.set({
        page: fixture.page,
        settingsExperimental: fixture.settingsExperimental,
        connectionsOpen: fixture.connectionsOpen,
        remoteConnectionId: fixture.remoteConnectionId,
        remoteSourceId: fixture.remoteSourceId,
      });
    if (fixture.update) {
      const update = fixture.update;
      if (name === 'updates-history') responses['updates/history'] = releaseHistory.slice(0, 2);
      Object.defineProperty(window, 'mygo', {
        configurable: true,
        value: {
          async callWith(method: string, [command]: unknown[]) {
            if (method === 'DesktopService.Command') {
              if (command === 'check_update')
                return update.version
                  ? {
                      rid: 1,
                      currentVersion: update.currentVersion ?? '0.0.0',
                      version: update.version,
                      body: update.notes,
                      rawJson: { notes_zh_cn: update.notesZh },
                    }
                  : null;
              if (command === 'download_update' || command === 'close_update' || command === 'install_update') return;
            }
            throw new Error(`Unexpected update fixture call: ${method} ${JSON.stringify(command)}`);
          },
          on() {
            return () => {};
          },
        },
      });
      if (update.version) await checkUpdate();
      updates.set((old) => ({ ...old, ...update, checked: true, panelOpen: fixture.updatePanel !== false }));
    }
    await settledViewModel();
    finishScenario();
    for (let frame = 0; frame < 120; frame++) {
      const state = scenarioReadiness(taskPanelSnapshot());
      if (state?.error) throw new Error(state.error);
      if (state?.ready) {
        document.documentElement.dataset.scenarioReady = name;
        return;
      }
      await new Promise(requestAnimationFrame);
    }
    throw new Error('Fixture task detail did not finish loading');
  };
}
