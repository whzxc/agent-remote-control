// Why: Vite dead-code-eliminates this import.meta.env.DEV branch and dynamic fixture imports from release builds.
export const scenarioName =
  import.meta.env.DEV && typeof location !== 'undefined' ? new URLSearchParams(location.search).get('scenario') : null;
