import type { ReactNode } from "react";
import { Frame } from "adg";
import { Switch as KitSwitch } from "@/components/kit";
import { Card } from "../components/card";
import { SingleChoice } from "../components/single-choice";
import { switchForms } from "../fixtures/inputs";
import { example as settingExample } from "../fixtures/settings-controls";
import { AgentDetailView } from "@/components/settings/AgentDetailView";
import {
  AgentInventoryCardView,
  AgentSettingsGridView,
} from "@/components/settings/AgentSettingsGridView";
import { LocaleProvider } from "@/i18n/react";
import { BrandMark } from "../components/brand-mark";
import { IconButton } from "../components/icon-button";
import { Dialog, Panel } from "../components/panel";
import {
  agentCards,
  copy,
  nativeCopy,
  samples,
  uninstalledAgents,
  type AgentCardSample,
} from "../fixtures/agent-settings";

function toCardItem(agent: AgentCardSample) {
  return {
    id: agent.brand,
    title: agent.name,
    icon: <BrandMark brand={agent.brand} size={28} />,
    metaText: agent.meta,
    enabled: agent.enabled,
    quotaText: agent.quotaLabel,
    quotaTone: agent.quotaTone,
    statusText: agent.spec ?? (agent.enabled ? "Ready" : "Disabled"),
  };
}

export function AgentInventoryCard({
  agent = agentCards[0],
}: {
  agent?: AgentCardSample;
}) {
  return (
    <LocaleProvider locale="en">
      <AgentInventoryCardView agent={toCardItem(agent)} />
    </LocaleProvider>
  );
}

export function AgentDispatchSettings() {
  return (
    <SettingsGroup title={copy.text4}>
      <SettingLine title={copy.text5} className="min-h-[54px]! py-[6px]!">
        <SettingsChoices
          label={copy.text6}
          options={samples.sample7}
          width={360}
          dropdown
        />
      </SettingLine>
    </SettingsGroup>
  );
}

export function AgentDetail() {
  return (
    <Dialog headerless>
      <div className="relative">
        <div className="absolute top-0 right-0">
          <IconButton compact icon="x" label={copy.text11} />
        </div>
        <LocaleProvider locale="en">
          <AgentDetailView
            title={copy.text8}
            icon={<BrandMark brand="codex" size={36} />}
            metadataText={copy.text9}
            officialLink="https://github.com/openai/codex"
            dispatchDefaultsSlot={<AgentDispatchSettings />}
          />
        </LocaleProvider>
      </div>
    </Dialog>
  );
}

export function Agents({ workspace = false }: { workspace?: boolean } = {}) {
  return (
    <Panel
      viewportHeight={workspace ? 800 : undefined}
      title={copy.text12}
      actions={<IconButton icon="refresh-cw" label={copy.text13} />}
    >
      <LocaleProvider locale="en">
        <AgentSettingsGridView
          installed={agentCards.map(toCardItem)}
          uninstalled={uninstalledAgents.map((agent) => ({
            id: agent.brand,
            title: agent.name,
            icon: <BrandMark brand={agent.brand} size={20} />,
          }))}
        />
      </LocaleProvider>
    </Panel>
  );
}

export function NativeAgentInfo({
  className: extra = "mt-7",
}: {
  className?: string;
}) {
  return (
    <div
      className={`flex items-start gap-2 rounded-kit-card border border-border bg-surface-subtle px-4 py-3.5 ${extra}`}
    >
      <p className="flex-1 text-small leading-5 text-text-secondary">
        {nativeCopy.text1}
        <br />
        {nativeCopy.text2}
      </p>
      <div className="-mt-1 flex gap-1">
        <IconButton compact icon="refresh-cw" label={nativeCopy.text3} />
        <IconButton compact icon="settings" label={nativeCopy.text4} />
      </div>
    </div>
  );
}

export function Setting({
  title,
  description,
  children,
  width = 300,
  toggle = false,
}: {
  title: ReactNode;
  description?: ReactNode;
  children?: ReactNode;
  width?: number;
  toggle?: boolean;
}) {
  return (
    <div className={`flex w-full items-center justify-between gap-6 px-4 min-h-14 ${description ? "py-[14px]" : "py-[11px]"}`}>
      <div className="flex min-w-0 flex-col gap-1">
        <div className="text-body leading-5 font-medium text-text">{title}</div>
        {description && (
          <div className="text-meta leading-[18px] text-text-secondary whitespace-pre-line">
            {description}
          </div>
        )}
      </div>
      <div className="shrink-0" style={{ width: toggle ? "var(--switch-width)" : width }}>
        {children}
      </div>
    </div>
  );
}
export function SettingsSection({
  title,
  children,
}: {
  title?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <section className="flex flex-col gap-3">
      {title && <h2 className="text-small leading-4 font-[650] text-text-secondary">{title}</h2>}
      <Card className="py-0! gap-0!">{children}</Card>
    </section>
  );
}
export function SettingLine({
  title,
  description,
  children,
  className: extra = "",
}: {
  title: ReactNode;
  description?: readonly string[] | string;
  children?: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={`flex min-h-14 items-center justify-between gap-4 px-4 ${description ? "py-[15px]" : "py-[11px]"} ${extra}`}
    >
      <div className="flex min-w-0 flex-col gap-[6px]">
        <div className="text-body leading-4 font-medium">{title}</div>
        {description && (
          <div className="text-meta leading-[18px] text-text-secondary">
            {typeof description === "string" ? description : description.map((line) => (
              <div>{line}</div>
            ))}
          </div>
        )}
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  );
}

export function SettingsChoices({
  label,
  options,
  value = options[0],
  width = 300,
  dropdown = false,
}: {
  label: string;
  options: string[];
  value?: string;
  width?: number;
  dropdown?: boolean;
}) {
  return (
    <div style={{ width }}>
      <SingleChoice
        label={label}
        value={value}
        options={options.map((text) => ({ value: text, label: text }))}
        fill
        dropdown={dropdown}
      />
    </div>
  );
}
export function SettingsGroup({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <section className="flex flex-col gap-3">
      <h3 className="text-small leading-4 font-[650] text-text-secondary">
        {title}
      </h3>
      <Card className="py-0! gap-0!">{children}</Card>
    </section>
  );
}
export function SettingsToggleRows({ rows }: { rows: { title: string; description: string[] | string; checked: boolean }[] }) {
  return (
    <>
      {rows.map((row) => (
        <SettingLine {...row}>
          <Switch checked={row.checked} label={row.title} />
        </SettingLine>
      ))}
    </>
  );
}

export function Switch({
  checked,
  label,
  disabled = false,
  id,
}: {
  checked: boolean;
  label: string;
  disabled?: boolean;
  id?: string;
}) {
  return (
    <span className="inline-flex shrink-0">
      <KitSwitch
        id={id}
        checked={checked}
        aria-label={label}
        disabled={disabled}
        readOnly
      />
    </span>
  );
}

export default () => [
  <Frame key="agent-inventory-card" name="agent-inventory-card" width={296}>
    <div className="w-full bg-surface-raised">
      <AgentInventoryCard />
    </div>
  </Frame>,
  <Frame
    key="agent-dispatch-settings"
    name="agent-dispatch-settings"
    width={672}
  >
    <div className="w-full bg-surface-raised">
      <AgentDispatchSettings />
    </div>
  </Frame>,
  <Frame key="native-agent-info" name="native-agent-info" width={440}>
    <div className="w-full bg-surface-raised">
      <NativeAgentInfo className="" />
    </div>
  </Frame>,
  <Frame name="setting" width={640}>
    <Setting
      title={settingExample.title}
      description={settingExample.description.map((line) => (
        <div>{line}</div>
      ))}
      toggle
    >
      <Switch checked={false} label={settingExample.title} />
    </Setting>
  </Frame>,
  ...switchForms.map(({ name, ...props }) => (
    <Frame key={name} name={name}>
      <Switch {...props} />
    </Frame>
  )),
];
