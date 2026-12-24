// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Daily brief: the person's morning brief (`builtin://daily-brief`)
 * on or off, when it arrives, which model writes it, and which sources it
 * reads, with each source's connection and a Connect beside it.
 *
 * Everything here is one schedule trigger of the person's own (lib/dailyBrief.ts):
 * turning it on creates it (or resumes it), off pauses it (SetTriggerEnabled),
 * and the time, model and sources are its definition (UpdateTrigger). Before
 * there is one, the choices are a draft that turning it on creates the trigger
 * with. Every brief bills the person's own account like any chat. The workflow
 * itself, to edit or fork, is the workflow editor's.
 */

import { useMemo, useState } from "react";

import { useAllConnections, useIntegrations, type Integration } from "@/hooks/connection-queries";
import { useProjects } from "@/hooks/project-queries";
import { definitionFromTrigger, triggerErrorMessage, triggerSchedule, type TriggerDefinitionInput } from "@/hooks/trigger-model";
import { useCreateTrigger, useSetTriggerEnabled, useTriggers, useUpdateTrigger } from "@/hooks/trigger-queries";
import {
  BRIEF_MODEL_TAGS,
  BRIEF_SECTIONS,
  BRIEF_WORKFLOW,
  briefConnectionState,
  briefModelOf,
  briefSectionsOf,
  briefTimeOf,
  defaultBriefTime,
  findBriefTrigger,
  isBriefTrigger,
  newBriefDefinition,
  withBriefModel,
  withBriefSections,
  withBriefTime,
  type BriefModel,
  type BriefSectionId,
  type BriefTime,
} from "@/lib/dailyBrief";
import { settingsPath, workflowBuilderPath } from "@/lib/paths";
import { workflowPageHref } from "@/lib/workflowsArea";
import { useProjectStore } from "@/store/projectStore";
import { useModels } from "@/store/globalDataStore";
import Button from "../forge-ui/button";
import Combobox, { type ComboboxOption } from "../forge-ui/combobox";
import ToggleSwitch from "../forge-ui/toggle_switch";
import { zoneOptions } from "../Automations/dialog/schedulePreview";
import { modelComboboxOption } from "../Chat/ModelSelector";
import { ConnectIntegrationDialog, type ConnectIntegrationTarget } from "../workflow/connections/ConnectIntegrationDialog";
import { useWorkflowDefinition } from "../workflow/useWorkflowDefinition";
import { SettingsPageHeader } from "./SettingsPageHeader";
import { settingSelectClass } from "./settingsControls";

const TAG_LABELS: Record<(typeof BRIEF_MODEL_TAGS)[number], string> = {
  powerful: "Powerful",
  flagship: "Flagship (default)",
  moderate: "Moderate",
  fast: "Fast",
  cheap: "Cheap",
};

/** A combobox value for a model selector: `tag:<tag>` or the model id. */
function modelOptionValue(model: BriefModel): string {
  return "tags" in model ? `tag:${model.tags[0]}` : model.id;
}

function modelFromOptionValue(value: string): BriefModel {
  return value.startsWith("tag:") ? { tags: [value.slice(4)] } : { id: value };
}

/** What each source's and delivery's integration is called before the catalog loads. */
const INTEGRATION_NAMES: Record<string, string> = {
  github: "GitHub",
  gmail: "Gmail",
  google_calendar: "Google Calendar",
  reliant_cloud: "Reliant Cloud",
  slack: "Slack",
};

function connectTarget(integrations: readonly Integration[] | undefined, integrationId: string): ConnectIntegrationTarget {
  const integration = integrations?.find((i) => i.id === integrationId);
  return integration
    ? {
        integrationId,
        displayName: integration.displayName,
        connection: { methods: integration.methods, params: integration.params, requiresAllowedHosts: integration.requiresAllowedHosts },
      }
    : { ref: integrationId, integrationId, displayName: INTEGRATION_NAMES[integrationId] ?? integrationId };
}

export function DailyBriefSettings() {
  const triggers = useTriggers();
  const trigger = findBriefTrigger(triggers.data);
  const enabledBriefs = (triggers.data ?? []).filter((t) => isBriefTrigger(t) && t.enabled);
  const currentProjectId = useProjectStore((state) => state.currentProject?.id);
  const { projects, isLoading: projectsLoading } = useProjects();
  const projectId = trigger?.projectId ?? currentProjectId ?? projects[0]?.id;

  const create = useCreateTrigger();
  const update = useUpdateTrigger();
  const setEnabled = useSetTriggerEnabled();
  const [error, setError] = useState<string | null>(null);

  // Before a trigger exists, the choices are a draft; turning it on creates the trigger with them.
  const [draftTime, setDraftTime] = useState<BriefTime>(() => defaultBriefTime());
  const [draftParams, setDraftParams] = useState<Record<string, unknown>>({});

  const schedule = trigger ? triggerSchedule(trigger) : undefined;
  const storedTime = trigger ? briefTimeOf(schedule) : undefined;
  const time = trigger ? storedTime : draftTime;
  // An activation's schedule is its workflow's; a schedule edited in Automations into something this card can't say stays as it is.
  const timeEditable = !trigger || (trigger.source.kind === "schedule" && !!storedTime);
  const params = trigger ? trigger.params : draftParams;
  const model = briefModelOf(params);
  const sections = briefSectionsOf(params);

  const busy = create.isPending || update.isPending || setEnabled.isPending;

  const save = async (change: (definition: TriggerDefinitionInput) => TriggerDefinitionInput) => {
    if (!trigger) return;
    setError(null);
    try {
      await update.mutateAsync({ id: trigger.id, input: change(definitionFromTrigger(trigger)) });
    } catch (err) {
      setError(triggerErrorMessage(err));
    }
  };

  const toggle = async (on: boolean) => {
    setError(null);
    if (!on || trigger) {
      const targets = on && trigger ? [trigger] : enabledBriefs;
      for (const target of targets) {
        setEnabled.mutate({ id: target.id, enabled: on }, { onError: (err) => setError(triggerErrorMessage(err)) });
      }
      return;
    }
    if (!on || !projectId) return;
    try {
      await create.mutateAsync(newBriefDefinition({ projectId, time: draftTime, params: draftParams }));
    } catch (err) {
      setError(triggerErrorMessage(err));
    }
  };

  const changeTime = (next: BriefTime) => {
    if (!trigger) setDraftTime(next);
    else void save((definition) => withBriefTime(definition, next));
  };

  const changeParams = (next: (params: Record<string, unknown>) => Record<string, unknown>) => {
    if (!trigger) setDraftParams(next);
    else void save((definition) => ({ ...definition, params: next(definition.params) }));
  };

  const workflowRef = trigger?.workflow || BRIEF_WORKFLOW;

  return (
    <div className="space-y-8">
      <SettingsPageHeader
        title="Daily brief"
        description="One message each morning with what needs you: failed and waiting runs, your forge projects' errors and alerts, your pull requests, unread email and today's calendar. Reply in it to ask about an item or start a fix. Each brief bills your account like any chat."
      />

      <section className="space-y-3 rounded-lg border border-border bg-card px-4 py-4">
        <ToggleSwitch
          checked={enabledBriefs.length > 0}
          onChange={(on) => void toggle(on)}
          disabled={busy || triggers.isLoading || (!trigger && !projectId)}
          label="Send me a daily brief"
          description={
            enabledBriefs.length > 0
              ? trigger?.enabled && trigger.nextFireAt
                ? `Next brief ${new Date(trigger.nextFireAt).toLocaleString()}`
                : "On: your brief runs on its schedule."
              : "Off: no brief is written and nothing is billed."
          }
        />
        {!trigger && !projectId && !projectsLoading && !triggers.isLoading && (
          <p className="text-xs text-muted-foreground">
            The brief runs in one of your projects. <a href={settingsPath("projects")} className="font-medium text-primary-ink hover:underline">Add a project</a> first.
          </p>
        )}
      </section>

      <section className="space-y-3">
        <h3 className="text-sm font-semibold">When</h3>
        {time && timeEditable ? (
          <BriefTimeFields value={time} onChange={changeTime} disabled={busy} />
        ) : (
          <p className="text-sm text-muted-foreground">
            {trigger?.source.kind === "activation"
              ? "This brief runs on the workflow's own schedule (weekdays, 08:00 UTC)."
              : "This brief's schedule was changed in Automations."}{" "}
            <a href={workflowPageHref(workflowRef, trigger?.projectId, { triggerId: trigger?.id })} className="font-medium text-primary-ink hover:underline">
              Change it there
            </a>
          </p>
        )}
      </section>

      <section className="space-y-3">
        <div>
          <h3 className="text-sm font-semibold">Model</h3>
          <p className="text-xs text-muted-foreground">The one model call that writes the brief from what was gathered. It has no tools.</p>
        </div>
        <BriefModelPicker value={model} onChange={(next) => changeParams((p) => withBriefModel(p, next))} disabled={busy} />
      </section>

      <BriefSources
        sections={sections}
        onChange={(next) => changeParams((p) => withBriefSections(p, next))}
        disabled={busy}
      />

      <BriefDelivery
        key={trigger?.id ?? "draft"}
        projectId={projectId}
        workflowRef={workflowRef}
        params={params}
        onChange={changeParams}
        disabled={busy}
      />

      <section className="space-y-2">
        <h3 className="text-sm font-semibold">Workflow</h3>
        <p className="text-xs text-muted-foreground">
          The brief is a workflow you can read, edit or fork. A fork runs once this brief's automation points at it.
        </p>
        <div className="flex flex-wrap gap-4 text-sm">
          <a href={workflowBuilderPath(workflowRef)} className="font-medium text-primary-ink hover:underline">
            Edit or fork the workflow
          </a>
          <a href={workflowPageHref(workflowRef, projectId)} className="font-medium text-primary-ink hover:underline">
            Past briefs
          </a>
        </div>
      </section>

      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}

/**
 * Slack DM delivery, when the workflow declares it (its `deliver_slack` and
 * `slack_email` inputs): read from the definition, so a workflow without them
 * shows nothing here. The chat and the Inbox notice always happen.
 */
function BriefDelivery({
  projectId,
  workflowRef,
  params,
  onChange,
  disabled,
}: {
  projectId: string | undefined;
  workflowRef: string;
  params: Record<string, unknown>;
  onChange: (next: (params: Record<string, unknown>) => Record<string, unknown>) => void;
  disabled?: boolean;
}) {
  const { workflowDef } = useWorkflowDefinition(projectId, workflowRef);
  const inputs = (workflowDef?.inputs ?? {}) as Record<string, unknown>;
  const connections = useAllConnections();
  const integrations = useIntegrations();
  const [connecting, setConnecting] = useState<ConnectIntegrationTarget | null>(null);
  const stored = typeof params.slack_email === "string" ? params.slack_email : "";
  const [email, setEmail] = useState(stored);
  const [shown, setShown] = useState(stored);
  if (shown !== stored) {
    setShown(stored);
    if (email === shown) setEmail(stored);
  }
  if (!inputs.deliver_slack) return null;

  const on = params.deliver_slack === true;
  const state = briefConnectionState(connections.data ?? [], "slack");
  return (
    <section className="space-y-3">
      <div>
        <h3 className="text-sm font-semibold">Delivery</h3>
        <p className="text-xs text-muted-foreground">Every brief is a chat with an Inbox notice. Slack gets its headline, three titles and a link.</p>
      </div>
      <div className="space-y-3 rounded-lg border border-border bg-card px-4 py-3" data-testid="brief-delivery-slack">
        <div className="flex items-center justify-between gap-4">
          <ToggleSwitch
            checked={on}
            disabled={disabled}
            onChange={(next) => onChange((p) => ({ ...p, deliver_slack: next }))}
            label="Also DM me in Slack"
          />
          {state === "connected" ? (
            <span className="shrink-0 text-xs text-muted-foreground">Connected</span>
          ) : connections.isLoading ? null : (
            <Button variant="outline" size="sm" onClick={() => setConnecting(connectTarget(integrations.data, "slack"))} aria-label="Connect Slack">
              {state === "reauth" ? "Reconnect" : "Connect"}
            </Button>
          )}
        </div>
        {on && inputs.slack_email !== undefined && (
          <label className="block space-y-1 text-sm">
            <span className="block font-medium">Your email in Slack</span>
            <input
              type="email"
              value={email}
              disabled={disabled}
              onChange={(e) => setEmail(e.target.value)}
              onBlur={() => email.trim() !== stored && onChange((p) => ({ ...p, slack_email: email.trim() }))}
              className={settingSelectClass}
            />
          </label>
        )}
      </div>
      <ConnectIntegrationDialog target={connecting} onClose={() => setConnecting(null)} onConnected={() => setConnecting(null)} />
    </section>
  );
}

function BriefTimeFields({ value, onChange, disabled }: { value: BriefTime; onChange: (next: BriefTime) => void; disabled?: boolean }) {
  // The time is saved when the field is left, not on every keystroke of a half-typed time.
  const [time, setTime] = useState(value.time);
  const [shown, setShown] = useState(value.time);
  if (shown !== value.time) {
    setShown(value.time);
    setTime(value.time);
  }
  const zones = useMemo<ComboboxOption[]>(() => {
    const options = zoneOptions().map((z) => ({ value: z.zone, label: z.label, keywords: [z.zone] }));
    return options.some((o) => o.value === value.timezone) ? options : [{ value: value.timezone, label: value.timezone }, ...options];
  }, [value.timezone]);
  return (
    <div className="grid gap-3 sm:grid-cols-3">
      <label className="space-y-1 text-sm">
        <span className="block font-medium">Time</span>
        <input
          type="time"
          value={time}
          disabled={disabled}
          onChange={(e) => setTime(e.target.value)}
          onBlur={() => time && time !== value.time && onChange({ ...value, time })}
          className={settingSelectClass}
        />
      </label>
      <label className="space-y-1 text-sm">
        <span className="block font-medium">Days</span>
        <select
          value={value.days}
          disabled={disabled}
          onChange={(e) => onChange({ ...value, days: e.target.value === "daily" ? "daily" : "weekdays" })}
          className={settingSelectClass}
        >
          <option value="weekdays">Weekdays</option>
          <option value="daily">Every day</option>
        </select>
      </label>
      <div className="space-y-1 text-sm">
        <span className="block font-medium">Time zone</span>
        <Combobox
          aria-label="Time zone"
          options={zones}
          value={value.timezone}
          onChange={(zone) => zone && onChange({ ...value, timezone: zone })}
          searchPlaceholder="Search time zones"
          disabled={disabled}
        />
      </div>
    </div>
  );
}

export function BriefModelPicker({ value, onChange, disabled }: { value: BriefModel; onChange: (next: BriefModel) => void; disabled?: boolean }) {
  const { models, loading } = useModels();
  const options = useMemo<ComboboxOption[]>(
    () => [
      ...BRIEF_MODEL_TAGS.map((tag) => ({ value: `tag:${tag}`, label: TAG_LABELS[tag], group: "Tier", keywords: [tag] })),
      ...models.map((m) => ({ ...modelComboboxOption(m), group: "Model" })),
    ],
    [models],
  );
  const current = modelOptionValue(value);
  // A selector may name the bare model id where the catalog lists "id@driver".
  const selected = options.find((o) => o.value === current)?.value ?? options.find((o) => o.value.split("@")[0] === current)?.value ?? null;
  return (
    <Combobox
      aria-label="Brief model"
      options={options}
      value={selected}
      onChange={(next) => next && onChange(modelFromOptionValue(next))}
      loading={loading}
      placeholder={"id" in value ? value.id : undefined}
      searchPlaceholder="Search models"
      disabled={disabled}
      className="max-w-sm"
    />
  );
}

function BriefSources({
  sections,
  onChange,
  disabled,
}: {
  sections: readonly BriefSectionId[];
  onChange: (next: BriefSectionId[]) => void;
  disabled?: boolean;
}) {
  const connections = useAllConnections();
  const integrations = useIntegrations();
  const [connecting, setConnecting] = useState<ConnectIntegrationTarget | null>(null);

  return (
    <section className="space-y-3">
      <div>
        <h3 className="text-sm font-semibold">Sources</h3>
        <p className="text-xs text-muted-foreground">
          What the brief reads. A source that is on but not connected is one line in the brief, never a failed run.
        </p>
      </div>
      <ul className="divide-y divide-border rounded-lg border border-border bg-card">
        {BRIEF_SECTIONS.map((section) => {
          const on = sections.includes(section.id);
          const state = section.integration
            ? briefConnectionState(
                connections.data ?? [],
                section.integration,
                integrations.data?.find((i) => i.id === section.integration),
              )
            : "connected";
          return (
            <li key={section.id} className="flex items-center justify-between gap-4 px-4 py-3" data-testid={`brief-source-${section.id}`}>
              <ToggleSwitch
                checked={on}
                disabled={disabled}
                onChange={(next) => onChange(next ? [...sections, section.id] : sections.filter((s) => s !== section.id))}
                label={section.label}
                description={section.description}
              />
              {section.integration &&
                (state === "connected" ? (
                  <span className="shrink-0 text-xs text-muted-foreground">Connected</span>
                ) : state === "delegated" ? (
                  <span className="shrink-0 text-xs text-muted-foreground">Provided by Reliant</span>
                ) : connections.isLoading || integrations.isLoading ? null : (
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => setConnecting(connectTarget(integrations.data, section.integration!))}
                    aria-label={`Connect ${INTEGRATION_NAMES[section.integration] ?? section.integration}`}
                  >
                    {state === "reauth" ? "Reconnect" : "Connect"}
                  </Button>
                ))}
            </li>
          );
        })}
      </ul>
      <ConnectIntegrationDialog target={connecting} onClose={() => setConnecting(null)} onConnected={() => setConnecting(null)} />
    </section>
  );
}
