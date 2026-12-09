declare module 'arc-fixture:scenarios.ts' {
  export function scenarioResponse(
    path: 'source',
    method: 'GET',
  ): { sources: { product: string; authorizationFacts?: { email?: string }; label: string }[] };
  export function scenarioResponse(path: string, method: string, body?: unknown): unknown;
  export function setScenarioReducedMotion(value: boolean | undefined): void;
}
declare module 'arc-fixture:state/appEnvironment.ts' {
  export function refreshAppEnvironment(): Promise<void>;
}
declare module 'arc-fixture:state/connector.ts' {
  export function notify(text: string, options?: { errorSource?: string }): void;
}
declare module 'arc-fixture:controlSources.ts' {
  export function controlSource(id: string): { displayName: string } | undefined;
}
declare module 'arc-fixture:state/activityBubbles.ts' {
  type Activity = Record<string, Record<string, unknown>[]>;
  export const trackedActivity: { set(update: (previous: Activity) => Activity): void };
}
declare module 'arc-fixture:devices/tasks.ts' {
  export const deviceTasks: { get(): Record<string, { error?: string; snapshot?: { tasks: unknown[] } }> };
}
declare module 'arc-fixture:platform.ts' {
  export const isDesktop: boolean;
}
