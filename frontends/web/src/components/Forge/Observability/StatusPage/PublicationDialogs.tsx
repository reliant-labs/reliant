// Copyright (c) 2026 Reliant Labs

/**
 * The visibility card's dialogs, one Modal each:
 *
 *   PublishDialog    "Make this status page public?": in plain words what
 *                    becomes public (the page's title and links, each
 *                    component by name, whether it works now and 90 days of
 *                    uptime, every incident and maintenance update already
 *                    published and each one from now on) and what never does.
 *                    A refusal is said in the dialog: the org's free page in
 *                    use (Set up billing, for an org owner or admin; who can,
 *                    for anyone else), a changed revision (the
 *                    page is re-read and the person decides again), no
 *                    browser session, publishing off, an unclaimed org.
 *   UnpublishDialog  "Take this status page offline?": the addresses that
 *                    stop working within about a minute, and that both are
 *                    kept, so publishing again brings the page back at the
 *                    same place with no new domain setup.
 *   PreviewDialog    PreviewStatusPage's index.html, UNTOUCHED, in a
 *                    sandboxed frame (no scripts, an opaque origin): no
 *                    console CSS, no rewriting. That is what lets it say
 *                    "exactly".
 *   RevisionsDialog  ListStatusRevisions: every publish, unpublish and
 *                    written document, newest first.
 *
 * Focus opens on the safe choice: Cancel in the publish dialog, "Keep it
 * public" in the unpublish dialog. Nothing is retried by itself.
 */

import { useEffect, useRef, useState, type ReactNode } from "react";
import { Check, Lock, TriangleAlert } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Modal from "@/components/forge-ui/modal";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { StatusPageRevisionAction, type StatusPageComponent } from "@/gen/controlplane/services/status/v1/status_pb";
import { useMemberEmails, usePublicationWrite, useStatusPagePreview, useStatusRevisions } from "@/hooks/status-queries";
import { useGoToBilling } from "@/hooks/useGoToBilling";
import { useActiveOrg } from "@/hooks/useOrgs";
import { useOrgScope } from "@/lib/orgScope";
import { canAdministerMembers } from "@/services/controlPlane/members";

import { formatWhen } from "../format";
import { canOfferPublish, publicationRefusalText, type PageAddress, type PublicationState } from "./publication";
import { tsMs } from "./statusModel";

/** "Website, API, Checkout and Search". */
export function namesSentence(names: readonly string[]): string {
  if (names.length <= 1) return names[0] ?? "";
  return `${names.slice(0, -1).join(", ")} and ${names.at(-1)}`;
}

function RefusalAlert({ text }: { text: string }) {
  return (
    <p role="alert" className="text-meta text-danger-ink" data-testid="status-publication-error">
      {text}
    </p>
  );
}

// ── Publish ─────────────────────────────────────────────────────────────────

/**
 * The org's free public page is in use. This runs inside Reliant, so Set up
 * billing is the app's own billing settings (the hosting tab, carrying this
 * page as the way back), never a link out of an error. Billing is an org
 * owner's or admin's to set up: anyone else is told who can, as the queued
 * deploy banner does, rather than sent to a purchase they may not make.
 */
function PageLimitDialog({ open, onClose, text }: { open: boolean; onClose: () => void; text: string }) {
  const { active } = useActiveOrg();
  const canSetUp = canAdministerMembers(active?.role);
  const goToBilling = useGoToBilling("status-page", { orgId: useOrgScope().orgId, tab: "hosting" });
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="This page is still private"
      footer={
        <>
          <Button variant="ghost" size="lg" onClick={onClose} autoFocus>
            Close
          </Button>
          {canSetUp && (
            <Button variant="primary" size="lg" onClick={goToBilling} data-testid="status-publish-billing">
              Set up billing
            </Button>
          )}
        </>
      }
    >
      <div role="alert" className="rounded-lg border border-warning-border bg-warning-surface p-4" data-testid="status-publish-refused">
        <div className="flex items-start gap-3">
          <TriangleAlert className="h-5 w-5 shrink-0 text-warning-ink" aria-hidden="true" />
          <div className="text-sm">
            <p className="font-semibold text-warning-ink">Not made public: your free public page is in use</p>
            <p className="mt-1 text-ink">{text}</p>
            {!canSetUp && (
              <p className="mt-1 text-ink" data-testid="status-publish-billing-ask">
                Only an organization owner or admin can set up billing. Ask one to.
              </p>
            )}
          </div>
        </div>
      </div>
    </Modal>
  );
}

export interface PublishDialogProps {
  open: boolean;
  onClose: () => void;
  environmentId: string;
  /** The card's state as the page now holds it: a refusal re-reads it, and the next attempt names its revision. */
  state: PublicationState;
  components: readonly StatusPageComponent[];
  onPreview: () => void;
}

export function PublishDialog({ open, onClose, environmentId, state, components, onPreview }: PublishDialogProps) {
  const write = usePublicationWrite();
  const { clear } = write;
  useEffect(() => {
    if (open) clear();
  }, [open, clear]);

  const refusal = write.refusal;
  const stillPrivate = canOfferPublish(state);
  const revision = state.revision;
  const submit = async () => {
    if (!stillPrivate) return;
    const published = await write.run("publish", environmentId, revision);
    if (published) onClose();
  };

  if (refusal?.kind === "page-limit") return <PageLimitDialog open={open} onClose={onClose} text={publicationRefusalText(refusal, "publish")} />;

  const names = components.map((component) => component.name);
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Make this status page public?"
      description="Anyone on the internet will be able to open it."
      footer={
        <>
          <Button variant="ghost" size="lg" onClick={onClose} autoFocus data-testid="status-publish-cancel">
            Cancel
          </Button>
          <Button variant="primary" size="lg" onClick={() => void submit()} disabled={!stillPrivate || write.pending} loading={write.pending} data-testid="status-publish-page-submit">
            Make public
          </Button>
        </>
      }
    >
      <div className="space-y-4 text-ui text-ink" data-testid="status-publish-page">
        <div className="space-y-2">
          <h3 className="font-medium">What becomes public</h3>
          <ul className="space-y-1.5">
            <Bullet icon={<Check className="h-4 w-4 text-success-ink" aria-hidden="true" />}>
              The page’s title and links, and each component’s name and description{names.length > 0 ? `: ${namesSentence(names)}` : ""}
            </Bullet>
            <Bullet icon={<Check className="h-4 w-4 text-success-ink" aria-hidden="true" />}>Whether each one is working now, and its daily uptime for up to 90 days</Bullet>
            <Bullet icon={<Check className="h-4 w-4 text-success-ink" aria-hidden="true" />}>
              The incidents and maintenance you have already published, with their updates, and every update you publish from now on
            </Bullet>
          </ul>
        </div>
        <div className="space-y-2">
          <h3 className="font-medium">What stays private</h3>
          <ul className="space-y-1.5">
            <Bullet icon={<Lock className="h-4 w-4 text-ink-muted" aria-hidden="true" />}>Drafts, hidden updates, and who wrote or published anything</Bullet>
            <Bullet icon={<Lock className="h-4 w-4 text-ink-muted" aria-hidden="true" />}>Your checks and the addresses they test, errors, response times and alerts</Bullet>
          </ul>
        </div>
        <p>
          <button type="button" onClick={onPreview} className="text-primary-ink underline-offset-2 hover:underline" data-testid="status-publish-preview">
            Preview the page
          </button>{" "}
          to see exactly what goes out.
        </p>
        <p className="text-meta text-ink-muted">It goes live within about a minute of being made public.</p>
        {refusal && <RefusalAlert text={publicationRefusalText(refusal, "publish")} />}
      </div>
    </Modal>
  );
}

function Bullet({ icon, children }: { icon: ReactNode; children: ReactNode }) {
  return (
    <li className="flex items-start gap-2">
      <span className="mt-0.5 shrink-0">{icon}</span>
      <span>{children}</span>
    </li>
  );
}

// ── Unpublish ───────────────────────────────────────────────────────────────

export interface UnpublishDialogProps {
  open: boolean;
  onClose: () => void;
  environmentId: string;
  envName: string;
  state: PublicationState;
}

/** The addresses a page answers on, or will once written. */
function addressesOf(state: PublicationState): PageAddress[] {
  if (state.kind === "public") return state.address ? [state.address, ...state.alsoAt] : state.alsoAt;
  if (state.kind === "publishing" || state.kind === "going-offline") return state.addresses;
  return [];
}

export function UnpublishDialog({ open, onClose, environmentId, envName, state }: UnpublishDialogProps) {
  const write = usePublicationWrite();
  const { clear } = write;
  useEffect(() => {
    if (open) clear();
  }, [open, clear]);

  const addresses = addressesOf(state);
  const stillPublic = state.kind === "public" || state.kind === "publishing" || state.kind === "unknown";
  const revision = state.revision;
  const declarationMissing = state.kind === "public" && state.declarationMissing;
  const submit = async () => {
    if (!stillPublic) return;
    const done = await write.run("unpublish", environmentId, revision);
    if (done) onClose();
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="Take this status page offline?"
      footer={
        <>
          <Button variant="ghost" size="lg" onClick={onClose} autoFocus data-testid="status-unpublish-keep">
            Keep it public
          </Button>
          <Button variant="danger" size="lg" onClick={() => void submit()} disabled={!stillPublic || write.pending} loading={write.pending} data-testid="status-unpublish-submit">
            Unpublish
          </Button>
        </>
      }
    >
      <div className="space-y-3 text-ui text-ink" data-testid="status-unpublish">
        {addresses.length > 0 ? (
          <>
            <p>Within about a minute, {addresses.length === 1 ? "this address stops" : "these addresses stop"} working for everyone:</p>
            <ul className="space-y-1 font-medium">
              {addresses.map((address) => (
                <li key={address.host} className="break-all">
                  {address.host}
                </li>
              ))}
            </ul>
            <p>
              {addresses.length === 1 ? "It is" : "They are"} kept for this page, so making it public again brings it back at the same place, with no new domain setup. Your incidents, maintenance and
              history stay here, visible only to your organization.
            </p>
          </>
        ) : (
          <p>Within about a minute, the page stops opening for everyone. Your incidents, maintenance and history stay here, visible only to your organization.</p>
        )}
        {declarationMissing && (
          <p className="text-warning-ink" data-testid="status-unpublish-not-declared">
            {envName}’s current release doesn’t declare this page, so once it is offline you can’t publish it again until a release declares it.
          </p>
        )}
        {write.refusal && <RefusalAlert text={publicationRefusalText(write.refusal, "unpublish")} />}
      </div>
    </Modal>
  );
}

// ── Preview ─────────────────────────────────────────────────────────────────

export interface PreviewDialogProps {
  open: boolean;
  onClose: () => void;
  environmentId: string;
  /** The page is public now: the preview is what it says, not what it would say. */
  live: boolean;
  /** Offered beside Close while the page is private and the reader may publish it. */
  onPublish?: () => void;
}

/**
 * The publisher's index.html, byte for byte, as the frame's whole document.
 *
 * WHY srcdoc AND NO allow-* TOKENS. A blob: frame is refused by the console's
 * frame-src; a srcdoc frame is not fetched, so frame-src does not apply to
 * loading it. It DOES inherit the console's Content-Security-Policy, and
 * that allows what the page needs: its one inline <style> (style-src
 * 'unsafe-inline', and the page's own policy names that style's hash) and an
 * https logo (img-src https:). `sandbox=""` gives it an opaque origin with no
 * scripts, forms or top navigation: the page has no script, and must never
 * reach the console.
 *
 * THE PAGE'S LINKS resolve against the console's URL (a srcdoc frame's base),
 * so its own "Reload" (href="") loads the console page into the frame,
 * script-less and blank. A link followed inside the frame IS a frame
 * navigation, so frame-src applies to it: an outside site is refused (no
 * request leaves, and the frame's load event fires at once), and
 * vite-plugin-csp.ts keeps frame-src to named origins for this reason
 * (csp.test.ts). Only the Vite dev server ships no policy; there an outside
 * site shows until its own load event. A second load of one mounted frame is
 * taken as such a click: the preview is read again and the frame starts over
 * with the bytes (the first load of each mount never counts, so this cannot
 * loop; a failed re-read says so instead of a blank frame). The caption says
 * links work on the published page only.
 * The page's headline turns into "Last known: …" after 2 minutes; the
 * preview is re-read every minute (useStatusPagePreview), so it never does
 * here.
 */
export function PreviewDialog({ open, onClose, environmentId, live, onPublish }: PreviewDialogProps) {
  const preview = useStatusPagePreview(environmentId, open);
  const [generation, setGeneration] = useState(0);
  const loads = useRef(0);
  const html = preview.data?.indexHtml ?? "";

  useEffect(() => {
    loads.current = 0;
  }, [html, generation]);

  const onFrameLoad = () => {
    loads.current += 1;
    if (loads.current > 1) {
      setGeneration((value) => value + 1);
      void preview.refetch();
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      size="xl"
      title="Preview"
      description={
        live
          ? "Exactly what the public page says now: the page Reliant writes next."
          : "Exactly what visitors would see if the page were made public now. Nobody outside your organization can see it."
      }
      footer={
        <>
          <Button variant="ghost" size="lg" onClick={onClose}>
            Close
          </Button>
          {onPublish && (
            <Button variant="outline" size="lg" onClick={onPublish} data-testid="status-preview-publish">
              Publish…
            </Button>
          )}
        </>
      }
    >
      {preview.isLoading ? (
        <div aria-busy="true" aria-label="Loading the preview">
          <SkeletonLoader variant="table-row" count={6} />
        </div>
      ) : preview.error || !html ? (
        <p role="alert" className="text-ui text-ink" data-testid="status-preview-error">
          The preview couldn’t be built right now. The page itself is not affected. Close this and try again in a moment.
        </p>
      ) : (
        <div className="space-y-2">
          <p className="text-meta text-ink-muted" data-testid="status-preview-links">
            Links work on the published page, not in this preview.
          </p>
          <iframe
            key={`${generation}`}
            title={live ? "The public status page" : "Preview of the public status page"}
            sandbox=""
            referrerPolicy="no-referrer"
            srcDoc={html}
            onLoad={onFrameLoad}
            className="block h-[620px] max-h-[70vh] w-full rounded-lg border border-border/60"
            data-testid="status-preview-frame"
          />
        </div>
      )}
    </Modal>
  );
}

// ── History ─────────────────────────────────────────────────────────────────

const ACTION_WORDS: Record<StatusPageRevisionAction, string> = {
  [StatusPageRevisionAction.UNSPECIFIED]: "Changed",
  [StatusPageRevisionAction.PUBLISH]: "Published",
  [StatusPageRevisionAction.UNPUBLISH]: "Unpublished",
  [StatusPageRevisionAction.WRITE]: "Page written",
};

export function RevisionsDialog({ open, onClose, environmentId }: { open: boolean; onClose: () => void; environmentId: string }) {
  const revisions = useStatusRevisions(environmentId, open);
  const emailOf = useMemberEmails(open);
  const rows = revisions.data?.revisions ?? [];
  const now = Date.now();

  return (
    <Modal
      open={open}
      onClose={onClose}
      size="lg"
      title="Publishing history"
      description="Every time the page was made public or private, and every version of the public page Reliant wrote, newest first."
      footer={
        <Button variant="ghost" size="lg" onClick={onClose}>
          Close
        </Button>
      }
    >
      {revisions.isLoading ? (
        <SkeletonLoader variant="table-row" count={4} />
      ) : revisions.error ? (
        <p role="alert" className="text-ui text-ink" data-testid="status-revisions-error">
          The history couldn’t be read right now. Try again in a moment.
        </p>
      ) : rows.length === 0 ? (
        <p className="text-ui text-ink-muted" data-testid="status-revisions-empty">
          Nothing yet: this page has never been published.
        </p>
      ) : (
        <ol className="divide-y divide-border-subtle" data-testid="status-revisions">
          {rows.map((revision) => {
            const at = tsMs(revision.createdAt);
            const who = revision.actorKind === "person" ? emailOf(revision.actorId) : null;
            return (
              <li key={revision.id} className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-0.5 py-2 text-ui" data-testid={`status-revision-${revision.id}`}>
                <span className="text-ink">
                  {ACTION_WORDS[revision.action]}
                  {revision.actorKind === "person" ? (who ? ` by ${who}` : " by a person") : revision.action === StatusPageRevisionAction.WRITE ? " by Reliant" : ""}
                  {revision.cause && <span className="text-ink-muted"> · {revision.cause}</span>}
                </span>
                <span className="text-meta text-ink-muted">
                  {at !== null ? formatWhen(at, now) : ""}
                  {revision.digest && <span className="ml-2 font-mono text-code">{revision.digest.replace(/^sha256:/, "").slice(0, 12)}</span>}
                </span>
              </li>
            );
          })}
        </ol>
      )}
      {revisions.hasNextPage && (
        <button
          type="button"
          onClick={() => void revisions.fetchNextPage()}
          disabled={revisions.isFetchingNextPage}
          className="mt-2 text-ui text-primary-ink hover:underline disabled:opacity-60"
        >
          {revisions.isFetchingNextPage ? "Loading…" : "Load more"}
        </button>
      )}
    </Modal>
  );
}
