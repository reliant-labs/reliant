// Copyright (c) 2026 Reliant Labs

/**
 * WHO CAN SEE THIS PAGE: the visibility card at the top of Observability ›
 * Uptime & Status page (option A, picked by the owner on 2026-12-23), and the
 * chip beside the page's title that says the same in one word.
 *
 * The state comes from publication.ts (publicationState), never a guess. It
 * must be impossible to mistake a private page for a live one or the
 * reverse, so the two never share a look:
 *
 *   private / unavailable / publishing / going offline / unknown
 *       dashed edge, a lock or a ring, and the word; NO address, no globe
 *   public
 *       solid edge, a green globe tile, "Public" and "Anyone can open it",
 *       the address to copy or open
 *
 * and a word always says it (never colour alone).
 *
 * WHAT THE READER MAY DO follows GetStatusPage's can_publish and the state:
 *   Preview         every state but an older control plane's (the rpc came
 *                   with publication)
 *   Publish…        private, publishing on, can_publish; otherwise the card
 *                   says what is needed instead of offering a button that can
 *                   only fail
 *   Open page       public
 *   ⋯ menu          Preview (while public), Manage domains (when a domain can
 *                   point at the page), Publishing history, Unpublish…
 *                   (public or publishing, can_publish)
 * The demo console (obsReadOnly) shows the controls disabled with its reason.
 *
 * Keyboard order is the reading order: the address's copy button, then
 * Preview / Publish… / Open page, then the ⋯ menu.
 */

import { useEffect, useState, type ReactNode } from "react";
import { Copy, Ellipsis, Eye, EyeOff, ExternalLink, Globe, History, Link2, Lock, TriangleAlert } from "lucide-react";

import Button from "@/components/forge-ui/button";
import DropdownMenu, { type MenuGroup } from "@/components/forge-ui/dropdown_menu";
import Tag from "@/components/forge-ui/tag";
import type { StatusPagePublication, StatusPageComponent } from "@/gen/controlplane/services/status/v1/status_pb";
import { useMemberEmail, useVisibleNow } from "@/hooks/status-queries";
import { cn } from "@/lib/utils";

import { formatWhen } from "../format";
import { useObsReadOnly } from "../obsReadOnly";
import { PreviewDialog, PublishDialog, RevisionsDialog, UnpublishDialog } from "./PublicationDialogs";
import { canOfferPublish, canOfferUnpublish, canPreview, canTargetDomain, OFFLINE_SLOW_AFTER_MS, publicationState, type PageAddress, type PublicationState } from "./publication";

export interface VisibilityCardProps {
  environmentId: string;
  envName: string;
  /** GetStatusPage's publication; undefined on an older control plane. */
  publication: StatusPagePublication | undefined;
  canPublish: boolean;
  /** The page's declared components, for what publishing makes public. */
  components: readonly StatusPageComponent[];
  /** Configure › Domains, where a domain is pointed at the page. */
  domainsHref: string;
}

/** The time a live page last changed, as the card says it. */
const when = (ms: number | null, now: number) => (ms === null ? "" : formatWhen(ms, now));

export function VisibilityCard({ environmentId, envName, publication, canPublish, components, domainsHref }: VisibilityCardProps) {
  const now = useVisibleNow();
  const state = publicationState(publication, now);
  const { readOnly, reason } = useObsReadOnly();
  const lockTitle = readOnly ? reason : undefined;
  const [dialog, setDialog] = useState<"publish" | "unpublish" | "preview" | "history" | null>(null);
  const publisher = useMemberEmail(state.kind === "public" || state.kind === "publishing" ? state.publishedBy : "");
  const offlineSince = useFirstSeen(state.kind === "going-offline" ? `${environmentId}:${state.revision}` : null, now);
  const offlineSlow = offlineSince !== null && now - offlineSince > OFFLINE_SLOW_AFTER_MS;

  const publishable = canPublish && canOfferPublish(state);
  const unpublishable = canPublish && canOfferUnpublish(state);
  const previewable = canPreview(state);

  const groups: MenuGroup[] = [
    {
      items: [
        ...(state.kind === "public" && previewable ? [{ label: "Preview", icon: <Eye className="h-4 w-4" />, onClick: () => setDialog("preview"), testId: "status-visibility-menu-preview" }] : []),
        ...(canTargetDomain(publication) ? [{ label: "Manage domains", icon: <Link2 className="h-4 w-4" />, href: domainsHref, testId: "status-visibility-menu-domains" }] : []),
        ...(publication ? [{ label: "Publishing history", icon: <History className="h-4 w-4" />, onClick: () => setDialog("history"), testId: "status-visibility-menu-history" }] : []),
      ],
    },
    ...(unpublishable
      ? [{ items: [{ label: "Unpublish…", icon: <EyeOff className="h-4 w-4" />, variant: "danger" as const, disabled: readOnly, onClick: () => setDialog("unpublish"), testId: "status-visibility-menu-unpublish" }] }]
      : []),
  ].filter((group) => group.items.length > 0);

  const previewButton = previewable && state.kind !== "public" && (
    <Button
      variant={publishable ? "ghost" : "outline"}
      size="sm"
      leftIcon={<Eye />}
      onClick={() => setDialog("preview")}
      data-testid="status-visibility-preview"
    >
      Preview
    </Button>
  );
  const actions = (
    <>
      {previewButton}
      {publishable && (
        <Button variant="outline" size="sm" leftIcon={<Globe />} disabled={readOnly} title={lockTitle} onClick={() => setDialog("publish")} data-testid="status-visibility-publish">
          Publish…
        </Button>
      )}
      {state.kind === "public" && state.address && (
        <Button variant="outline" size="sm" leftIcon={<ExternalLink />} href={state.address.href} target="_blank" rel="noopener noreferrer" data-testid="status-visibility-open">
          Open page
        </Button>
      )}
      {groups.length > 0 && (
        <DropdownMenu
          groups={groups}
          triggerLabel="More actions"
          trigger={<Ellipsis className="h-4 w-4" aria-hidden="true" />}
          triggerClassName="inline-flex size-8 items-center justify-center rounded-md text-ink-muted hover:bg-ink/5 hover:text-ink"
          label="Status page actions"
        />
      )}
    </>
  );

  return (
    <>
      <CardFrame state={state} envName={envName} actions={actions}>
        <CardBody state={state} canPublish={canPublish} publisher={publisher} now={now} offlineSlow={offlineSlow} />
      </CardFrame>

      <PublishDialog
        open={dialog === "publish"}
        onClose={() => setDialog(null)}
        environmentId={environmentId}
        state={state}
        components={components}
        onPreview={() => setDialog("preview")}
      />
      <UnpublishDialog open={dialog === "unpublish"} onClose={() => setDialog(null)} environmentId={environmentId} envName={envName} state={state} />
      <PreviewDialog
        open={dialog === "preview"}
        onClose={() => setDialog(null)}
        environmentId={environmentId}
        live={state.kind === "public"}
        onPublish={publishable && !readOnly ? () => setDialog("publish") : undefined}
      />
      <RevisionsDialog open={dialog === "history"} onClose={() => setDialog(null)} environmentId={environmentId} />
    </>
  );
}

// ── The frame: what a glance tells apart ────────────────────────────────────

function CardFrame({ state, envName, actions, children }: { state: PublicationState; envName: string; actions: ReactNode; children: ReactNode }) {
  const live = state.kind === "public";
  const warn = warningOf(state, envName);
  return (
    <section
      aria-label="Who can see this page"
      data-testid="status-visibility"
      data-state={state.kind}
      className={cn("rounded-xl border bg-surface", live ? "border-border" : "border-dashed border-border-strong")}
    >
      <div className="flex items-start gap-3 px-4 py-3 max-sm:flex-col">
        <div className="flex min-w-0 flex-1 items-start gap-3">
          <Tile state={state} />
          <div className="min-w-0 space-y-0.5">{children}</div>
        </div>
        <div className="flex shrink-0 items-center gap-2 self-center max-sm:self-start max-sm:pl-[3.25rem]">{actions}</div>
      </div>
      {warn && (
        <div role="status" className="flex items-start gap-2 rounded-b-xl border-t border-warning-border bg-warning-surface px-4 py-3 text-ui" data-testid="status-visibility-warning">
          <TriangleAlert className="mt-0.5 h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
          <div className="min-w-0 space-y-0.5">
            <p className="font-medium text-warning-ink">{warn.title}</p>
            {warn.body.map((line, index) => (
              <p key={index} className="text-ink">
                {line}
              </p>
            ))}
          </div>
        </div>
      )}
    </section>
  );
}

function Tile({ state }: { state: PublicationState }) {
  const box = "flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border";
  if (state.kind === "public") {
    return (
      <div className={cn(box, "border-success-border bg-success-surface text-success-ink")}>
        <Globe className="h-5 w-5" aria-hidden="true" />
      </div>
    );
  }
  if (state.kind === "publishing" || state.kind === "going-offline") {
    // A ring, not a spinner: it marks "in between", and does not move for a reader who asked for less motion.
    return (
      <div className={cn(box, "border-dashed border-border-strong")}>
        <span aria-hidden="true" className="inline-block h-4 w-4 shrink-0 rounded-full border-2 border-ink-muted border-t-transparent motion-safe:animate-spin" />
      </div>
    );
  }
  if (state.kind === "unknown") {
    return (
      <div className={cn(box, "border-dashed border-border-strong text-warning-ink")}>
        <TriangleAlert className="h-5 w-5" aria-hidden="true" />
      </div>
    );
  }
  return (
    <div className={cn(box, "border-dashed border-border-strong text-ink-muted")}>
      <Lock className="h-5 w-5" aria-hidden="true" />
    </div>
  );
}

// ── The words ───────────────────────────────────────────────────────────────

const NEED_PUBLISH = "To make it public you need the status:publish permission, signed in to the console in a browser.";

function CardBody({
  state,
  canPublish,
  publisher,
  now,
  offlineSlow,
}: {
  state: PublicationState;
  canPublish: boolean;
  publisher: string | null;
  now: number;
  /** Being taken offline for longer than about 3 minutes. */
  offlineSlow: boolean;
}) {
  const heading = (text: string, aside?: string) => (
    <div className="flex flex-wrap items-center gap-x-2">
      <h2 className="text-section text-ink" data-testid="status-visibility-heading">
        {text}
      </h2>
      {aside && <span className="text-ui text-ink-muted">{aside}</span>}
    </div>
  );
  const muted = (text: string, testId?: string) => (
    <p className="text-ui text-ink-muted" data-testid={testId}>
      {text}
    </p>
  );
  const note = (text: string, testId?: string) => (
    <p className="text-ui text-ink" data-testid={testId}>
      {text}
    </p>
  );

  switch (state.kind) {
    case "unavailable":
      return (
        <>
          {heading("Private")}
          {muted(`Only people in your organization can see this page.${state.neverPublished ? " It has never been made public." : ""}`)}
          {note(
            state.supported ? "Publishing isn't available on this control plane yet, so the page can't be made public." : "Publishing isn't available yet.",
            "status-visibility-unavailable"
          )}
        </>
      );
    case "private":
      return (
        <>
          {heading("Private")}
          {muted(`Only people in your organization can see this page. ${state.neverPublished ? "It has never been made public." : "It isn't public now."}`)}
          {!canPublish && note(NEED_PUBLISH, "status-visibility-need-publish")}
        </>
      );
    case "going-offline":
      return (
        <>
          {heading("Being taken offline")}
          {offlineSlow
            ? note("This is taking longer than usual, and the page may still be open.", "status-visibility-going-offline-slow")
            : muted("It may still open for about a minute.", "status-visibility-going-offline")}
          {state.addresses.length > 0 && (
            <p className="break-all text-meta text-ink-muted" data-testid="status-visibility-going-offline-at">
              At {hostsSentence(state.addresses)}
            </p>
          )}
        </>
      );
    case "publishing":
      return (
        <>
          {heading("Publishing, not live yet")}
          {state.stuck
            ? note(
                "It was made public, but publishing is switched off on this control plane, so Reliant can't write it yet. Nobody outside your organization can open it until it is live.",
                "status-visibility-publishing-stuck"
              )
            : muted("Reliant is writing the public page. Nobody outside your organization can open it until it is live, usually within a minute.", "status-visibility-publishing")}
        </>
      );
    case "unknown":
      return (
        <>
          {heading("Visibility unknown")}
          {note("The control plane didn't say whether this page is public. Until it does, treat it as if anyone can open it.", "status-visibility-unknown")}
        </>
      );
    case "public": {
      const facts = [
        `${state.visitors.kind === "current" ? "Updated" : "Last updated"} ${when(state.writtenAtMs, now)}`,
        state.publishedAtMs !== null ? `Made public ${when(state.publishedAtMs, now)}${publisher ? ` by ${publisher}` : ""}` : "",
      ].filter(Boolean);
      return (
        <>
          {heading("Public", "Anyone can open it")}
          {state.address ? (
            <AddressLine address={state.address} />
          ) : (
            muted("Its address isn't known yet.", "status-visibility-no-address")
          )}
          <p className="text-meta text-ink-muted" data-testid="status-visibility-facts">
            {facts.join(" · ")}
          </p>
          {state.alsoAt.length > 0 && (
            <p className="break-all text-meta text-ink-muted" data-testid="status-visibility-also-at">
              Also at {state.alsoAt.map((address) => address.host).join(", ")}
            </p>
          )}
        </>
      );
    }
  }
}

function hostsSentence(addresses: readonly PageAddress[]): string {
  const hosts = addresses.map((address) => address.host);
  return hosts.length <= 1 ? (hosts[0] ?? "") : `${hosts.slice(0, -1).join(", ")} and ${hosts.at(-1)}`;
}

function AddressLine({ address }: { address: PageAddress }) {
  const [copied, setCopied] = useState(false);
  const copy = () => {
    void navigator.clipboard?.writeText(address.href).then(
      () => {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 2000);
      },
      () => setCopied(false)
    );
  };
  return (
    <p className="flex min-w-0 items-center gap-1">
      <a
        href={address.href}
        target="_blank"
        rel="noopener noreferrer"
        className="truncate text-ui font-medium text-primary-ink underline-offset-2 hover:underline"
        data-testid="status-visibility-address"
      >
        {address.host}
      </a>
      <button
        type="button"
        onClick={copy}
        aria-label={copied ? "Address copied" : "Copy address"}
        title={copied ? "Copied" : "Copy address"}
        className="inline-flex size-6 items-center justify-center rounded-sm text-ink-muted hover:bg-ink/5 hover:text-ink"
        data-testid="status-visibility-copy"
      >
        <Copy className="size-3.5" aria-hidden="true" />
      </button>
      <span aria-live="polite" className="sr-only">
        {copied ? "Address copied" : ""}
      </span>
    </p>
  );
}

/** The publisher's sentence starts lower-case (it is also a log line); only its first letter changes. */
const sentenceCase = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/**
 * What a live page's visitors see that the person should know, worst first:
 * "Status unavailable", the last update failed (with the publisher's own
 * sentence, already safe to show), publishing switched off, the release no
 * longer declaring the page.
 */
function warningOf(state: PublicationState, envName: string): { title: string; body: string[] } | null {
  if (state.kind !== "public") return null;
  const body: string[] = [];
  let title = "";
  const at = (ms: number) => new Date(ms).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", hour12: false });
  // The publisher's sentence (its `public:` text) already says whether it is
  // retried, so the card says so only when there is none.
  const lastError = sentenceCase(state.lastError);
  if (state.visitors.kind === "unavailable") {
    title = "Visitors see “Status unavailable”";
    body.push(
      `The page hasn't been updated since ${at(state.writtenAtMs)}, more than 12 minutes ago, so it answers “Status unavailable” instead of its last words.${
        !state.publishingAvailable ? " Publishing is switched off on this control plane; it comes back once it is on again." : lastError ? "" : " Reliant keeps retrying."
      }`
    );
    if (lastError) body.push(lastError);
  } else if (lastError) {
    title = "The last update failed";
    if (state.visitors.kind === "aging") body.push(`Visitors see the version from ${at(state.writtenAtMs)}. From ${at(state.visitors.unavailableAtMs)} they see “Status unavailable” instead.`);
    body.push(lastError);
  } else if (!state.publishingAvailable && state.visitors.kind === "aging") {
    title = "The public page isn't being updated";
    body.push(`Publishing is switched off on this control plane. Visitors see the version from ${at(state.writtenAtMs)}, and from ${at(state.visitors.unavailableAtMs)} “Status unavailable”.`);
  }
  if (state.declarationMissing) {
    const line = "It stays public, built from the last declaration. To keep it, deploy a release that declares it. If you make it private now, you can't make it public again until a release does.";
    if (title) body.push(`${envName}’s current release no longer declares this page. ${line}`);
    else {
      title = `${envName}’s current release no longer declares this page`;
      body.push(line);
    }
  }
  return title ? { title, body } : null;
}

/**
 * When `key` was first seen by this page (a state's start, as far as this tab
 * knows), or null while there is no key. A new key starts over.
 */
function useFirstSeen(key: string | null, now: number): number | null {
  const [seen, setSeen] = useState<{ key: string; at: number } | null>(null);
  useEffect(() => {
    if (key === null) setSeen(null);
    else setSeen((current) => (current?.key === key ? current : { key, at: Date.now() }));
  }, [key]);
  if (key === null || seen?.key !== key) return key === null ? null : now;
  return seen.at;
}

// ── The chip beside the title ───────────────────────────────────────────────

/** One word for the state, beside the page's title. Private never gets the globe. */
export function VisibilityChip({ publication }: { publication: StatusPagePublication | undefined }) {
  const now = useVisibleNow();
  const state = publicationState(publication, now);
  const chip = (label: string, opts: { icon?: ReactNode; tone?: "neutral" | "warning"; dashed?: boolean } = {}) => (
    <span data-testid="status-visibility-chip" data-state={state.kind}>
      <Tag tone={opts.tone ?? "neutral"} icon={opts.icon} className={opts.dashed ? "border-dashed" : undefined}>
        {label}
      </Tag>
    </span>
  );
  switch (state.kind) {
    case "unavailable":
    case "private":
      return chip("Private", { icon: <Lock className="h-3 w-3" aria-hidden="true" />, dashed: true });
    case "going-offline":
      return chip("Being taken offline", { dashed: true });
    case "publishing":
      return chip("Publishing, not live yet", { dashed: true });
    case "unknown":
      return chip("Visibility unknown", { icon: <TriangleAlert className="h-3 w-3" aria-hidden="true" />, tone: "warning", dashed: true });
    case "public": {
      const word =
        state.visitors.kind === "unavailable"
          ? "Status unavailable"
          : state.lastError || (!state.publishingAvailable && state.visitors.kind === "aging")
            ? "Not updating"
            : state.declarationMissing
              ? "Not declared"
              : "";
      return word
        ? chip(`Public · ${word}`, { icon: <TriangleAlert className="h-3 w-3" aria-hidden="true" />, tone: "warning" })
        : chip("Public", { icon: <Globe className="h-3 w-3" aria-hidden="true" /> });
    }
  }
}
