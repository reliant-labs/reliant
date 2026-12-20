// Copyright (c) 2026 Reliant Labs

/**
 * What the managed service's public status summary says, and whether the app
 * should tell the person about it.
 *
 * The control plane publishes `GET <CONTROL_PLANE_API_URL>/status/v1/summary.json`
 * (control-plane docs/observability/status-page.md, "The contract (version
 * 1)"), the same document status.reliantlabs.io renders. Within version 1
 * fields are only ever added, so this module reads the few it needs and
 * ignores every other one; anything it cannot read means "no news", never an
 * error the person sees.
 *
 *   parseStatusSummary  the document, defensively: null when it is not a
 *                       version-1 summary at all
 *   statusNoticeFor     what to say: null while everything is operational or
 *                       unknown (a summary that cannot see its probes is not
 *                       an outage), else the affected components and the key
 *                       a dismissal is remembered under
 *   watchSystemStatus   the gentle poll: at start, every few minutes, and when
 *                       the window comes back, never while it is hidden
 *
 * The endpoints (whether there is a status page at all) are the control
 * plane's: services/controlPlane/systemStatus.ts. The notice is
 * components/SystemStatusWatch.tsx.
 */

/** A component's or the whole service's state, as the summary words it. */
export type SystemState = "operational" | "degraded" | "outage" | "unknown";

const STATES: readonly SystemState[] = ["operational", "degraded", "outage", "unknown"];

export interface StatusComponent {
  id: string;
  name: string;
  status: SystemState;
}

/**
 * An incident a person wrote and published (forge docs/proposals/status-page.md
 * §4). This is the app's own shape, not the wire's: see parsePostedIncidents.
 */
export interface PostedIncident {
  id: string;
  title: string;
  /** The incident's lifecycle step as published (investigating, identified, monitoring, …). */
  status: string;
  /** The newest published update's text, when there is one. */
  latestUpdate?: string;
  /** When the newest update was published (ISO 8601): a new update brings a dismissed notice back. */
  updatedAt?: string;
}

export interface StatusSummary {
  status: SystemState;
  components: StatusComponent[];
  postedIncidents: PostedIncident[];
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function stateOf(value: unknown): SystemState {
  return STATES.includes(value as SystemState) ? (value as SystemState) : "unknown";
}

/**
 * The summary document, or null when `doc` is not one this app can read (not
 * an object, or a `version` other than 1). Unknown fields are ignored; a
 * component without a string id and name is skipped; an unknown state reads
 * as "unknown".
 */
export function parseStatusSummary(doc: unknown): StatusSummary | null {
  if (!isRecord(doc)) return null;
  if (doc.version !== undefined && doc.version !== 1) return null;
  const components = Array.isArray(doc.components)
    ? doc.components.flatMap((raw): StatusComponent[] =>
        isRecord(raw) && typeof raw.id === "string" && raw.id !== "" && typeof raw.name === "string"
          ? [{ id: raw.id, name: raw.name || raw.id, status: stateOf(raw.status) }]
          : [],
      )
    : [];
  return { status: stateOf(doc.status), components, postedIncidents: parsePostedIncidents(doc) };
}

/**
 * The incidents people posted (summary.json `posted_incidents`, contract v1,
 * additive: control-plane docs/observability/status-page.md; forge
 * docs/proposals/status-page.md §4), as PostedIncident. The control plane
 * lists them open first, then newest started, at most 50, each with its
 * published updates oldest first:
 *
 *   {id, title, impact, status, components[], started_at, resolved_at?,
 *    updates: [{at, status, body}]}
 *
 * The newest update (the last) is `latestUpdate` and its `at` is
 * `updatedAt`, so a new update brings a dismissed notice back. An entry
 * without a string id and title is skipped; a document without the field (a
 * control plane before it), or with anything but a list there, has none.
 * Resolved incidents are read too (the page keeps them 90 days);
 * statusNoticeFor speaks only of the open ones.
 */
export function parsePostedIncidents(doc: Record<string, unknown>): PostedIncident[] {
  const raw = doc.posted_incidents;
  if (!Array.isArray(raw)) return [];
  return raw.flatMap((entry): PostedIncident[] => {
    if (!isRecord(entry) || typeof entry.id !== "string" || entry.id === "" || typeof entry.title !== "string" || entry.title === "") return [];
    const updates = Array.isArray(entry.updates) ? entry.updates.filter(isRecord) : [];
    const newest = updates.at(-1);
    return [
      {
        id: entry.id,
        title: entry.title,
        status: typeof entry.status === "string" ? entry.status : "",
        ...(newest && typeof newest.body === "string" && newest.body !== "" ? { latestUpdate: newest.body } : {}),
        ...(newest && typeof newest.at === "string" && newest.at !== "" ? { updatedAt: newest.at } : {}),
      },
    ];
  });
}

/** What the app tells the person while the service is not fully operational. */
export interface StatusNotice {
  /** The worse of the two: "outage" when anything is down, else "degraded". */
  severity: "degraded" | "outage";
  /** The components reported degraded or down, in the summary's order. */
  affected: StatusComponent[];
  postedIncidents: PostedIncident[];
  /**
   * Names this exact state. A dismissed notice stays dismissed while the key
   * is the same and comes back when it changes (another component, a state
   * change, a new posted update).
   */
  key: string;
}

/**
 * The notice for `summary`, or null when there is nothing to say: every
 * component operational or unknown, no open posted incident, and an overall state
 * of operational or unknown. "unknown" alone never raises a notice: it means
 * the summary cannot see its probes, not that anything is down.
 */
export function statusNoticeFor(summary: StatusSummary | null): StatusNotice | null {
  if (!summary) return null;
  const affected = summary.components.filter((c) => c.status === "degraded" || c.status === "outage");
  // A resolved incident stays on the page for 90 days; the app speaks only of the open ones.
  const posted = summary.postedIncidents.filter((incident) => incident.status !== "resolved");
  const overallBad = summary.status === "degraded" || summary.status === "outage";
  if (affected.length === 0 && posted.length === 0 && !overallBad) return null;
  const severity = summary.status === "outage" || affected.some((c) => c.status === "outage") ? "outage" : "degraded";
  const key = [
    severity,
    affected.map((c) => `${c.id}:${c.status}`).join(","),
    posted.map((i) => `${i.id}:${i.status}:${i.updatedAt ?? ""}`).join(","),
  ].join("|");
  return { severity, affected, postedIncidents: posted, key };
}

// ── Dismissal ───────────────────────────────────────────────────────────────

const DISMISSED_KEY = "reliant.systemStatus.dismissed";

/** The key of the notice the person dismissed last, if any. */
export function dismissedStatusKey(): string | null {
  try {
    return localStorage.getItem(DISMISSED_KEY);
  } catch {
    return null;
  }
}

/** Remember that the notice for `key` was dismissed (one at a time: a new state replaces it). */
export function rememberStatusDismissed(key: string): void {
  try {
    localStorage.setItem(DISMISSED_KEY, key);
  } catch {
    // Storage unavailable: the notice comes back on the next page load, nothing worse.
  }
}

/** An observed recovery ends the dismissed outage, even if the next one has the same key. */
export function clearStatusDismissed(): void {
  try {
    localStorage.removeItem(DISMISSED_KEY);
  } catch {
    // Storage unavailable: do not interrupt status polling.
  }
}

// ── The poll ────────────────────────────────────────────────────────────────

/** Every 3 minutes: the summary is rebuilt at most once a minute, and an outage is not news by the second. */
export const STATUS_POLL_INTERVAL_MS = 3 * 60_000;
/** A focus or visibility change reads again only when the last read is this old. */
export const STATUS_MIN_GAP_MS = 60_000;

export interface SystemStatusWatchOptions {
  /** Reads the summary; may throw or reject, which is "no news". */
  fetchSummary: () => Promise<StatusSummary | null>;
  /** Told every summary read successfully (also when nothing changed). */
  onSummary: (summary: StatusSummary) => void;
  intervalMs?: number;
  minGapMs?: number;
  now?: () => number;
}

/**
 * Starts watching; returns the function that stops it. One read at a time,
 * none while the document is hidden, and a failed or unreadable read changes
 * nothing (the last summary stands).
 */
export function watchSystemStatus(opts: SystemStatusWatchOptions): () => void {
  const {
    fetchSummary,
    onSummary,
    intervalMs = STATUS_POLL_INTERVAL_MS,
    minGapMs = STATUS_MIN_GAP_MS,
    now = Date.now,
  } = opts;

  let stopped = false;
  let inFlight = false;
  let lastCheck = Number.NEGATIVE_INFINITY;

  const check = async () => {
    if (stopped || inFlight || document.visibilityState === "hidden") return;
    if (now() - lastCheck < minGapMs) return;
    lastCheck = now();
    inFlight = true;
    try {
      const summary = await fetchSummary().catch(() => null);
      if (!stopped && summary) onSummary(summary);
    } finally {
      inFlight = false;
    }
  };

  const onWake = () => void check();
  window.addEventListener("focus", onWake);
  document.addEventListener("visibilitychange", onWake);
  const timer = setInterval(onWake, intervalMs);
  void check();

  return () => {
    stopped = true;
    window.removeEventListener("focus", onWake);
    document.removeEventListener("visibilitychange", onWake);
    clearInterval(timer);
  };
}
