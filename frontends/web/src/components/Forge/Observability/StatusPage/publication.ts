// Copyright (c) 2026 Reliant Labs

/**
 * WHO CAN SEE THIS STATUS PAGE: GetStatusPage's `publication`, read into the
 * one state the visibility card shows. Pure, so every row of the table is
 * tested without rendering (and a mutation of any branch fails a test).
 *
 * The contract is control-plane's StatusService (services/status/v1/
 * status.proto, PUBLISHING and StatusPagePublication): every environment that
 * declares a page has a private one; a person publishes it; the publisher
 * then writes it, and a public page is LIVE only once `last_written_at` is
 * set. An unpublish clears `last_written_at` again once the files are gone.
 *
 * THE RISK IS A PERSON BELIEVING A PRIVATE PAGE IS LIVE, OR A PUBLIC ONE
 * PRIVATE. So every state that is not proven is shown as the more cautious
 * one, never the hopeful one:
 *
 *   publication absent                  "unavailable" (an older control plane:
 *                                       nothing it runs can make a page public)
 *   private, publishing off             "unavailable" (Preview still works)
 *   private, never written              "private"
 *   private, last_written_at SET        "going-offline": its files are still
 *                                       there for about a minute; never plain
 *                                       Private until they are removed. Publish
 *                                       is offered (undoing a mistaken
 *                                       unpublish: publishing again before the
 *                                       removal pass keeps the page whole)
 *   public, last_written_at unset       "publishing": not live yet, even when
 *                                       url is set (it can still answer 404)
 *   public, written                     "public", with what visitors see now:
 *                                       the last update failed, the page has
 *                                       aged into "Status unavailable" (12
 *                                       minutes after its last write) or will
 *                                       (publishing switched off), the release
 *                                       no longer declares it
 *   visibility UNSPECIFIED              "unknown": the server did not say;
 *                                       neither Private nor Public is claimed
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { timestampMs } from "@bufbuild/protobuf/wkt";

import { StatusPageVisibility, type StatusPagePublication } from "@/gen/controlplane/services/status/v1/status_pb";
import { hasErrorReason } from "@/lib/errorReasons";

/** How long after its last write a public page answers "Status unavailable" (status.proto, publishing_available). */
export const STALE_AFTER_MS = 12 * 60_000;

/** How long an unpublished page may still open, and a new publish take to go live: the publisher's pass. */
export const OFFLINE_DELAY = "within about a minute";

/** One address a public page answers on: the hostname as people type it, and the link to it. */
export interface PageAddress {
  host: string;
  href: string;
}

/** What visitors see on a live page, when it is not simply its latest version. */
export type VisitorView =
  /** The latest version. */
  | { kind: "current" }
  /** The last version, which ages into "Status unavailable" at `unavailableAtMs` (publishing is off, or the last write failed). */
  | { kind: "aging"; unavailableAtMs: number }
  /** "Status unavailable": the last write is more than 12 minutes old. */
  | { kind: "unavailable" };

export type PublicationState =
  /**
   * The page cannot be made public here. `supported` false: an older control
   * plane without publication at all, so there is no Preview either (that
   * rpc came with the field). `neverPublished` (here and in "private") is
   * only the server's word: a publication at revision 0, never inferred
   * from an absent one.
   */
  | { kind: "unavailable"; supported: boolean; neverPublished: boolean; revision: bigint }
  | { kind: "private"; neverPublished: boolean; revision: bigint }
  | { kind: "going-offline"; revision: bigint; addresses: PageAddress[]; publishingAvailable: boolean }
  /** Published, not written yet. `stuck`: publishing is off here, so it will not be written until it is on again. */
  | { kind: "publishing"; stuck: boolean; revision: bigint; addresses: PageAddress[]; publishedAtMs: number | null; publishedBy: string }
  | {
      kind: "public";
      revision: bigint;
      /** The address shown: the first custom hostname, else the platform url. */
      address: PageAddress | null;
      /** Every other address it answers on ("Also at"). */
      alsoAt: PageAddress[];
      writtenAtMs: number;
      publishedAtMs: number | null;
      publishedBy: string;
      /** The publisher's own sentence about its last failed pass; already safe to show. "" when it did not fail. */
      lastError: string;
      declarationMissing: boolean;
      publishingAvailable: boolean;
      visitors: VisitorView;
    }
  | { kind: "unknown"; revision: bigint };

const tsOf = (ts: Parameters<typeof timestampMs>[0] | undefined): number | null => (ts ? timestampMs(ts) : null);

/** A hostname or url as a link and the name people type: "status.acme.com". */
export function addressOf(hostOrUrl: string): PageAddress | null {
  const raw = hostOrUrl.trim();
  if (!raw) return null;
  try {
    const url = new URL(raw.includes("://") ? raw : `https://${raw}`);
    if (url.protocol !== "https:" && url.protocol !== "http:") return null;
    return { host: url.host, href: url.href };
  } catch {
    return null;
  }
}

/**
 * Every address the page answers on, in the order shown: its custom domains
 * first (only the ones serving it: status.proto custom_hostnames), then the
 * platform address. Duplicates are left out.
 */
export function pageAddresses(publication: Pick<StatusPagePublication, "customHostnames" | "url" | "hostname">): PageAddress[] {
  const out: PageAddress[] = [];
  for (const candidate of [...publication.customHostnames, publication.url || publication.hostname]) {
    const address = addressOf(candidate);
    if (address && !out.some((seen) => seen.host === address.host)) out.push(address);
  }
  return out;
}

/** What visitors of a live page see at `now`. */
export function visitorView(writtenAtMs: number, publishingAvailable: boolean, lastError: string, now: number): VisitorView {
  const unavailableAtMs = writtenAtMs + STALE_AFTER_MS;
  if (now >= unavailableAtMs) return { kind: "unavailable" };
  if (!publishingAvailable || lastError !== "") return { kind: "aging", unavailableAtMs };
  return { kind: "current" };
}

/** The visibility card's state for `publication` (absent on an older control plane) at `now`. */
export function publicationState(publication: StatusPagePublication | undefined, now: number): PublicationState {
  // No publication says nothing about the page's past: never claim it was never published.
  if (!publication) return { kind: "unavailable", supported: false, neverPublished: false, revision: 0n };
  const revision = BigInt(publication.revision);
  const neverPublished = revision === 0n;
  const writtenAtMs = tsOf(publication.lastWrittenAt);
  const addresses = pageAddresses(publication);

  switch (publication.visibility) {
    case StatusPageVisibility.PRIVATE:
      // Its files are still served until the publisher removes them, whatever else is true.
      if (writtenAtMs !== null) return { kind: "going-offline", revision, addresses, publishingAvailable: publication.publishingAvailable };
      if (!publication.publishingAvailable) return { kind: "unavailable", supported: true, neverPublished, revision };
      return { kind: "private", neverPublished, revision };
    case StatusPageVisibility.PUBLIC: {
      const publishedAtMs = tsOf(publication.publishedAt);
      if (writtenAtMs === null) {
        return { kind: "publishing", stuck: !publication.publishingAvailable, revision, addresses, publishedAtMs, publishedBy: publication.publishedBy };
      }
      const [address = null, ...alsoAt] = addresses;
      return {
        kind: "public",
        revision,
        address,
        alsoAt,
        writtenAtMs,
        publishedAtMs,
        publishedBy: publication.publishedBy,
        lastError: publication.lastError.trim(),
        declarationMissing: publication.declarationMissing,
        publishingAvailable: publication.publishingAvailable,
        visitors: visitorView(writtenAtMs, publication.publishingAvailable, publication.lastError.trim(), now),
      };
    }
    default:
      return { kind: "unknown", revision };
  }
}

/**
 * Whether anything written on the page may be seen outside the organization
 * now or within a minute: every state but a page known to be private (and
 * not being taken offline). The incident and maintenance dialogs say
 * "within about a minute" only when this is true; an older control plane
 * (no publication) keeps that wording, the cautious one.
 */
export function mayBeSeenOutside(state: PublicationState): boolean {
  switch (state.kind) {
    case "private":
      return false;
    case "unavailable":
      return !state.supported;
    default:
      return true;
  }
}

/** Whether the page is answering visitors with its own content: live, and not aged into "Status unavailable". */
export const isLive = (state: PublicationState): boolean => state.kind === "public" && state.visitors.kind !== "unavailable";

/** Whether the card's state changes by itself soon (the page is re-read often while it does). */
export const isTransitional = (state: PublicationState): boolean =>
  state.kind === "going-offline" || (state.kind === "publishing" && !state.stuck) || (state.kind === "public" && state.visitors.kind === "aging");

/**
 * Whether Publish may be offered: known private with publishing on, or being
 * taken offline with publishing on (undoing a mistaken unpublish). A person's
 * rights are the caller's to check.
 */
export const canOfferPublish = (state: PublicationState): boolean => state.kind === "private" || (state.kind === "going-offline" && state.publishingAvailable);

/** How long "being taken offline" may last before the card says it is taking longer than usual. */
export const OFFLINE_SLOW_AFTER_MS = 3 * 60_000;

/** Whether Unpublish may be offered: the page is, or is becoming, public. Unpublishing always works (status.proto). */
export const canOfferUnpublish = (state: PublicationState): boolean => state.kind === "publishing" || state.kind === "public" || state.kind === "unknown";

/** Whether Preview may be offered: PreviewStatusPage came with publication, so not on an older control plane. */
export const canPreview = (state: PublicationState): boolean => !(state.kind === "unavailable" && !state.supported);

/**
 * Whether a custom domain may be pointed at this page (`@status`): the
 * control plane says it publishes pages. An older one has no publication; one
 * with publishing off cannot make the page public, so a domain bound to it
 * would serve nothing.
 */
export const canTargetDomain = (publication: StatusPagePublication | undefined): boolean => !!publication && publication.publishingAvailable;

// ── Refusals ────────────────────────────────────────────────────────────────

/**
 * Why a publish or unpublish was refused, from the reason the server names
 * (lib/errorReasons), never its prose. Each refusal still possible after the
 * click gets its own plain sentence (publicationRefusalText); a storage or
 * transport failure is never shown raw.
 */
export type PublicationRefusal =
  /**
   * status_page_limit: the org's free public page is in use. The dialog runs
   * inside Reliant, so it links the app's own billing settings; the link the
   * server also sends (x-forge-error-action-url) is for clients outside it.
   */
  | { kind: "page-limit" }
  /** status_revision_conflict: the publication moved since it was read; it is re-read and the person decides again. */
  | { kind: "conflict" }
  /** console_session_required: a CLI login, a token or an agent acting for the person. */
  | { kind: "session-required" }
  /** status_publishing_unavailable: publishing is off on this control plane. */
  | { kind: "publishing-unavailable" }
  /** claimable_ineligible: an unclaimed deploy's organization. */
  | { kind: "claim-first" }
  /** status_page_taken_down / status_page_app_moved: never published again. */
  | { kind: "taken-down" }
  | { kind: "app-moved" }
  /**
   * status_page_app_deletion_scheduled: the app's deletion is scheduled. Not
   * now, unlike taken-down and app-moved: once the deletion is cancelled the
   * page can be made public again, by a person (it doesn't come back by itself).
   */
  | { kind: "app-deletion-scheduled" }
  /** status_page_not_declared: the release no longer declares a page. */
  | { kind: "not-declared" }
  /** PermissionDenied / Unauthenticated without a reason: no status:publish. */
  | { kind: "denied" }
  /** Unimplemented: a control plane without these rpcs. */
  | { kind: "not-served" }
  /** Anything else: the control plane did not answer, or answered something this page does not know. */
  | { kind: "failed" };

export function publicationRefusal(error: unknown): PublicationRefusal {
  if (hasErrorReason(error, "status_page_limit")) return { kind: "page-limit" };
  if (hasErrorReason(error, "status_revision_conflict")) return { kind: "conflict" };
  if (hasErrorReason(error, "console_session_required")) return { kind: "session-required" };
  if (hasErrorReason(error, "status_publishing_unavailable")) return { kind: "publishing-unavailable" };
  if (hasErrorReason(error, "claimable_ineligible")) return { kind: "claim-first" };
  if (hasErrorReason(error, "status_page_taken_down")) return { kind: "taken-down" };
  if (hasErrorReason(error, "status_page_app_moved")) return { kind: "app-moved" };
  if (hasErrorReason(error, "status_page_app_deletion_scheduled")) return { kind: "app-deletion-scheduled" };
  if (hasErrorReason(error, "status_page_not_declared")) return { kind: "not-declared" };
  if (error instanceof ConnectError) {
    if (error.code === Code.PermissionDenied || error.code === Code.Unauthenticated) return { kind: "denied" };
    if (error.code === Code.Unimplemented) return { kind: "not-served" };
  }
  return { kind: "failed" };
}

/** The refusal in the page's words. `action` is what was asked. Never the server's raw text. */
export function publicationRefusalText(refusal: PublicationRefusal, action: "publish" | "unpublish"): string {
  switch (refusal.kind) {
    case "page-limit":
      return "Your organization gets one public status page free, and another environment is using it. Set up Reliant Cloud billing to make this one public too, or make the other private first.";
    case "conflict":
      return action === "publish"
        ? "Someone else made this page public or private while you were deciding, so nothing changed. It now shows the latest: check it, then decide again."
        : "Someone else changed this page while you were deciding, so nothing changed. It now shows the latest: check it, then decide again.";
    case "session-required":
      return `Only a person signed in to the console in a browser can ${action === "publish" ? "make a status page public" : "make a status page private"}. This session can't (a CLI login, a token, or an agent acting for you): open the console in your browser and do it there.`;
    case "publishing-unavailable":
      return "Publishing isn't available on this control plane yet, so the page stays private.";
    case "claim-first":
      return "This app's organization hasn't been claimed yet. Claim it first, then make its status page public.";
    case "taken-down":
      return "Reliant took this status page down, and it can't be made public again. Contact support@reliantlabs.io if you think that is a mistake.";
    case "app-moved":
      return "This app moved to another organization, so this environment's status page can't be made public again.";
    case "app-deletion-scheduled":
      return "This app is scheduled for deletion, so its status page can't be public. Cancel the deletion first, then make the page public again: it doesn't come back by itself.";
    case "not-declared":
      return "This environment's current release doesn't declare a status page, so it can't be made public. Deploy a release that declares one.";
    case "denied":
      return `You don't have permission to make this status page ${action === "publish" ? "public" : "private"}: it needs status:publish.`;
    case "not-served":
      return "This control plane can't make status pages public yet.";
    default:
      // The request may still have been applied (a timeout): never say which way it went, show the re-read state.
      return "The control plane didn't answer, so this page may or may not have changed. It now shows the latest: check it before you try again.";
  }
}
