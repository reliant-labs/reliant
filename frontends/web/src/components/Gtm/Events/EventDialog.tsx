// Copyright (c) 2026 Reliant Labs

/**
 * One event, opened from GTM › Events or the calendar: its facts, the status
 * markers a person sets, the people met there, the items drafted for it, the
 * "Ask the agent" drafts (a CFP proposal, a see-you-there post) and "Add to
 * calendar" (a `.ics` download and a Google Calendar link, made here: ics.ts).
 * A sheet on a phone.
 *
 * GTM never registers anyone, pays or submits a form: every status is a
 * person's marker of what they did (SetEventStatus at the revision on
 * screen). Skip asks why.
 *
 * The dialog reads the event itself (GetEvent): a list row is only the first
 * paint. A note saves through UpsertEvent, which writes every field, so the
 * event's other fields go back as they are.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { CalendarPlus, Download, Trash2, UserPlus } from "lucide-react";
import { useEffect, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Textarea from "@/components/forge-ui/textarea";
import { GtmEventStatus, type GtmEvent, type GtmEventContact } from "@/gen/reliant/v1/gtm_events_pb";
import {
  useAddEventContacts,
  useGetEvent,
  useListContacts,
  useListItems,
  useRemoveEventContact,
  useSetEventStatus,
  useUpsertEvent,
} from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";

import { eventCfpPrompt, eventSeeYouTherePrompt } from "../shared/askAgent";
import { AskAgentButton } from "../shared/AskAgentButton";
import { useGtmOrgId } from "../shared/GtmShell";
import { Fields, ItemStatusBadge, OutboundLink } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";
import { eventToIcs, googleCalendarUrl, icsFileName } from "./ics";
import { cfpLabel, eventDays, eventPlace, EventStatusBadge, fitLabel, localDay, PlacementBadge, STATUS_ACTIONS } from "./model";

const LINK = "font-medium text-ink underline underline-offset-2";

/** `eventId` is the open event (null: closed); `event` the caller's copy, shown until GetEvent answers. */
export function EventDialog({ eventId, event, onClose }: { eventId: string | null; event?: GtmEvent; onClose: () => void }) {
  if (!eventId) return null;
  return <LiveEventDialog key={eventId} id={eventId} seed={event?.id === eventId ? event : undefined} onClose={onClose} />;
}

function LiveEventDialog({ id, seed, onClose }: { id: string; seed: GtmEvent | undefined; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const q = useGetEvent({ orgId, id }, { enabled: !!orgId });
  const notFound = q.isError && ConnectError.from(q.error).code === Code.NotFound;
  const fresh = q.data?.event;
  const event = fresh && (!seed || fresh.revision >= seed.revision) ? fresh : (seed ?? fresh);
  if (notFound || !event) {
    const failed = q.isError && !notFound;
    return (
      <Modal open onClose={onClose} size="lg" sheetOnMobile title={notFound ? "Event not found" : failed ? "Couldn't load this event" : "Loading…"}>
        {notFound ? (
          <p className="text-sm text-ink-muted">This event is no longer here. It may have been deleted.</p>
        ) : failed ? (
          <div className="space-y-3">
            <p className="text-sm text-ink-muted">Something went wrong reading it.</p>
            <Button variant="secondary" size="sm" onClick={() => void q.refetch()} loading={q.isFetching}>
              Try again
            </Button>
          </div>
        ) : (
          <SkeletonLoader variant="card" count={1} />
        )}
      </Modal>
    );
  }
  return <OpenEventDialog event={event} contacts={q.data?.contacts ?? []} itemIds={q.data?.itemIds ?? []} onClose={onClose} />;
}

/** The event's every writable field, as UpsertEvent takes them: a note's save sends the rest back unchanged. */
export function upsertFieldsOf(event: GtmEvent) {
  return {
    name: event.name,
    startsOn: event.startsOn,
    endsOn: event.endsOn,
    startsAt: event.startsAt,
    endsAt: event.endsAt,
    online: event.online,
    city: event.city,
    country: event.country,
    venue: event.venue,
    latitude: event.latitude,
    longitude: event.longitude,
    url: event.url,
    costMinor: event.costMinor,
    currency: event.currency,
    costNote: event.costNote,
    placement: event.placement,
    placementReason: event.placementReason,
    audienceFit: event.audienceFit,
    fitReason: event.fitReason,
    sizeNote: event.sizeNote,
    cfpUrl: event.cfpUrl,
    cfpDeadline: event.cfpDeadline,
    campaignId: event.campaignId,
    notesMd: event.notesMd,
  };
}

function downloadIcs(event: GtmEvent) {
  const blob = new Blob([eventToIcs(event, { now: new Date() })], { type: "text/calendar;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = icsFileName(event);
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

function OpenEventDialog({ event, contacts, itemIds, onClose }: { event: GtmEvent; contacts: GtmEventContact[]; itemIds: string[]; onClose: () => void }) {
  const today = localDay();
  const fit = fitLabel(event.audienceFit);
  const cfp = cfpLabel(event.cfpDeadline, today);
  const ask = { id: event.id, name: event.name, url: event.url, cfpUrl: event.cfpUrl, cfpDeadline: event.cfpDeadline };
  return (
    <Modal open onClose={onClose} size="lg" sheetOnMobile title={event.name} description={`${eventDays(event)} · ${eventPlace(event)}`}>
      <div className="space-y-6 text-sm" data-testid="gtm-event-dialog">
        <div className="flex flex-wrap items-center gap-2">
          <EventStatusBadge status={event.status} />
          <PlacementBadge placement={event.placement} />
          {fit ? <span className="text-xs text-ink-muted tabular-nums">{fit}</span> : null}
        </div>

        <StatusMarkers event={event} />

        <Fields
          fields={[
            { label: "Days", value: eventDays(event) },
            { label: "Where", value: [event.venue, eventPlace(event)].filter(Boolean).join(" · ") },
            ...(event.url ? [{ label: "Event page", value: <OutboundLink url={event.url} className={LINK} /> }] : []),
            ...(event.cfpUrl || cfp
              ? [{ label: "Call for papers", value: <span className="space-x-2">{event.cfpUrl ? <OutboundLink url={event.cfpUrl} className={LINK}>Open the call</OutboundLink> : null}{cfp ? <span className="text-ink-muted">{cfp}</span> : null}</span> }]
              : []),
            ...(event.placementReason ? [{ label: "Why it counts", value: event.placementReason }] : []),
            ...(event.fitReason ? [{ label: "Fit", value: event.fitReason }] : []),
            ...(event.sizeNote ? [{ label: "Size", value: `${event.sizeNote} (as the organizer states it)` }] : []),
            ...(event.costNote ? [{ label: "Cost", value: event.costNote }] : []),
            ...(event.statusReason ? [{ label: "Status note", value: event.statusReason }] : []),
          ]}
        />

        <section aria-labelledby="gtm-event-calendar" className="space-y-2">
          <h3 id="gtm-event-calendar" className="font-medium text-ink">
            Add to calendar
          </h3>
          <div className="flex flex-wrap items-center gap-3">
            <Button variant="outline" size="sm" leftIcon={<Download />} onClick={() => downloadIcs(event)} title="A .ics file every calendar app opens. It is not updated if the event's dates change.">
              Download .ics
            </Button>
            <OutboundLink url={googleCalendarUrl(event)} className={LINK}>
              <span title="Google's add-event link is widely used but not documented by Google, so it may stop working; the .ics file is the dependable way." className="inline-flex items-center gap-1.5">
                <CalendarPlus className="size-4" aria-hidden="true" />
                Google Calendar
              </span>
            </OutboundLink>
          </div>
        </section>

        <section aria-labelledby="gtm-event-ask" className="space-y-2">
          <h3 id="gtm-event-ask" className="font-medium text-ink">
            Ask the agent
          </h3>
          <p className="text-ink-muted">Drafts are saved for this event in review. Nothing is submitted or posted.</p>
          <div className="flex flex-wrap gap-2">
            <AskAgentButton slug="event-cfp" label="Draft a CFP proposal" prompt={eventCfpPrompt(ask)} variant="outline" />
            <AskAgentButton slug="event-post" label="Draft a see-you-there post" prompt={eventSeeYouTherePrompt(ask)} variant="outline" />
          </div>
        </section>

        <PeopleMet event={event} contacts={contacts} />
        <LinkedItems eventId={event.id} count={itemIds.length} />
        <Notes event={event} />
      </div>
    </Modal>
  );
}

/** The status buttons: every marker but the current one; Skip asks why first. */
function StatusMarkers({ event }: { event: GtmEvent }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const setStatus = useSetEventStatus({ onError });
  const [skipping, setSkipping] = useState(false);
  const [reason, setReason] = useState("");
  const mark = (status: GtmEventStatus, why = "") => setStatus.mutate({ orgId, id: event.id, expectedRevision: event.revision, status, reason: why });
  return (
    <section aria-labelledby="gtm-event-status" className="space-y-2">
      <h3 id="gtm-event-status" className="font-medium text-ink">
        Mark what you did
      </h3>
      <p className="text-ink-muted">GTM never registers or pays: mark what you did.</p>
      <div className="flex flex-wrap gap-2" role="group" aria-label="Status">
        {STATUS_ACTIONS.filter((a) => a.status !== event.status).map((a) => (
          <Button
            key={a.status}
            variant="outline"
            size="sm"
            disabled={setStatus.isPending}
            onClick={() => (a.status === GtmEventStatus.SKIPPED ? setSkipping(true) : mark(a.status))}
          >
            {a.label}
          </Button>
        ))}
      </div>
      {skipping ? (
        <div className="space-y-2 rounded-md border border-border p-3" data-testid="gtm-event-skip">
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Why skip it?</span>
            <Textarea value={reason} onChange={(e) => setReason(e.target.value)} rows={2} maxLength={1000} placeholder="Too far, wrong audience, clashes with a launch…" />
          </label>
          <div className="flex gap-2">
            <Button
              variant="secondary"
              size="sm"
              disabled={!reason.trim()}
              loading={setStatus.isPending}
              onClick={() => {
                mark(GtmEventStatus.SKIPPED, reason.trim());
                setSkipping(false);
              }}
            >
              Skip event
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setSkipping(false)}>
              Cancel
            </Button>
          </div>
        </div>
      ) : null}
    </section>
  );
}

/** The people met there, with a note each; add one from the org's contacts, or remove one. */
function PeopleMet({ event, contacts }: { event: GtmEvent; contacts: GtmEventContact[] }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const add = useAddEventContacts({ onError });
  const remove = useRemoveEventContact({ onError });
  const [adding, setAdding] = useState(false);
  const [q, setQ] = useState("");
  const [contactId, setContactId] = useState("");
  const [note, setNote] = useState("");
  const search = useListContacts({ orgId, q: q.trim(), pageSize: 20 }, { enabled: !!orgId && adding });
  const options = (search.data?.contacts ?? []).filter((c) => !contacts.some((m) => m.contactId === c.id));
  const reset = () => {
    setAdding(false);
    setQ("");
    setContactId("");
    setNote("");
  };
  return (
    <section aria-labelledby="gtm-event-people" className="space-y-2" data-testid="gtm-event-people">
      <div className="flex items-center justify-between gap-2">
        <h3 id="gtm-event-people" className="font-medium text-ink">
          People met
        </h3>
        {!adding ? (
          <Button variant="ghost" size="sm" leftIcon={<UserPlus />} onClick={() => setAdding(true)}>
            Add person met
          </Button>
        ) : null}
      </div>
      {contacts.length === 0 ? (
        <p className="text-ink-muted">No one yet. Add the people you met, with a note each: a follow-up is drafted from it.</p>
      ) : (
        <ul className="divide-y divide-border-subtle">
          {contacts.map((c) => (
            <li key={c.contactId} className="flex items-start justify-between gap-3 py-2">
              <div className="min-w-0">
                <p className="font-medium text-ink">{c.contactName || c.contactEmail || "Unnamed contact"}</p>
                {c.noteMd ? <p className="text-ink-muted">{c.noteMd}</p> : null}
                {c.followUpItemId ? <p className="text-xs text-ink-muted">Follow-up drafted</p> : null}
              </div>
              <Button
                variant="ghost"
                size="sm"
                icon={<Trash2 />}
                aria-label={`Remove ${c.contactName || c.contactEmail || "contact"}`}
                disabled={remove.isPending}
                onClick={() => remove.mutate({ orgId, eventId: event.id, contactId: c.contactId })}
              />
            </li>
          ))}
        </ul>
      )}
      {adding ? (
        <div className="space-y-3 rounded-md border border-border p-3" data-testid="gtm-event-add-person">
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Find a contact</span>
            <Input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name, email or company" />
          </label>
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Contact</span>
            <select
              aria-label="Contact"
              className="h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              value={contactId}
              onChange={(e) => setContactId(e.target.value)}
            >
              <option value="">{search.isPending ? "Searching…" : options.length ? "Pick a contact" : "No contacts match"}</option>
              {options.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name || c.email}
                  {c.name && c.email ? ` (${c.email})` : ""}
                </option>
              ))}
            </select>
          </label>
          <p className="text-xs text-ink-muted">
            Someone new? Ask the agent in a chat ("I met Ana Ruiz from Acme at this event"): it records the contact and links it here.
          </p>
          <label className="block space-y-1.5">
            <span className="font-medium text-ink">Note</span>
            <Textarea value={note} onChange={(e) => setNote(e.target.value)} rows={2} maxLength={4000} placeholder="What you talked about" />
          </label>
          <div className="flex gap-2">
            <Button
              variant="secondary"
              size="sm"
              disabled={!contactId}
              loading={add.isPending}
              onClick={() => add.mutate({ orgId, eventId: event.id, contacts: [{ contactId, noteMd: note.trim() }] }, { onSuccess: reset })}
            >
              Add
            </Button>
            <Button variant="ghost" size="sm" onClick={reset}>
              Cancel
            </Button>
          </div>
        </div>
      ) : null}
    </section>
  );
}

/** The items drafted for the event (ListItems event_id): their titles and statuses. */
function LinkedItems({ eventId, count }: { eventId: string; count: number }) {
  const orgId = useGtmOrgId();
  const q = useListItems({ orgId, eventId, pageSize: 20 }, { enabled: !!orgId && count > 0 });
  return (
    <section aria-labelledby="gtm-event-items" className="space-y-2">
      <h3 id="gtm-event-items" className="font-medium text-ink">
        Drafted for it
      </h3>
      {count === 0 ? (
        <p className="text-ink-muted">Nothing yet. Ask the agent for a CFP proposal or a post above.</p>
      ) : (
        <>
          <ul className="space-y-1">
            {(q.data?.items ?? []).map((i) => (
              <li key={i.id} className="flex items-center gap-2">
                <span className="min-w-0 truncate text-ink">{i.title}</span>
                <ItemStatusBadge status={i.status} />
              </li>
            ))}
          </ul>
          <p className="text-xs text-ink-muted">
            {count} {count === 1 ? "item" : "items"}. Review and schedule them on the{" "}
            <Link href={gtmPath("calendar")} className={LINK}>
              Calendar
            </Link>
            .
          </p>
        </>
      )}
    </section>
  );
}

/** The org's notes on the event, saved with UpsertEvent at the revision on screen (every other field sent back as it is). */
function Notes({ event }: { event: GtmEvent }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const upsert = useUpsertEvent({ onError });
  const [text, setText] = useState(event.notesMd);
  const [base, setBase] = useState(event.notesMd);
  // A change from elsewhere replaces the box only while it holds nothing unsaved.
  useEffect(() => {
    if (text === base) {
      setText(event.notesMd);
      setBase(event.notesMd);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [event.notesMd]);
  return (
    <section aria-labelledby="gtm-event-notes" className="space-y-2">
      <h3 id="gtm-event-notes" className="font-medium text-ink">
        Notes
      </h3>
      <Textarea aria-labelledby="gtm-event-notes" value={text} onChange={(e) => setText(e.target.value)} rows={4} maxLength={20000} />
      <Button
        variant="secondary"
        size="sm"
        disabled={text === event.notesMd}
        loading={upsert.isPending}
        onClick={() => upsert.mutate({ orgId, id: event.id, expectedRevision: event.revision, ...upsertFieldsOf(event), notesMd: text }, { onSuccess: () => setBase(text) })}
      >
        Save notes
      </Button>
    </section>
  );
}
