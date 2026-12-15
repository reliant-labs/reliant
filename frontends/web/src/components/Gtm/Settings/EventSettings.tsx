// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Settings › Events: what the event finder keeps (the preferences:
 * the home area, the rule for events elsewhere, the flagships and topics),
 * saved with UpdateGtmEventPreferences at the settings revision read
 * (GetGtmSettings), and the feeds it reads (ListEventSources), each with its
 * last read and error. A person adds an iCal, RSS or confs.tech feed, turns
 * one on or off, and deletes one they added; a seeded confs.tech topic file
 * comes back if deleted, so it is disabled instead (or the topics changed).
 */

import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Trash2 } from "lucide-react";
import { useEffect, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Textarea from "@/components/forge-ui/textarea";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import type { GtmSettings } from "@/gen/reliant/v1/gtm_crm_pb";
import { GtmEventSourceKind, type GtmEventPreferences, type GtmEventSource } from "@/gen/reliant/v1/gtm_events_pb";
import { useDeleteEventSource, useGetGtmSettings, useListEventSources, useUpdateGtmEventPreferences, useUpsertEventSource } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { OutboundLink } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

const LABEL = "block space-y-1.5";
const LABEL_TEXT = "font-medium text-ink";
const SELECT =
  "h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

export function EventSettingsBody() {
  return (
    <div className="space-y-8 text-sm">
      <EventPreferencesForm />
      <EventSources />
    </div>
  );
}

/** A list a person typed one per line or comma-separated, trimmed, blanks dropped. */
export function splitList(text: string, { commas = true }: { commas?: boolean } = {}): string[] {
  return text
    .split(commas ? /[\n,]/ : /\n/)
    .map((s) => s.trim())
    .filter(Boolean);
}

interface Draft {
  homeLabel: string;
  homeCities: string;
  lat: string;
  lon: string;
  radius: string;
  timeZone: string;
  elsewhere: string;
  flagships: string;
  topics: string;
}

function draftOf(p: GtmEventPreferences | undefined): Draft {
  return {
    homeLabel: p?.homeLabel ?? "",
    homeCities: (p?.homeCities ?? []).join("\n"),
    lat: p?.homeLatitude === undefined ? "" : String(p.homeLatitude),
    lon: p?.homeLongitude === undefined ? "" : String(p.homeLongitude),
    radius: p?.homeRadiusKm ? String(p.homeRadiusKm) : "",
    timeZone: p?.homeTimeZone ?? "",
    elsewhere: p?.elsewhereRuleMd ?? "",
    flagships: (p?.flagships ?? []).join("\n"),
    topics: (p?.topics ?? []).join(", "),
  };
}

/** What is wrong with the draft, in words; empty when it can be saved. */
export function draftProblems(d: Draft): string[] {
  const out: string[] = [];
  const lat = d.lat.trim();
  const lon = d.lon.trim();
  if (!!lat !== !!lon) out.push("both a latitude and a longitude, or neither");
  if (lat && !(Math.abs(Number(lat)) <= 90)) out.push("a latitude from -90 to 90");
  if (lon && !(Math.abs(Number(lon)) <= 180)) out.push("a longitude from -180 to 180");
  const r = d.radius.trim();
  if (r && !(Number.isInteger(Number(r)) && Number(r) >= 0 && Number(r) <= 1000)) out.push("a radius from 0 to 1000 km");
  if (splitList(d.topics).some((t) => !/^[a-z0-9][a-z0-9-]{0,39}$/.test(t))) out.push("topics in lowercase letters, digits and dashes");
  return out;
}

function EventPreferencesForm() {
  const orgId = useGtmOrgId();
  const q = useGetGtmSettings({ orgId }, { enabled: !!orgId });
  const onError = useGtmWriteError();
  const save = useUpdateGtmEventPreferences({ onError });
  const settings: GtmSettings | undefined = q.data?.settings;
  const [draft, setDraft] = useState<Draft>(() => draftOf(settings?.eventPreferences));
  // The form follows what was read (a save's answer, a conflict's re-read).
  useEffect(() => setDraft(draftOf(settings?.eventPreferences)), [settings]);
  const set = (key: keyof Draft) => (e: { target: { value: string } }) => setDraft((d) => ({ ...d, [key]: e.target.value }));
  const problems = draftProblems(draft);

  if (q.isPending) return <p className="text-ink-muted">Loading…</p>;
  if (q.isError)
    return (
      <div className="space-y-2">
        <p className="text-ink-muted">The preferences could not be read.</p>
        <Button variant="secondary" size="sm" onClick={() => void q.refetch()}>
          Try again
        </Button>
      </div>
    );

  function submit() {
    const num = (s: string) => (s.trim() ? Number(s.trim()) : undefined);
    save.mutate({
      orgId,
      expectedRevision: settings?.revision ?? 0,
      preferences: {
        homeLabel: draft.homeLabel.trim(),
        homeCities: splitList(draft.homeCities),
        homeLatitude: num(draft.lat),
        homeLongitude: num(draft.lon),
        homeRadiusKm: num(draft.radius) ?? 0,
        homeTimeZone: draft.timeZone.trim(),
        elsewhereRuleMd: draft.elsewhere.trim(),
        flagships: splitList(draft.flagships, { commas: false }),
        topics: splitList(draft.topics),
      },
    });
  }

  return (
    <form
      className="space-y-4"
      data-testid="gtm-event-preferences"
      onSubmit={(e) => {
        e.preventDefault();
        submit();
      }}
    >
      <h3 className="text-sm font-semibold text-ink">Preferences</h3>
      <div className="grid gap-4 sm:grid-cols-2">
        <label className={LABEL}>
          <span className={LABEL_TEXT}>Home area</span>
          <Input value={draft.homeLabel} onChange={set("homeLabel")} placeholder="Miami, FL" maxLength={200} />
        </label>
        <label className={LABEL}>
          <span className={LABEL_TEXT}>Time zone</span>
          <Input value={draft.timeZone} onChange={set("timeZone")} placeholder="America/New_York (empty is UTC)" maxLength={64} />
        </label>
      </div>
      <label className={LABEL}>
        <span className={LABEL_TEXT}>Home cities</span>
        <Textarea value={draft.homeCities} onChange={set("homeCities")} rows={3} placeholder={"Miami\nMiami Beach\nFort Lauderdale"} />
        <span className="block text-xs text-ink-muted">One per line, or separated by commas.</span>
      </label>
      <div className="grid gap-4 sm:grid-cols-3">
        <label className={LABEL}>
          <span className={LABEL_TEXT}>Latitude</span>
          <Input value={draft.lat} onChange={set("lat")} inputMode="decimal" placeholder="25.76" />
        </label>
        <label className={LABEL}>
          <span className={LABEL_TEXT}>Longitude</span>
          <Input value={draft.lon} onChange={set("lon")} inputMode="decimal" placeholder="-80.19" />
        </label>
        <label className={LABEL}>
          <span className={LABEL_TEXT}>Radius (km)</span>
          <Input value={draft.radius} onChange={set("radius")} inputMode="numeric" placeholder="50" />
        </label>
      </div>
      <p className="text-xs text-ink-muted">A centre and radius count events from feeds that carry coordinates. Optional.</p>
      <label className={LABEL}>
        <span className={LABEL_TEXT}>Events elsewhere</span>
        <Textarea value={draft.elsewhere} onChange={set("elsewhere")} rows={3} maxLength={4000} placeholder="Only events with 5,000+ attendees, or where platform leads go." />
        <span className="block text-xs text-ink-muted">Which events outside the home area count, in your words.</span>
      </label>
      <label className={LABEL}>
        <span className={LABEL_TEXT}>Flagship events</span>
        <Textarea value={draft.flagships} onChange={set("flagships")} rows={3} placeholder={"KubeCon NA\nAWS re:Invent"} />
        <span className="block text-xs text-ink-muted">One per line. These always count.</span>
      </label>
      <label className={LABEL}>
        <span className={LABEL_TEXT}>Topics</span>
        <Input value={draft.topics} onChange={set("topics")} placeholder="devops, javascript" />
        <span className="block text-xs text-ink-muted">The confs.tech topics the finder reads. Empty is the default set.</span>
      </label>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" variant="primary" size="sm" loading={save.isPending} disabled={problems.length > 0}>
          Save preferences
        </Button>
        {problems.length ? <p className="text-xs text-ink-muted">Needs {problems.join(", ")}.</p> : null}
      </div>
    </form>
  );
}

const KIND_LABEL: Partial<Record<GtmEventSourceKind, string>> = {
  [GtmEventSourceKind.CONFS_TECH]: "confs.tech",
  [GtmEventSourceKind.ICAL]: "iCal",
  [GtmEventSourceKind.RSS]: "RSS",
};

const lastReadFmt = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });

function EventSources() {
  const orgId = useGtmOrgId();
  const q = useListEventSources({ orgId }, { enabled: !!orgId });
  const onError = useGtmWriteError();
  const upsert = useUpsertEventSource({ onError });
  const del = useDeleteEventSource({ onError });
  const [adding, setAdding] = useState(false);
  const sources = q.data?.sources ?? [];
  const toggle = (s: GtmEventSource, enabled: boolean) =>
    upsert.mutate({ orgId, id: s.id, expectedRevision: s.revision, kind: s.kind, url: s.url, label: s.label, enabled });
  return (
    <section className="space-y-3" data-testid="gtm-event-sources" aria-labelledby="gtm-event-sources-title">
      <div className="flex items-center justify-between gap-2">
        <h3 id="gtm-event-sources-title" className="text-sm font-semibold text-ink">
          Feeds
        </h3>
        {!adding ? (
          <Button variant="secondary" size="sm" onClick={() => setAdding(true)}>
            Add feed
          </Button>
        ) : null}
      </div>
      {q.isPending ? (
        <p className="text-ink-muted">Loading…</p>
      ) : q.isError ? (
        <p className="text-ink-muted">The feeds could not be read.</p>
      ) : sources.length === 0 ? (
        <p className="text-ink-muted">No feeds yet.</p>
      ) : (
        <ul className="divide-y divide-border-subtle rounded-lg border border-border">
          {sources.map((s) => (
            <li key={s.id} className="flex flex-wrap items-start justify-between gap-3 px-3 py-2.5" data-testid={`gtm-event-source-${s.id}`}>
              <div className="min-w-0 flex-1 space-y-0.5">
                <p className="font-medium text-ink">
                  {s.label || s.url} <span className="font-normal text-ink-muted">· {KIND_LABEL[s.kind] ?? "Feed"}</span>
                </p>
                <OutboundLink url={s.url} className="block truncate text-xs text-ink-muted underline underline-offset-2" />
                <p className="text-xs text-ink-muted">
                  {s.lastReadAt ? `Last read ${lastReadFmt.format(timestampDate(s.lastReadAt))}: ${s.lastCount} ${s.lastCount === 1 ? "event" : "events"}` : "Not read yet"}
                  {s.seeded ? " · Seeded from your topics: disable it or change the topics" : ""}
                </p>
                {s.lastError ? <p className="text-xs text-danger-ink">Last read failed: {s.lastError}</p> : null}
              </div>
              <div className="flex items-center gap-2">
                <ToggleSwitch checked={s.enabled} onChange={(on) => toggle(s, on)} ariaLabel={`Read ${s.label || s.url}`} disabled={upsert.isPending} size="sm" />
                {!s.seeded ? (
                  <Button variant="ghost" size="sm" icon={<Trash2 />} aria-label={`Delete ${s.label || s.url}`} disabled={del.isPending} onClick={() => del.mutate({ orgId, id: s.id })} />
                ) : null}
              </div>
            </li>
          ))}
        </ul>
      )}
      {adding ? <AddFeed onDone={() => setAdding(false)} /> : null}
    </section>
  );
}

function AddFeed({ onDone }: { onDone: () => void }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const upsert = useUpsertEventSource({ onError });
  const [kind, setKind] = useState<GtmEventSourceKind>(GtmEventSourceKind.ICAL);
  const [url, setUrl] = useState("");
  const [label, setLabel] = useState("");
  const httpsOk = /^https:\/\/\S+$/.test(url.trim());
  return (
    <div className="space-y-3 rounded-md border border-border p-3" data-testid="gtm-event-add-feed">
      <div className="grid gap-3 sm:grid-cols-[10rem_minmax(0,1fr)]">
        <label className={LABEL}>
          <span className={LABEL_TEXT}>Kind</span>
          <select aria-label="Kind" className={SELECT} value={kind} onChange={(e) => setKind(Number(e.target.value) as GtmEventSourceKind)}>
            <option value={GtmEventSourceKind.ICAL}>iCal</option>
            <option value={GtmEventSourceKind.RSS}>RSS</option>
            <option value={GtmEventSourceKind.CONFS_TECH}>confs.tech</option>
          </select>
        </label>
        <label className={LABEL}>
          <span className={LABEL_TEXT}>URL</span>
          <Input value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://…" maxLength={2048} invalid={!!url.trim() && !httpsOk} />
        </label>
      </div>
      <label className={LABEL}>
        <span className={LABEL_TEXT}>Label</span>
        <Input value={label} onChange={(e) => setLabel(e.target.value)} placeholder="Luma Miami" maxLength={200} />
      </label>
      <p className="text-xs text-ink-muted">Feeds you add are yours to check the terms of (e.g. Luma, Meetup). Only https URLs are read.</p>
      <div className="flex gap-2">
        <Button
          variant="secondary"
          size="sm"
          disabled={!httpsOk}
          loading={upsert.isPending}
          onClick={() => upsert.mutate({ orgId, expectedRevision: 0, kind, url: url.trim(), label: label.trim(), enabled: true }, { onSuccess: onDone })}
        >
          Add
        </Button>
        <Button variant="ghost" size="sm" onClick={onDone}>
          Cancel
        </Button>
      </div>
    </div>
  );
}
