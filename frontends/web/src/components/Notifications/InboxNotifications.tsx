// Copyright (c) 2026 Reliant Labs

/**
 * Inbox notifications in settings, the same on a computer and a phone: whether
 * Reliant tells the person outside the app what waits in their Inbox, through
 * which channel, for what, and when (NotificationService).
 *
 * Every channel is off until its own switch is turned on. A push device
 * (PushDevices, shown here as it is) is only a place to send to: having one
 * turns nothing on, and the section says so.
 */

import { useId, useRef, useState, type ReactNode } from "react";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";

import {
  NotificationChannel,
  NotificationDelivery,
  NotificationOutcome,
  NotificationProblem,
  type GetNotificationSettingsResponse,
  type NotificationChannelState,
  type NotificationConnection,
  type NotificationSettings,
} from "../../gen/reliant/v1/notification_pb";
import {
  notificationServiceKeys,
  notificationServiceQueries,
  useSendTestNotification,
  useUpdateNotificationSettings,
} from "../../hooks/notification-service-hooks_gen";
import { useListPushDevices } from "../../hooks/push-service-hooks_gen";
import { orgQueryEnabled, orgRequest, useOrgScope, withOrgFailure } from "../../lib/orgScope";
import { connectorsPath } from "../../lib/paths";
import { formatRelativeTime } from "../../lib/relativeTime";
import { toast } from "../../lib/toast-manager";
import { cn } from "../../lib/utils";
import { browserTimezone } from "../Automations/dialog/whenModel";
import { zoneOptions } from "../Automations/dialog/schedulePreview";
import Button from "../forge-ui/button";
import Combobox from "../forge-ui/combobox";
import ToggleSwitch from "../forge-ui/toggle_switch";
import { PushDevices } from "../Push/PushDevices";

export function InboxNotifications({ className, touch = false }: { className?: string; touch?: boolean }) {
  const org = useOrgScope();
  const request = orgRequest({}, org.orgId);
  const { data, error, refetch } = useQuery(
    withOrgFailure(notificationServiceQueries.getNotificationSettings(request, { enabled: orgQueryEnabled(org) }), org),
  );
  const slack = data?.channels.find((c) => c.settings?.channel === NotificationChannel.SLACK);
  const push = data?.channels.find((c) => c.settings?.channel === NotificationChannel.PUSH);
  const box = touch ? "p-4" : "rounded-lg border border-border bg-card p-4";

  return (
    <section
      className={cn(touch ? "divide-y divide-border" : "space-y-4", className)}
      aria-labelledby="inbox-notifications-title"
      data-testid="inbox-notifications"
    >
      <div className={touch ? "p-4" : undefined}>
        <h3 id="inbox-notifications-title" className="text-ui font-semibold text-foreground">
          Inbox notifications
        </h3>
        <p className="mt-0.5 text-meta text-muted-foreground">
          Reliant can tell you what waits in your Inbox when you are not in the app. Access requests, secret requests, admin
          approvals, rejected organization keys and ML remediation proposals are only shown in the Inbox.
        </p>
        {data && !data.sending && (
          <p role="status" className="mt-2 text-ui text-foreground">
            This server is not sending notifications right now. You can still change your settings.
          </p>
        )}
        {!data && !error && <p className="mt-2 text-ui text-muted-foreground">Loading…</p>}
        {!data && error && (
          <div className="mt-2 flex items-center justify-between gap-3">
            <p className="text-ui text-muted-foreground">Could not load your notification settings.</p>
            <SettingsButton touch={touch} onClick={() => void refetch()}>
              Try again
            </SettingsButton>
          </div>
        )}
      </div>

      {slack && <SlackChannel key={`slack-${org.orgId}`} className={box} state={slack} orgId={org.orgId} sending={data!.sending} touch={touch} />}
      <div className={cn(box, "space-y-4")}>
        <PushDevices touch={touch} />
        {push && <PushChannel key={`push-${org.orgId}`} state={push} orgId={org.orgId} touch={touch} />}
      </div>
    </section>
  );
}

type Change = Partial<Omit<NotificationSettings, "$typeName" | "$unknown" | "channel">>;

/**
 * One channel's settings and how to change them. What the person chose shows at
 * once. Changes are saved one after another, each holding all the ones before
 * it, so two quick ones never undo each other; a failed one goes back to what
 * the server has.
 */
function useChannelSettings(state: NotificationChannelState, orgId: string | null) {
  const stored = state.settings!;
  const queryClient = useQueryClient();
  const update = useUpdateNotificationSettings({ scope: { id: `notification-settings-${stored.channel}` } });
  const [draft, setDraft] = useState<NotificationSettings | null>(null);
  const latest = useRef<NotificationSettings | null>(null);
  const saving = useRef(0);

  const change = async (values: Change) => {
    const next = { ...(latest.current ?? stored), ...values };
    if (!next.timeZone) next.timeZone = browserTimezone();
    latest.current = next;
    setDraft(next);
    saving.current += 1;
    try {
      const { channel } = await update.mutateAsync(orgRequest({ settings: next }, orgId));
      queryClient.setQueryData<GetNotificationSettingsResponse>(
        notificationServiceKeys.getNotificationSettings(orgRequest({}, orgId)),
        (read) =>
          read && channel
            ? { ...read, channels: read.channels.map((c) => (c.settings?.channel === stored.channel ? channel : c)) }
            : read,
      );
    } catch (error) {
      latest.current = null;
      setDraft(null);
      void toast.error(error);
    } finally {
      saving.current -= 1;
      if (saving.current === 0) {
        latest.current = null;
        setDraft(null);
      }
    }
  };

  return { settings: draft ?? stored, change, saving: draft !== null };
}

function SlackChannel({
  className,
  state,
  orgId,
  sending,
  touch,
}: {
  className: string;
  state: NotificationChannelState;
  orgId: string | null;
  sending: boolean;
  touch: boolean;
}) {
  const { settings, change, saving } = useChannelSettings(state, orgId);
  const test = useSendTestNotification();
  const usable = state.connections.filter((c) => !c.needsReconnect);
  const chosen = state.connections.find((c) => c.id === settings.connectionId);
  const toUse = chosen && !chosen.needsReconnect ? chosen : usable[0];

  const onTest = async () => {
    try {
      const { outcome, problem } = await test.mutateAsync({ channel: NotificationChannel.SLACK });
      if (outcome === NotificationOutcome.SENT) toast.success("Test sent. Look for a direct message from Reliant in Slack.");
      else if (outcome === NotificationOutcome.UNCERTAIN) {
        void toast.error("Slack did not answer, so the test may or may not have arrived. Check Slack before you try again.");
      } else void toast.error(`The test was not sent. ${SLACK_PROBLEMS[problem] ?? "Try again in a minute."}`);
    } catch (error) {
      void toast.error(error);
    }
  };

  return (
    <div className={cn(className, "space-y-4")} data-testid="notification-channel-slack">
      <SwitchRow
        label="Slack messages"
        description="A direct message from the Reliant app in Slack. Only you get it."
        checked={settings.enabled}
        disabled={!settings.enabled && !toUse}
        onChange={(enabled) => void change({ enabled, connectionId: enabled ? toUse!.id : settings.connectionId })}
      />
      {state.connections.length === 0 ? (
        <p className="text-ui text-foreground">
          Slack is not connected. <ConnectorsLink>Connect it in Connectors</ConnectorsLink>
        </p>
      ) : !settings.enabled && !toUse ? (
        <p className="text-ui text-foreground">
          Your Slack connection must be signed in to again. <ConnectorsLink>Open Connectors</ConnectorsLink>
        </p>
      ) : null}
      {settings.enabled && (
        <>
          {!saving && <SlackProblem state={state} />}
          {state.connections.length > 0 && (
            <Field label="Send with" hint={chosen?.orgId ? "An organization's connection only tells you about that organization's items." : undefined}>
              {(id) => (
                <select
                  id={id}
                  className={fieldClass(touch)}
                  value={chosen?.id ?? ""}
                  onChange={(event) => void change({ connectionId: event.target.value })}
                >
                  {!chosen && <option value="">Choose a connection</option>}
                  {state.connections.map((c) => (
                    <option key={c.id} value={c.id} disabled={c.needsReconnect && c.id !== chosen?.id}>
                      {connectionLabel(c)}
                    </option>
                  ))}
                </select>
              )}
            </Field>
          )}
          <ChannelOptions settings={settings} change={change} touch={touch} />
          <SwitchRow
            label="Include chat titles"
            description="A title can hold the start of your own first message. Without it, a message names the project."
            checked={settings.includeChatTitles}
            onChange={(includeChatTitles) => void change({ includeChatTitles })}
          />
          <SettingsButton touch={touch} loading={test.isPending} disabled={!sending || saving} onClick={() => void onTest()}>
            Send a test to Slack
          </SettingsButton>
        </>
      )}
    </div>
  );
}

function PushChannel({ state, orgId, touch }: { state: NotificationChannelState; orgId: string | null; touch: boolean }) {
  const { settings, change, saving } = useChannelSettings(state, orgId);
  // The list PushDevices shows: a device added or removed there counts here at once.
  const devices = useListPushDevices({}).data?.devices.length;
  const problem = state.problem === NotificationProblem.NOT_CONNECTED ? undefined : PUSH_PROBLEMS[state.problem];

  return (
    <div className="space-y-4 border-t border-border pt-4" data-testid="notification-channel-push">
      <SwitchRow
        label="Send Inbox notifications to these devices"
        description="Adding a device does not turn this on."
        checked={settings.enabled}
        disabled={!settings.enabled && !devices}
        onChange={(enabled) => void change({ enabled })}
      />
      {devices === 0 && (
        <p className="text-ui text-foreground">
          {settings.enabled ? "You have no device to send to. Turn push notifications on for one." : "Turn push notifications on for a device first."}
        </p>
      )}
      {settings.enabled && (
        <>
          {!saving && !!devices && problem && <ProblemText state={state}>{problem}</ProblemText>}
          <ChannelOptions settings={settings} change={change} touch={touch} />
        </>
      )}
    </div>
  );
}

const GROUPS = [
  { key: "blocked", label: "An agent is waiting for you" },
  { key: "needsYou", label: "Other things that need you" },
  { key: "automations", label: "Automation problems" },
  { key: "notices", label: "Notices from your workflows" },
] as const;

/** For what and when: the same choices on every channel. */
function ChannelOptions({ settings, change, touch }: { settings: NotificationSettings; change: (values: Change) => Promise<void>; touch: boolean }) {
  const zones = zoneOptions().map((z) => ({ value: z.zone, label: z.label, keywords: [z.zone] }));
  if (!zones.some((z) => z.value === settings.timeZone)) zones.unshift({ value: settings.timeZone, label: settings.timeZone, keywords: [] });
  return (
    <>
      <div className={cn("grid gap-3", !touch && "sm:grid-cols-2")}>
        {GROUPS.map(({ key, label }) => (
          <Field key={key} label={label}>
            {(id) => (
              <select
                id={id}
                className={fieldClass(touch)}
                value={settings[key]}
                onChange={(event) => void change({ [key]: Number(event.target.value) as NotificationDelivery })}
              >
                <option value={NotificationDelivery.NOW}>Within a few minutes</option>
                <option value={NotificationDelivery.DIGEST}>In a daily summary</option>
                <option value={NotificationDelivery.OFF}>Never</option>
              </select>
            )}
          </Field>
        ))}
        <TimeField label="Daily summary at" minute={settings.digestMinute} touch={touch} onChange={(digestMinute) => void change({ digestMinute })} />
        <div className="space-y-1">
          <span className="block text-ui font-medium text-foreground">Time zone</span>
          <Combobox
            aria-label="Time zone"
            options={zones}
            value={settings.timeZone}
            onChange={(timeZone) => timeZone && void change({ timeZone })}
            searchPlaceholder="Search time zones"
            className={touch ? "[&>button]:min-h-[44px]" : undefined}
          />
        </div>
      </div>
      <SwitchRow
        label="Quiet hours"
        description="Messages wait until quiet hours end."
        checked={settings.quietHoursEnabled}
        onChange={(quietHoursEnabled) => void change({ quietHoursEnabled })}
      />
      {settings.quietHoursEnabled && (
        <>
          <div className="grid grid-cols-2 gap-3">
            <TimeField label="From" minute={settings.quietStartMinute} touch={touch} onChange={(quietStartMinute) => void change({ quietStartMinute })} />
            <TimeField label="To" minute={settings.quietEndMinute} touch={touch} onChange={(quietEndMinute) => void change({ quietEndMinute })} />
          </div>
          <SwitchRow
            label="Tell me about waiting agents during quiet hours"
            checked={settings.quietAllowBlocked}
            onChange={(quietAllowBlocked) => void change({ quietAllowBlocked })}
          />
        </>
      )}
    </>
  );
}

const SLACK_PROBLEMS: Partial<Record<NotificationProblem, string>> = {
  [NotificationProblem.NOT_CONNECTED]: "The Slack connection is gone, or is no longer yours to use.",
  [NotificationProblem.NEEDS_RECONNECT]: "The Slack connection must be signed in to again, or lacks a permission.",
  [NotificationProblem.NO_ADDRESS]: "Slack could not find you in this workspace, or does not let Reliant message you.",
  [NotificationProblem.NOT_ALLOWED]: "An organization's policy does not allow Slack, so you are not told about its items.",
  [NotificationProblem.RATE_LIMITED]: "Slack asked Reliant to slow down. It tries again by itself.",
  [NotificationProblem.UNAVAILABLE]: "Slack could not be reached. Reliant tries again by itself.",
  [NotificationProblem.REJECTED]: "Slack refused the last message. Reliant tries again within an hour.",
};

const PUSH_PROBLEMS: Partial<Record<NotificationProblem, string>> = {
  [NotificationProblem.RATE_LIMITED]: "The push service asked Reliant to slow down. It tries again by itself.",
  [NotificationProblem.UNAVAILABLE]: "The push service could not be reached. Reliant tries again by itself.",
  [NotificationProblem.REJECTED]: "The push service refused the last notification. Reliant tries again within an hour.",
};

/** What the person can put right in Connectors, rather than wait for. */
const FIXED_IN_CONNECTORS = new Set([NotificationProblem.NOT_CONNECTED, NotificationProblem.NEEDS_RECONNECT]);

function SlackProblem({ state }: { state: NotificationChannelState }) {
  const text = SLACK_PROBLEMS[state.problem];
  // With no connection at all, the section says so above.
  if (!text || state.connections.length === 0) return null;
  return (
    <ProblemText state={state}>
      {text} {FIXED_IN_CONNECTORS.has(state.problem) && <ConnectorsLink>Open Connectors</ConnectorsLink>}
    </ProblemText>
  );
}

function ProblemText({ state, children }: { state: NotificationChannelState; children: ReactNode }) {
  return (
    <p role="status" className="flex items-baseline gap-2 text-ui text-foreground">
      <span aria-hidden className="size-2 shrink-0 rounded-full bg-warning" />
      <span>
        {children}
        {state.problemAt && (
          <span className="text-meta text-muted-foreground"> {formatRelativeTime(timestampDate(state.problemAt).toISOString())}</span>
        )}
      </span>
    </p>
  );
}

function connectionLabel(c: NotificationConnection): string {
  const name = c.accountLabel && c.accountLabel !== c.name ? `${c.name} (${c.accountLabel})` : c.name;
  return `${name}${c.orgId ? ", organization" : ""}${c.needsReconnect ? ", sign in again" : ""}`;
}

function ConnectorsLink({ children }: { children: string }) {
  return (
    <Link to={connectorsPath()} className="font-medium text-primary-ink underline-offset-2 hover:underline [@media(pointer:coarse)]:inline-flex [@media(pointer:coarse)]:min-h-[44px] [@media(pointer:coarse)]:items-center">
      {children}
    </Link>
  );
}

function SwitchRow({
  label,
  description,
  ...toggle
}: {
  label: string;
  description?: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (checked: boolean) => void;
}) {
  const id = useId();
  return (
    <div className="flex items-start justify-between gap-4">
      <label htmlFor={id} className="min-w-0 flex-1 [@media(pointer:coarse)]:min-h-[44px]">
        <span className="block text-ui font-medium text-foreground">{label}</span>
        {description && <span className="mt-0.5 block text-meta text-muted-foreground">{description}</span>}
      </label>
      <ToggleSwitch id={id} ariaLabel={label} size="lg" className="forge-ui" {...toggle} />
    </div>
  );
}

function Field({ label, hint, children }: { label: string; hint?: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <div className="space-y-1">
      <label htmlFor={id} className="block text-ui font-medium text-foreground">
        {label}
      </label>
      {children(id)}
      {hint && <p className="text-meta text-muted-foreground">{hint}</p>}
    </div>
  );
}

/** A time of day. It is saved when the field is left, not on every keystroke of a half-typed one. */
function TimeField({ label, minute, touch, onChange }: { label: string; minute: number; touch: boolean; onChange: (minute: number) => void }) {
  const [typed, setTyped] = useState<string | null>(null);
  const stored = timeOf(minute);
  const leave = () => {
    const next = typed === null ? null : minuteOf(typed);
    setTyped(null);
    if (next !== null && next !== minute) onChange(next);
  };
  return (
    <Field label={label}>
      {(id) => <input id={id} type="time" className={fieldClass(touch)} value={typed ?? stored} onChange={(event) => setTyped(event.target.value)} onBlur={leave} />}
    </Field>
  );
}

/** Minutes after midnight as an `<input type="time">` has them. */
export function timeOf(minute: number): string {
  return `${String(Math.floor(minute / 60)).padStart(2, "0")}:${String(minute % 60).padStart(2, "0")}`;
}

export function minuteOf(time: string): number | null {
  const [, hour, minute] = /^([01]\d|2[0-3]):([0-5]\d)$/.exec(time) ?? [];
  return hour === undefined ? null : Number(hour) * 60 + Number(minute);
}

function fieldClass(touch: boolean): string {
  return cn(
    "block w-full rounded-md border border-border bg-background px-3 text-ui text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
    touch ? "min-h-[44px]" : "h-9",
  );
}

function SettingsButton({ touch, ...props }: { touch: boolean; loading?: boolean; disabled?: boolean; children: string; onClick: () => void }) {
  return (
    <span className="forge-ui inline-flex">
      <Button type="button" variant="outline" className={touch ? "min-h-[44px]" : undefined} {...props} />
    </span>
  );
}
