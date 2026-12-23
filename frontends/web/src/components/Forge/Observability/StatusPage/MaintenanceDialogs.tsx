// Copyright (c) 2026 Reliant Labs

/**
 * A maintenance window's own forms, one Modal each (its updates use the
 * shared ones in StatusDialogs.tsx):
 *
 *   ScheduleMaintenanceDialog  ScheduleMaintenance: a draft window (title,
 *                              components, start, end, whether to silence
 *                              its uptime alerts) and its first update, a
 *                              draft. Nothing is public until a person
 *                              publishes that update.
 *   EditMaintenanceDialog      UpdateMaintenance with only what the person
 *                              edited: the title, the times (the start only
 *                              before it starts), the components, the
 *                              silence. A field they did not touch follows
 *                              the window as it is refetched (another
 *                              writer's change is never sent back). Once
 *                              the window is published this needs what
 *                              publishing does; the server says so
 *                              (console_session_required), and the dialog
 *                              keeps what the person wrote.
 *
 * Times are entered in the reader's time zone and checked against the
 * server's rules before they are sent (windowProblem: after the start, at
 * most 7 days, at most a year ahead, not over already).
 */

import { useEffect, useId, useState, type ReactNode } from "react";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import { StatusMaintenanceStatus, type StatusMaintenance, type StatusPageComponent } from "@/gen/controlplane/services/status/v1/status_pb";
import { useStatusWrite } from "@/hooks/status-queries";

import { FIELD } from "../../controlStyles";
import { audienceWords, usePageSeenOutside } from "./pageAudience";
import { FieldRow, FormError } from "./StatusBits";
import { TEXTAREA } from "./StatusDialogs";
import { BODY_MAX, fromLocalInput, TITLE_MAX, toLocalInput, tsMs, windowProblem } from "./statusModel";

const HOUR = 3_600_000;

/** The reader's time zone, which the time inputs are in. */
const localZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone;

interface WindowFieldsProps {
  idPrefix: string;
  title: string;
  onTitle: (title: string) => void;
  components: readonly StatusPageComponent[];
  picked: readonly string[];
  onToggle: (componentId: string) => void;
  start: string;
  onStart: (value: string) => void;
  /** Why the start can't move (the window started), if it can't. */
  startLocked?: string;
  end: string;
  onEnd: (value: string) => void;
  problem: string | null;
  silence: boolean;
  onSilence: (silence: boolean) => void;
  children?: ReactNode;
}

function WindowFields({ idPrefix: id, title, onTitle, components, picked, onToggle, start, onStart, startLocked, end, onEnd, problem, silence, onSilence, children }: WindowFieldsProps) {
  return (
    <>
      <FieldRow id={`${id}-title`} label="Title" hint="What is being done, in your users' words: “Upgrading the checkout database”.">
        <input id={`${id}-title`} value={title} onChange={(event) => onTitle(event.target.value)} maxLength={TITLE_MAX} autoComplete="off" className={`${FIELD} w-full`} data-testid="status-maintenance-title" />
      </FieldRow>

      <fieldset className="space-y-1.5">
        <legend className="text-ui font-medium text-ink">Components</legend>
        <div className="space-y-1" data-testid="status-maintenance-components">
          {components.map((component) => (
            <label key={component.id} className="flex items-center gap-2 text-ui text-ink">
              <input type="checkbox" checked={picked.includes(component.id)} onChange={() => onToggle(component.id)} className="h-4 w-4 rounded border-border-strong" />
              {component.name}
              {component.description && <span className="text-meta text-ink-muted">{component.description}</span>}
            </label>
          ))}
        </div>
        <p className="text-meta text-ink-muted">The components the work affects. While it is in progress the status page shows them as under maintenance.</p>
      </fieldset>

      <div className="grid gap-3 sm:grid-cols-2">
        <FieldRow id={`${id}-start`} label="Starts" hint={startLocked}>
          <input
            id={`${id}-start`}
            type="datetime-local"
            value={start}
            onChange={(event) => onStart(event.target.value)}
            disabled={!!startLocked}
            className={`${FIELD} w-full`}
            data-testid="status-maintenance-start"
          />
        </FieldRow>
        <FieldRow id={`${id}-end`} label="Ends">
          <input id={`${id}-end`} type="datetime-local" value={end} onChange={(event) => onEnd(event.target.value)} className={`${FIELD} w-full`} data-testid="status-maintenance-end" />
        </FieldRow>
      </div>
      <p className={`text-meta ${problem ? "text-danger-ink" : "text-ink-muted"}`} data-testid="status-maintenance-times-hint">
        {problem ?? `In your time zone (${localZone()}). A window is at most 7 days long.`}
      </p>

      {children}

      <label className="flex items-start gap-2 text-ui text-ink">
        <input type="checkbox" checked={silence} onChange={(event) => onSilence(event.target.checked)} className="mt-0.5 h-4 w-4 rounded border-border-strong" data-testid="status-maintenance-silence" />
        <span>
          Silence uptime alerts during the window
          <span className="block text-meta text-ink-muted">The uptime checks of these components don't page anyone from its start to its end. The silence is made when the window is published.</span>
        </span>
      </label>
    </>
  );
}

/** The fields of a window the edit dialog changes. */
type WindowField = "title" | "components" | "start" | "end" | "silence";

const toggleIn = (componentId: string) => (current: string[]) => (current.includes(componentId) ? current.filter((c) => c !== componentId) : [...current, componentId]);

// ── Schedule ────────────────────────────────────────────────────────────────

export interface ScheduleMaintenanceDialogProps {
  open: boolean;
  onClose: () => void;
  environmentId: string;
  components: readonly StatusPageComponent[];
  onScheduled: (maintenance: StatusMaintenance) => void;
}

export function ScheduleMaintenanceDialog({ open, onClose, environmentId, components, onScheduled }: ScheduleMaintenanceDialogProps) {
  const id = useId();
  const write = useStatusWrite("maintenance");
  const [title, setTitle] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [start, setStart] = useState("");
  const [end, setEnd] = useState("");
  const [body, setBody] = useState("");
  const [silence, setSilence] = useState(true);

  useEffect(() => {
    if (!open) return;
    // The next whole hour, for an hour: a starting point the person moves.
    const next = Math.ceil((Date.now() + 1) / HOUR) * HOUR;
    setTitle("");
    setPicked([]);
    setStart(toLocalInput(next));
    setEnd(toLocalInput(next + HOUR));
    setBody("");
    setSilence(true);
    write.clearError();
    // Reset once per opening; `write` is stable for the dialog's life.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const startMs = fromLocalInput(start);
  const endMs = fromLocalInput(end);
  const problem = windowProblem(startMs, endMs, Date.now());
  const canSubmit = title.trim() !== "" && picked.length > 0 && body.trim() !== "" && !problem && !write.pending;
  const submit = async () => {
    if (startMs === null || endMs === null) return;
    const res = await write.run((calls) =>
      calls.scheduleMaintenance({
        environmentId,
        title: title.trim(),
        componentIds: picked,
        startsAt: timestampFromMs(startMs),
        endsAt: timestampFromMs(endMs),
        body: body.trim(),
        silenceAlerts: silence,
      })
    );
    if (res?.maintenance) onScheduled(res.maintenance);
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Schedule maintenance"
      description="This drafts the window and its first update. Nothing is public until a person publishes that update."
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => void submit()} disabled={!canSubmit} loading={write.pending} data-testid="status-schedule-submit">
            Save draft
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (canSubmit) void submit();
        }}
      >
        <WindowFields
          idPrefix={id}
          title={title}
          onTitle={setTitle}
          components={components}
          picked={picked}
          onToggle={(componentId) => setPicked(toggleIn(componentId))}
          start={start}
          onStart={setStart}
          end={end}
          onEnd={setEnd}
          problem={start || end ? problem : null}
          silence={silence}
          onSilence={setSilence}
        >
          <FieldRow id={`${id}-body`} label="What to tell your users" hint="The first update, announcing the window. Plain text; a blank line starts a paragraph.">
            <textarea id={`${id}-body`} value={body} onChange={(event) => setBody(event.target.value)} rows={4} maxLength={BODY_MAX} className={TEXTAREA} data-testid="status-maintenance-body" />
          </FieldRow>
        </WindowFields>
        <FormError message={write.error} />
      </form>
    </Modal>
  );
}

// ── Edit ────────────────────────────────────────────────────────────────────

export interface EditMaintenanceDialogProps {
  open: boolean;
  onClose: () => void;
  /** The window as the page now holds it: a conflict refetches it, and the next save names its revision. */
  maintenance: StatusMaintenance;
  components: readonly StatusPageComponent[];
  onSaved: (maintenance: StatusMaintenance) => void;
}

export function EditMaintenanceDialog({ open, onClose, maintenance, components, onSaved }: EditMaintenanceDialogProps) {
  const outside = usePageSeenOutside();
  const id = useId();
  const write = useStatusWrite("maintenance");
  const [title, setTitle] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [start, setStart] = useState("");
  const [end, setEnd] = useState("");
  const [silence, setSilence] = useState(false);
  // What the person edited since the dialog opened: only these are sent, and only these survive a refetch.
  const [edited, setEdited] = useState<ReadonlySet<WindowField>>(() => new Set());
  const touch = (field: WindowField) => setEdited((prev) => (prev.has(field) ? prev : new Set(prev).add(field)));

  // Each field the person has not edited shows the window as it now is: on opening, and after a refetch (a
  // conflict reads the window another writer changed), so a retry never sends back the values it replaced.
  const follow = (skip: ReadonlySet<WindowField>) => {
    if (!skip.has("title")) setTitle(maintenance.title);
    if (!skip.has("components")) setPicked([...maintenance.componentIds]);
    if (!skip.has("start")) setStart(toLocalInput(tsMs(maintenance.startsAt) ?? Date.now()));
    if (!skip.has("end")) setEnd(toLocalInput(tsMs(maintenance.endsAt) ?? Date.now()));
    if (!skip.has("silence")) setSilence(maintenance.silenceAlerts);
  };
  useEffect(() => {
    if (!open) return;
    setEdited(new Set());
    follow(new Set());
    write.clearError();
    // Once per opening; the refetch effect below follows the window after that.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);
  useEffect(() => {
    if (open) follow(edited);
    // Only when the window itself changes: an edit of a field must not re-read the others.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [maintenance]);

  const started = maintenance.status !== StatusMaintenanceStatus.SCHEDULED;
  const startMs = fromLocalInput(start);
  const endMs = fromLocalInput(end);
  // The inputs hold minutes: a time is changed only when its minute is.
  const minute = (ms: number | null) => (ms === null ? null : Math.floor(ms / 60_000));
  const was = { start: minute(tsMs(maintenance.startsAt)), end: minute(tsMs(maintenance.endsAt)) };
  // Only what the person edited, and only where it differs from the window as it now is.
  const change = {
    title: edited.has("title") && title.trim() !== maintenance.title ? title.trim() : undefined,
    startsAt: edited.has("start") && !started && minute(startMs) !== was.start && startMs !== null ? startMs : undefined,
    endsAt: edited.has("end") && minute(endMs) !== was.end && endMs !== null ? endMs : undefined,
    componentIds:
      edited.has("components") && (picked.length !== maintenance.componentIds.length || picked.some((c) => !maintenance.componentIds.includes(c))) ? picked : undefined,
    silenceAlerts: edited.has("silence") && silence !== maintenance.silenceAlerts ? silence : undefined,
  };
  const changed = Object.values(change).some((value) => value !== undefined);
  const timesChanged = change.startsAt !== undefined || change.endsAt !== undefined;
  const problem = timesChanged ? windowProblem(startMs, endMs, Date.now()) : null;
  const canSubmit = changed && title.trim() !== "" && picked.length > 0 && !problem && !write.pending;

  const submit = async () => {
    const res = await write.run((calls) =>
      calls.updateMaintenance({
        maintenanceId: maintenance.id,
        expectedRevision: maintenance.revision,
        title: change.title,
        startsAt: change.startsAt !== undefined ? timestampFromMs(change.startsAt) : undefined,
        endsAt: change.endsAt !== undefined ? timestampFromMs(change.endsAt) : undefined,
        componentIds: change.componentIds ?? [],
        silenceAlerts: change.silenceAlerts,
      })
    );
    if (res?.maintenance) onSaved(res.maintenance);
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Edit maintenance window"
      description={
        maintenance.publishedAt
          ? audienceWords(outside).windowEditPublished
          : "It is a draft: nothing is public until a person publishes its first update."
      }
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => void submit()} disabled={!canSubmit} loading={write.pending} data-testid="status-edit-maintenance-submit">
            Save changes
          </Button>
        </>
      }
    >
      <form
        className="space-y-4"
        onSubmit={(event) => {
          event.preventDefault();
          if (canSubmit) void submit();
        }}
      >
        <WindowFields
          idPrefix={id}
          title={title}
          onTitle={(value) => {
            touch("title");
            setTitle(value);
          }}
          components={components}
          picked={picked}
          onToggle={(componentId) => {
            touch("components");
            setPicked(toggleIn(componentId));
          }}
          start={start}
          onStart={(value) => {
            touch("start");
            setStart(value);
          }}
          startLocked={started ? "It has started, so its start no longer moves. To stop early, end it now." : undefined}
          end={end}
          onEnd={(value) => {
            touch("end");
            setEnd(value);
          }}
          problem={problem}
          silence={silence}
          onSilence={(value) => {
            touch("silence");
            setSilence(value);
          }}
        />
        <FormError message={write.error} />
      </form>
    </Modal>
  );
}
