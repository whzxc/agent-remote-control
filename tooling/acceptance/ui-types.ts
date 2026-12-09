import type { Page } from 'playwright';
import type { ActivityEntity } from '../../ui/topology/compact.ts';
import type { Scene } from '../../ui/topology/solve.ts';
import type { PaintNode } from '../../ui/topology/render.ts';
import type { ViteDevServer } from 'vite-plus';

export type Messages = Record<string, string>;
export type Viewport = { width: number; height: number };
export type Bounds = Viewport & { x: number; y: number };

export type FixtureTask = {
  title: string;
  agent: string;
  headline: string;
  phase: string;
  parent?: number;
  relationKind?: string;
  finalAnswer?: string;
  ownership?: { dispatchBackend: { backend: string; reason?: string } };
  entries?: { phase?: string; type: string; text: string }[];
  question?: boolean;
  approval?: boolean;
  completed?: boolean;
  originController?: boolean;
  originSource?: boolean;
  projectName?: string;
  turnCount?: number;
  historyDate?: string;
  spec?: { model?: string; effort?: string; serviceTier?: string };
};

export type ScenarioFixture = {
  theme: 'light' | 'dark';
  language: 'en' | 'zh-CN';
  agents: string[];
  tasks: FixtureTask[];
  viewports?: Viewport[];
  clock?: string;
  timezone?: string;
  bothThemes?: boolean;
  browser?: boolean;
  layoutFixture?: boolean;
  homepage?: { mode: 'tasks' | 'topology'; check?: string; remoteTaskCount?: number };
  page?: string;
  sourceSetup?: { step: string };
  connectionSetup?: object;
  panel?: { kind: 'agent' | 'source' | 'none'; id?: string };
  deviceLink?: { state: string; enabled?: boolean };
  coordination?: string;
  connectionsOpen?: boolean;
  sourceProducts?: string[];
  topologyAccounts?: boolean | 'dense' | 'device-portrait';
  update?: { phase?: string; ready?: object };
  updatePanel?: boolean;
  historyDelayMs?: number;
  slowDock?: 'accounts' | 'dispatches';
  coldTaskPreviews?: boolean;
  metadataOnlyHistory?: boolean;
  settingsExperimental?: boolean;
  agentDisplay?: boolean;
  agentDetail?: boolean;
  layerEntryCheck?: boolean;
  relayHosting?: boolean;
  mcpHub?: string;
  detailTask?: number;
  taskModelChoice?: boolean;
  taskRelationships?: boolean;
};

export type TopologyNode = PaintNode & {
  group?: { members: string[] };
  platform?: string;
  quota?: { windows: { id: string; usedPercent: number }[] };
  hasChildren?: boolean;
  endpoint?: boolean;
  attention?: boolean;
  unread?: unknown[];
  position?: { x: number; y: number; size: number; aop: number };
};

export type TopologyView = {
  orientation: 'landscape' | 'portrait';
  orientationPending: boolean;
  origin: { x: number; y: number };
  solver: { scene: Scene & { left: ActivityEntity[]; right: ActivityEntity[] }; expanded: string[] };
  nodes: TopologyNode[];
  groups: (TopologyNode & { members: string[]; folded: boolean })[];
  panel?: Bounds | null;
  tasks: { count?: number }[];
};

export type ScenarioModel = {
  scenario?: { ready: boolean; error?: string };
  layoutSettled?: boolean;
  homepage?: {
    mode: 'tasks' | 'topology';
    tasks: { id: string; agent: string; key: string; group: string; deviceId?: string; step?: string }[];
  } | null;
  topology?: TopologyView | null;
  taskDetail?: { id?: string; state: string; turnId?: string; timeline?: unknown } | null;
  coordination: { attention: { count: number | null } };
  panels: { agent?: { agent?: string } | null; source?: string | null };
};

export type ScenarioRow = {
  name: string;
  theme: string;
  width: number;
  height: number;
  key: string;
  errors: string[];
  baseline: string;
  changedPixels: number | null;
  changedRatio: number | null;
  [evidence: string]: unknown;
};

export type ScenarioContext = {
  page: Page;
  fixture: ScenarioFixture;
  name: string;
  width: number;
  height: number;
  key: string;
  row: ScenarioRow;
  root: string;
  out: string;
  screenshots: boolean;
  errors: string[];
  setup: boolean;
  behavior: boolean;
  model?: ScenarioModel | { layouts: unknown[] };
  server?: ViteDevServer;
  fixtureURL?: string;
};

export type ScenarioCheck = {
  stage: 'beforeNavigate' | 'prepare' | 'verify' | 'afterCapture' | 'layout';
  order: number;
  visual?: boolean;
  run: (context: ScenarioContext) => Promise<void>;
};

declare global {
  interface Window {
    __ARC_VIEW_MODEL__: () => ScenarioModel;
    __timelineOpenScroll: Promise<{ top: number; gap: number }>;
    mountTaskDock: (width: number, count: number) => void;
  }
}
