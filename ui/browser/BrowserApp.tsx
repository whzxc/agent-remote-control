import { useEffect, useState } from 'react';
import { Check, Monitor, Moon, Sun, type LucideIcon } from 'lucide-react';
import ConnectionOverview from '../components/ConnectionOverview';
import Onboarding from '../components/Onboarding';
import { Button, IconButton } from '../components/kit/button';
import { Popover, PopoverPopup, PopoverPrimitive } from '../components/kit/popover';
import { HintTooltip } from '../components/kit/tooltip';
import { cn } from '../components/kit/utils';
import { startConnector } from '../state/connector';
import { startAgents } from '../state/agents';
import { startAgentActivity } from '../state/activity';
import { startSubscriptions } from '../state/subscriptions';
import { startTasks } from '../state/tasks';
import { onboarding } from '../state/onboarding';
import { layers as layerStore } from '../state/layers';
import { scenarioName } from '../scenarioMode';
import { locale, t } from '../i18n';
import { theme, type Theme } from '../theme';
import './BrowserApp.css';

const THEME_OPTIONS: readonly { value: Theme; labelKey: 'system' | 'light' | 'dark'; icon: LucideIcon }[] = [
  { value: 'system', labelKey: 'system', icon: Monitor },
  { value: 'light', labelKey: 'light', icon: Sun },
  { value: 'dark', labelKey: 'dark', icon: Moon },
];

function BrowserThemeSwitcher({ blocked }: { blocked: boolean }) {
  const preference = theme.use();
  const [open, setOpen] = useState(false);
  const current = THEME_OPTIONS.find((option) => option.value === preference) ?? THEME_OPTIONS[0];

  useEffect(() => {
    if (open && blocked) setOpen(false);
  }, [open, blocked]);

  return (
    <div
      className="browser-theme-control"
      data-layer-switcher
      inert={blocked || undefined}
      aria-hidden={blocked || undefined}
    >
      <Popover
        open={open}
        onOpenChange={(next, details) => {
          if (!next && details.reason === 'escape-key') {
            details.event.stopPropagation();
          }
          setOpen(next);
        }}
      >
        <HintTooltip text={`${t('settings.theme')} · ${t(current.labelKey)}`} side="left" hoverOnly>
          <PopoverPrimitive.Trigger
            render={
              <IconButton
                icon={current.icon}
                label={t('settings.theme')}
                variant="outline"
                data-browser-theme-trigger
                className="size-(--dock-button-size) border-border bg-surface-raised text-text-secondary shadow-sm hover:bg-surface-subtle hover:text-foreground data-popup-open:bg-surface-subtle data-popup-open:text-foreground dark:border-border-strong dark:hover:bg-surface-sunken dark:data-popup-open:bg-surface-sunken"
              />
            }
          />
        </HintTooltip>
        <PopoverPopup
          align="end"
          side="bottom"
          sideOffset={6}
          aria-label={t('settings.theme')}
          finalFocus={blocked ? false : undefined}
          className="min-w-36 p-1"
        >
          <div className="flex flex-col gap-0.5" role="group" aria-label={t('settings.theme')}>
            {THEME_OPTIONS.map(({ value, labelKey, icon: OptionIcon }) => {
              const active = preference === value;
              return (
                <Button
                  key={value}
                  variant="ghost"
                  aria-pressed={active}
                  data-state={active ? 'checked' : 'unchecked'}
                  className={cn(
                    'w-full justify-start gap-2 rounded-badge px-2.5 font-medium dark:hover:bg-surface-sunken/70',
                    active && 'bg-surface-subtle font-semibold text-foreground dark:bg-surface-sunken',
                  )}
                  onClick={() => {
                    theme.set(value);
                    setOpen(false);
                  }}
                >
                  <OptionIcon
                    size={14}
                    strokeWidth={1.75}
                    absoluteStrokeWidth
                    aria-hidden="true"
                    className="size-3.5"
                  />
                  <span className="flex-1 text-left">{t(labelKey)}</span>
                  {active && (
                    <Check
                      size={14}
                      strokeWidth={2}
                      absoluteStrokeWidth
                      aria-hidden="true"
                      className="size-3.5 text-accent-text"
                    />
                  )}
                </Button>
              );
            })}
          </div>
        </PopoverPopup>
      </Popover>
    </div>
  );
}

export default function BrowserApp() {
  locale.use();
  const flow = onboarding.use();
  const layers = layerStore.use();
  const blocked = layers.some((layer) => layer.kind === 'dialog') || flow?.step === 'welcome';
  useEffect(() => {
    if (scenarioName) return;
    const stops = [startConnector(), startAgents(), startAgentActivity(), startSubscriptions(), startTasks()];
    return () => stops.forEach((stop) => stop());
  }, []);
  return (
    <div className="app-scene">
      <BrowserThemeSwitcher blocked={blocked} />
      <main tabIndex={-1} className="home-workspace">
        <ConnectionOverview />
      </main>
      {flow && <Onboarding />}
    </div>
  );
}
