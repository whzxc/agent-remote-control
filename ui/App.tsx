import { NavCapsule } from './components/navigation/NavCapsule';
import { oauthApproval, requestExternalNavigation } from './state/externalNavigation';
import { observeDevices } from './devices/state';
import McpHub from './mcp/McpHub';
import { mcpHubEnabled } from './mcp/state';
import CoordinationCenter, { centerReturn } from './coordination/CoordinationCenter';
import { boardFocus, boardOpen, useBoardObservation } from './coordination/state';
import { ingressPanel } from './state/overviewPanels';
import { HomepageDisplay } from './display/Studio';
import { ArrowLeft } from 'lucide-react';
import { scenarioName } from './scenarioMode';
import { captureRequest, type PanelRequest } from './acceptance';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Settings, X, ShieldAlert, ShieldCheck, RefreshCw, Users, Cloud, Plug } from 'lucide-react';
import { t, locale } from './i18n';
import { copyText, isDesktop } from './platform';
import { connector, dismissFeedback, notify, startConnector } from './state/connector';
import { startAgents } from './state/agents';
import { startSubscriptions } from './state/subscriptions';
import { startAgentActivity } from './state/activity';
import { startTasks } from './state/tasks';
import { startUpdateChecks, updates, checkUpdate, showUpdate, updateVisible } from './state/updates';
import { onboarding, connectionSetup, connectionSwitch } from './state/onboarding';
import { navigation, openConnections, type Page } from './state/navigation';
import { layers as layerStore } from './state/layers';
import { displayMessage } from './messages';
import OAuthApproval from './components/OAuthApproval';
import ConnectionOverview from './components/ConnectionOverview';
import SettingsPage from './components/SettingsPage';
import PlatformsPage from './components/PlatformsPage';
import Onboarding from './components/Onboarding';
import AddConnection from './components/AddConnection';
import { usePrivacy } from './state/privacy';
import { UpdateDock } from './components/AppUpdate';
import { Button, Icon, IconButton, Notice, Panel } from './components/ui';
import { api } from './api';
import PermissionsPage from './components/PermissionsPage';
import RelayHosting from './components/RelayHosting';
import { relayHostingEnabled } from './state/relay';
import { permissions, permissionsReady, refreshPermissions, startPermissions } from './state/permissions';
import TuningControls from './topology/TuningControls';
export default function App() {
  locale.use();
  useEffect(observeDevices, []);
  const hosting = relayHostingEnabled.use(),
    mcp = mcpHubEnabled.use();
  const privateMode = usePrivacy();
  useLayoutEffect(() => {
    document.documentElement.dataset.privacy = String(privateMode);
  }, [privateMode]);
  const nav = navigation.use();
  const bulletinOpen = boardOpen.use();
  const returning = centerReturn.use(),
    connectionSelection = ingressPanel.use();
  const updatePanelOpen = updates.use().panelOpen;
  const returnOpened = useRef(false);
  useLayoutEffect(() => {
    if (!returning) {
      returnOpened.current = false;
      return;
    }
    const opened = returning.kind === 'connection' ? !!connectionSelection : updatePanelOpen;
    if (opened) {
      returnOpened.current = true;
      return;
    }
    if (!returnOpened.current) return;
    const focusId = returning.focusId;
    centerReturn.set(undefined);
    boardFocus.set(focusId);
    boardOpen.set(true);
  }, [returning, connectionSelection, updatePanelOpen]);
  const oauthRequest = oauthApproval.use(),
    setOauthRequest = oauthApproval.set;
  const { feedback, status } = connector.use();
  updates.use();
  const permissionState = permissions.use();
  const ready = !!status && permissionsReady(status.ingresses);
  useEffect(() => {
    void refreshPermissions().catch(() => {});
  }, [JSON.stringify(status?.ingresses?.map((ingress) => [ingress.enabled, ingress.toolPolicy]))]);

  const [page, setPage] = useState<Page>(() => {
    const saved = localStorage.getItem('arc-page');
    return [
      'overview',
      'settings',
      'accounts',
      'permissions',
      ...(hosting ? ['relay-hosting'] : []),
      ...(mcp ? ['mcp-hub'] : []),
    ].includes(saved ?? '')
      ? (saved as Page)
      : 'overview';
  });
  const [sheetWide, setSheetWide] = useState(false);
  const flow = onboarding.use(),
    newConnection = connectionSetup.use();
  const welcome = flow?.step === 'welcome' && page === 'overview';
  const layers = layerStore.use();
  const modalOpen = layers.some((layer) => layer.kind === 'dialog');
  useBoardObservation(page === 'overview' && (!modalOpen || bulletinOpen));
  useEffect(() => {
    localStorage.setItem('arc-page', page);
  }, [page]);
  useLayoutEffect(() => {
    if ((page === 'relay-hosting' && !hosting) || (page === 'mcp-hub' && !mcp)) {
      setPage('overview');
      requestAnimationFrame(() =>
        document.querySelector<HTMLElement>('[data-page="settings"]')?.focus({ preventScroll: true }),
      );
    }
  }, [hosting, mcp, page]);
  useEffect(() => {
    if (!isDesktop) return;
    const timer = setInterval(() => {
      if (
        connector.get().feedback.some((item) => item.errorSource) ||
        document.querySelector('[role="dialog"], [role="alertdialog"], form') ||
        updates.get().phase !== 'idle' ||
        updates.get().panelOpen ||
        updateVisible()
      )
        return;
      void import('./nativeBridge').then(({ invoke }) => invoke('release_main_window')).catch(() => {});
    }, 30000);
    return () => clearInterval(timer);
  }, []);
  useEffect(() => {
    if (!nav.page) return;
    navigate(nav.page);
    navigation.set((old) => ({ ...old, page: undefined }));
  }, [nav.page]);

  function navigate(next: Page) {
    if ((next === 'relay-hosting' && !relayHostingEnabled.get()) || (next === 'mcp-hub' && !mcpHubEnabled.get()))
      return;
    setPage(next);
  }
  useEffect(() => {
    if (scenarioName) return;
    const stops = [
      startConnector(),
      startPermissions(),
      startSubscriptions(),
      startAgentActivity(),
      startAgents(),
      startTasks(),
      startUpdateChecks(),
    ];
    return () => stops.forEach((stop) => stop());
  }, []);
  useEffect(() => {
    if (!isDesktop) return;
    let stopped = false;
    const stops: (() => void)[] = [];
    void import('./nativeBridge').then(async ({ listen }) => {
      const external =
        <T,>(title: string, action: (event: { payload: T }) => void) =>
        (event: { payload: T }) =>
          requestExternalNavigation(title, () => action(event));
      const listeners = await Promise.all([
        listen<{ id: string; panel?: PanelRequest }>('acceptance:snapshot', (e) => {
          void captureRequest(e.payload, () => navigate('overview'));
        }),
        listen<string>(
          'oauth:open',
          external(t('connect.approveTitle'), (e: { payload: string }) => setOauthRequest({ id: e.payload })),
        ),
        listen<{ id: string; field: string }>(
          'ingress:edit',
          external(t('connections.title'), (e: { payload: { id: string; field: string } }) => {
            navigation.set((old) => ({ ...old, ingressEdit: e.payload }));
            navigate('overview');
          }),
        ),
        listen('permissions:open', () => requestExternalNavigation(t('permissions'), () => navigate('permissions'))),
        listen('codex:login', () => {
          void api('codex/login', 'POST').catch((e: Error) => notify(e.message, { errorSource: 'codex-login' }));
        }),
        listen('updates:check', () => {
          requestExternalNavigation(t('updates'), showUpdate);
          void checkUpdate();
        }),
        listen<string>('navigate', (e) =>
          requestExternalNavigation(
            t(e.payload === 'remote' ? 'connections.title' : e.payload === 'accounts' ? 'platforms.title' : e.payload),
            () => {
              if (e.payload === 'remote') {
                openConnections();
                return;
              }
              if (['tasks', 'logs'].includes(e.payload)) {
                navigate('overview');
                return;
              }
              if (['overview', 'settings', 'accounts', 'permissions', 'relay-hosting'].includes(e.payload))
                navigate(e.payload as Page);
            },
          ),
        ),
        listen<string>(
          'subscriptions:open',
          external(t('platforms.title'), (e: { payload: string }) => {
            navigation.set((old) => ({ ...old, providerId: e.payload }));
            navigate('overview');
          }),
        ),
        listen<string>('connection-error', (e) => notify(e.payload, { errorSource: 'connection-error' })),
      ]);
      if (stopped) listeners.forEach((stop) => stop());
      else {
        stops.push(...listeners);
        const { invoke } = await import('./nativeBridge');
        await invoke('main_window_ready');
      }
    });
    return () => {
      stopped = true;
      stops.forEach((stop) => stop());
    };
  }, []);
  useEffect(() => {
    const handle = (event: Event) => {
      const url = new URL((event as CustomEvent<string>).detail);
      requestExternalNavigation(
        t(
          url.hostname === 'oauth'
            ? 'connect.approveTitle'
            : url.hostname === 'remote' || url.hostname === 'ingress'
              ? 'connections.title'
              : url.hostname === 'accounts'
                ? 'platforms.title'
                : url.hostname,
        ),
        () => {
          if (url.hostname === 'ingress') {
            navigation.set((old) => ({
              ...old,
              ingressEdit: { id: url.searchParams.get('id') ?? '', field: url.searchParams.get('field') ?? '' },
            }));
            navigate('overview');
          } else if (url.hostname === 'oauth') setOauthRequest({ id: url.searchParams.get('request') ?? '' });
          else if (url.hostname === 'permissions') navigate('permissions');
          else if (url.hostname === 'remote') openConnections();
          else if (url.hostname === 'accounts') navigate('accounts');
          else if (url.hostname === 'settings') navigate('settings');
          else if (
            url.hostname === 'setup' &&
            ['claude-login', 'cloudflare-login'].includes(url.searchParams.get('target') ?? '')
          ) {
            void api('setup/apply', 'POST', {
              stepId: url.searchParams.get('target') === 'claude-login' ? 'claude-code-ready' : 'cloudflare-login',
              input: {},
            }).catch((e: Error) => notify(e.message, { errorSource: `setup:${url.searchParams.get('target')}` }));
          } else if (url.hostname === 'setup' && url.searchParams.get('target') === 'codex-login') {
            void api('codex/login', 'POST').catch((e: Error) => notify(e.message, { errorSource: 'codex-login' }));
          }
        },
      );
    };
    window.addEventListener('arc:open-url', handle);
    return () => window.removeEventListener('arc:open-url', handle);
  }, []);
  const pages = [
    { id: 'settings' as const, label: t('settings'), icon: Settings },
    { id: 'accounts' as const, label: t('platforms.title'), icon: Users },
    { id: 'permissions' as const, label: t('permissionsTitle'), icon: ready ? ShieldCheck : ShieldAlert },
    ...(hosting ? [{ id: 'relay-hosting' as const, label: t('hosting.feature'), icon: Cloud }] : []),
    ...(mcp ? [{ id: 'mcp-hub' as const, label: t('mcp.title'), icon: Plug }] : []),
  ];
  return (
    <div
      role="region"
      aria-label="ARC homepage"
      className={`app-scene ${isDesktop ? 'desktop' : ''} ${isDesktop && navigator.platform.toLowerCase().includes('mac') ? 'mac' : ''}`}
    >
      <HomepageDisplay headerVisible={page === 'overview' && !welcome && !modalOpen} />
      {isDesktop && <div className="window-drag-strip" />}
      <main tabIndex={-1} className="home-workspace" inert={page !== 'overview' || modalOpen}>
        <ConnectionOverview visible={page === 'overview'} />
      </main>
      {page !== 'overview' &&
        (page === 'mcp-hub' ? (
          <McpHub
            expanded={sheetWide}
            onToggleWidth={() => setSheetWide(!sheetWide)}
            onClose={() => setPage('overview')}
          />
        ) : page === 'relay-hosting' ? (
          <RelayHosting
            expanded={sheetWide}
            onToggleWidth={() => setSheetWide(!sheetWide)}
            onClose={() => setPage('overview')}
          />
        ) : (
          <Panel
            key={page}
            role="region"
            title={
              <>
                {pages.find((item) => item.id === page)?.label}
                {page === 'settings' && nav.settingsExperimental && (
                  <>
                    <span aria-hidden="true"> / </span>
                    {t('topology.experimental')}
                  </>
                )}
              </>
            }
            expanded={sheetWide}
            onToggleWidth={() => setSheetWide(!sheetWide)}
            onClose={() => setPage('overview')}
            returnFocus={`[data-page="${page}"]`}
            viewKey={page === 'settings' && nav.settingsExperimental ? 'experimental' : page}
            leading={
              page === 'settings' && nav.settingsExperimental ? (
                <IconButton
                  icon={ArrowLeft}
                  label={t('back')}
                  onClick={() => navigation.set((old) => ({ ...old, settingsExperimental: undefined }))}
                />
              ) : undefined
            }
            onEscapeKeyDown={(event) => {
              if (page === 'settings' && nav.settingsExperimental) {
                event.preventDefault();
                navigation.set((old) => ({ ...old, settingsExperimental: undefined }));
              }
            }}
            actions={
              page === 'permissions' ? (
                <IconButton
                  icon={RefreshCw}
                  label={t('permissionsRefresh')}
                  busy={permissionState.loading}
                  onClick={() =>
                    void refreshPermissions().catch((error) =>
                      notify(String(error), { errorSource: 'permissions-refresh' }),
                    )
                  }
                />
              ) : undefined
            }
          >
            <div className={`workspace ${page === 'accounts' ? 'accounts-workspace-container' : ''}`}>
              {page === 'permissions' ? (
                <PermissionsPage />
              ) : page === 'accounts' ? (
                <PlatformsPage />
              ) : (
                <SettingsPage />
              )}
            </div>
          </Panel>
        ))}
      <NavCapsule
        activeKey={modalOpen ? '' : page === 'overview' ? undefined : page}
        data-workspace-switcher
        style={{ zIndex: layerStore.stack().switcher }}
        inert={welcome || modalOpen}
        aria-hidden={welcome || undefined}
        hidden={welcome}
        aria-label={t('mainNavigation')}
      >
        {pages.map((item) => (
          <button
            key={item.id}
            data-panel-anchor
            data-page={item.id}
            data-hover-target={item.id}
            aria-label={item.label}
            aria-pressed={page === item.id}
            onClick={() =>
              layerStore.switchPanel(() => navigate(page === item.id ? 'overview' : item.id), page === item.id)
            }
          >
            <Icon icon={item.icon} size={20} />
          </button>
        ))}
        <TuningControls available={page === 'overview' && !welcome && !modalOpen} />
        <UpdateDock />
      </NavCapsule>
      {!!feedback.length && (
        <div className="app-feedback" data-global-feedback>
          {feedback.map((notice) => (
            <Notice
              key={notice.errorSource ?? 'message'}
              elevated
              tone={notice.errorSource ? 'danger' : 'success'}
              action={
                <>
                  {notice.copy && (
                    <Button
                      onClick={() =>
                        void copyText(notice.copy!).catch(() =>
                          notify(t('connect.actionFailed'), { errorSource: 'clipboard' }),
                        )
                      }
                    >
                      {t('copy')}
                    </Button>
                  )}
                  <IconButton icon={X} label={t('dismissMessage')} onClick={() => dismissFeedback(notice)} />
                </>
              }
            >
              {displayMessage(notice.text)}
            </Notice>
          ))}
        </div>
      )}
      {flow && <Onboarding returnFocus={page === 'accounts' ? '[data-platform-add]' : undefined} />}
      {newConnection && (
        <AddConnection
          options={newConnection}
          onClose={() => connectionSetup.set(undefined)}
          onAdded={(id) => {
            if (newConnection.forSwitch) connectionSwitch.set((old) => old && { ...old, ingressId: id });
            if (newConnection.forSource)
              onboarding.set((old) =>
                old &&
                (old.step === 'connection' || (old.step === 'product' && old.fixedConnection && old.ingressId === id))
                  ? {
                      ...old,
                      step: 'address',
                      ingressId: id,
                      baseline: (connector.get().status?.ingresses.find((i) => i.id === id)?.oauth?.pending ?? []).map(
                        (p) => p.id,
                      ),
                    }
                  : old,
              );
            if (!newConnection.forSource && !newConnection.forSwitch)
              navigation.set((old) => ({ ...old, page: 'overview', connectionsOpen: true, remoteConnectionId: id }));
            connectionSetup.set(undefined);
          }}
        />
      )}
      {bulletinOpen && <CoordinationCenter />}
      <OAuthApproval
        inlineEnabled={page === 'overview'}
        requested={oauthRequest}
        onClose={() => setOauthRequest(undefined)}
      />
    </div>
  );
}
