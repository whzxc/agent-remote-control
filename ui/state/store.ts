import { useSyncExternalStore } from 'react';
import { readOnlyBrowser } from '../browserMode';

export function createStore<T>(initial: T) {
  let value = initial;
  const listeners = new Set<() => void>();
  const get = () => value;
  const subscribe = (listener: () => void) => {
    listeners.add(listener);
    return () => {
      listeners.delete(listener);
    };
  };
  const set = (next: T | ((previous: T) => T)) => {
    const updated = typeof next === 'function' ? (next as (previous: T) => T)(value) : next;
    if (Object.is(value, updated)) return;
    value = updated;
    listeners.forEach((listener) => listener());
  };
  return {
    get,
    set,
    subscribe,
    use: () => useSyncExternalStore(subscribe, get),
  };
}
const browserLocalPreferences = new Set(['theme']);
const preferenceListeners = new Map<string, (raw: string | null) => void>();
let applyingPreferences = false;
let preferencesReady: Promise<void> | undefined;
export function preparePreferences(): Promise<void> {
  return (preferencesReady ??= import('../api')
    .then(async ({ api }) => {
      localStorage.removeItem('arc.approved-source-labels');
      localStorage.removeItem('update-announcement');
      const defaults = await api<Record<string, string>>('preferences');
      if (readOnlyBrowser) {
        acceptPreferences(defaults, { remote: true });
        return;
      }
      const values: Record<string, string> = {};
      for (const key of [...Object.keys(defaults), ...preferenceListeners.keys()]) {
        const value = localStorage.getItem(key);
        if (value !== null) values[key] = value;
      }
      acceptPreferences(await api<Record<string, string>>('preferences/import', 'POST', { values }));
    })
    .catch((error) => {
      preferencesReady = undefined;
      throw error;
    }));
}
export const preferenceStorage = {
  getItem: (key: string) => localStorage.getItem(key),
  setItem(key: string, value: string) {
    if (localStorage.getItem(key) === value) return;
    localStorage.setItem(key, value);
    if (!applyingPreferences && !readOnlyBrowser)
      void import('../api')
        .then(({ api }) => api('preferences', 'PUT', { values: { [key]: value } }))
        .catch(console.error);
  },
  removeItem(key: string) {
    if (localStorage.getItem(key) === null) return;
    localStorage.removeItem(key);
    if (!applyingPreferences && !readOnlyBrowser)
      void import('../api')
        .then(({ api }) => api('preferences', 'PUT', { values: { [key]: null } }))
        .catch(console.error);
  },
};
export function acceptPreferences(values: Record<string, string>, { remote = false }: { remote?: boolean } = {}) {
  applyingPreferences = true;
  try {
    for (const [key, value] of Object.entries(values)) {
      if (remote && readOnlyBrowser && browserLocalPreferences.has(key)) continue;
      if (localStorage.getItem(key) === value) continue;
      localStorage.setItem(key, value);
      preferenceListeners.get(key)?.(value);
    }
  } finally {
    applyingPreferences = false;
  }
}
export function preference<T>(
  key: string,
  fallback: T,
  parse: (raw: string) => T = JSON.parse,
  serialize: (value: T) => string = JSON.stringify,
) {
  let initial = fallback;
  try {
    const raw = localStorage.getItem(key);
    if (raw !== null) initial = parse(raw);
  } catch {}
  const store = createStore(initial);
  let receiving = false;
  store.subscribe(() => {
    if (receiving) return;
    try {
      preferenceStorage.setItem(key, serialize(store.get()));
    } catch {}
  });
  const receive = (raw: string | null) => {
    receiving = true;
    try {
      try {
        store.set(raw === null ? fallback : parse(raw));
      } catch {
        store.set(fallback);
      }
    } finally {
      receiving = false;
    }
  };
  preferenceListeners.set(key, receive);
  window.addEventListener('storage', (event) => {
    if (event.key === key) receive(event.newValue);
  });
  return store;
}

export const notificationsPreference = preference(
  'notifications',
  true,
  (value) => value !== 'off',
  (value) => (value ? 'on' : 'off'),
);

export const maintainerMode = preference(
  'maintainer-mode',
  false,
  (value) => value === 'on',
  (value) => (value ? 'on' : 'off'),
);
