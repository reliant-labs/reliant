// Copyright (c) 2025 Reliant Labs

/**
 * One flag: who gets it now and where it runs (the header, whose facts link
 * to the environment, the release and the site: changeLinks.ts), who gets it
 * next, its results once it compares versions, what the release declares it
 * can be (Versions), the preview list, the Autopilot opt-in, whether its
 * revision reached the environment's apps (ChangeDelivery), its history, and
 * the kill switch.
 *
 * ── EVERY WRITE, ONE PATH (`write`) ─────────────────────────────────────────
 *   - It names the revision the page read. A stale one is refused with
 *     `change_revision_conflict`: the page refetches the change, says what
 *     moved, and the reader decides again. Nothing is retried for them.
 *   - In a protected environment a launch, ramp up or roll-out needs a
 *     person. A browser session of the console IS a person, so there it just
 *     proceeds; any other sign-in is refused with `approval_required`, and
 *     the page offers the code flow: "Send approval code", type it, and the
 *     same write runs again with `step_up_code`.
 *   - Turn off (StopChange) is the exception to both: one click and a confirm,
 *     never blocked, no revision (the kill switch never loses a race), never
 *     an approval.
 */

import { useCallback, useId, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useSearch } from "@tanstack/react-router";
import { ArrowLeft, ExternalLink, Octagon } from "lucide-react";

import AlertBanner from "@/components/forge-ui/alert_banner";
import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { changesServiceQueries } from "@/hooks/controlplane/changes-service-hooks_gen";
import { NO_REFETCH, rememberChange, useChange, useChangeWrites, type ChangeReply } from "@/hooks/changes-queries";
import { stopChangeRequest } from "@/services/controlPlane/changes/changesRequests";
import type { Change, ChangeApprovalCode, ChangeDeclaration } from "@/services/controlPlane/changes/changesTypes";
import { approvalCodeFrom, changeFrom } from "@/services/controlPlane/changes/changesWire";
import { changeErrorKind, describeChangeError } from "@/services/controlPlane/changes/errors";

import { FIELD } from "../controlStyles";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { ChangeHistory } from "./ChangeHistory";
import { ChangeResults } from "./ChangeResults";
import { AutopilotOptIn } from "./AutopilotOptIn";
import { ChangeDelivery } from "./ChangeDelivery";
import { versionPreviewUrl, type ChangeLinks } from "./changeLinks";
import { ageOf, changedFields, defaultsOn, deliveryPhrase, isOff, stateLabel, stopLabel, valuesWorthShowing, variantAudience, variantValueText, type WhoGetsIt as Who } from "./changeModel";
import type { NewChangeEnv } from "./NewChangeDialog";
import { PreviewEditor } from "./PreviewEditor";
import { useDeclarations } from "./declaredFlags";
import { WhoGetsIt } from "./WhoGetsIt";

interface PendingApproval {
  label: string;
  write: (stepUpCode?: string) => Promise<ChangeReply>;
  /** Set once a code was sent. */
  sent: ChangeApprovalCode | null;
  /** The code the reader typed was refused. */
  refused: boolean;
}

const WHO_VALUES: readonly Who[] = ["off", "everyone", "some", "compare"];

/** A fact in the header that opens its page: ink, underlined on hover, like the console's other inline links. */
const META_LINK = "text-ink underline decoration-ink-subtle underline-offset-2 hover:decoration-ink";

export function ChangeDetail({ changeId, envs, backHref, links }: { changeId: string; envs: NewChangeEnv[]; backHref: string; links?: ChangeLinks }) {
  const writes = useChangeWrites();
  const queryClient = useQueryClient();
  const lock = useObsReadOnly();
  const query = useChange(changeId);
  const search = useSearch({ strict: false }) as { who?: string };
  const initialWho = WHO_VALUES.find((w) => w === search.who);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [conflict, setConflict] = useState<string[] | null>(null);
  const [approval, setApproval] = useState<PendingApproval | null>(null);
  const [stopping, setStopping] = useState(false);
  const change = query.data;
  // GetChange names no declaration both when the release has none and when it couldn't be read: only the list tells them apart.
  const declarations = useDeclarations(change && !change.declaration ? [{ id: change.environmentId, name: "" }] : []);

  const write = useCallback(
    async (label: string, run: (stepUpCode?: string) => Promise<ChangeReply>, stepUpCode?: string): Promise<Change | null> => {
      if (!change) return null;
      setBusy(label);
      setError(null);
      try {
        const reply = await run(stepUpCode);
        rememberChange(queryClient, reply.change);
        setConflict(null);
        setApproval(null);
        return changeFrom(reply.change);
      } catch (err) {
        const kind = changeErrorKind(err);
        if (kind === "conflict") {
          setApproval(null);
          try {
            // fetchQuery writes the answer into the change's cache entry.
            const latest = await queryClient.fetchQuery(changesServiceQueries.getChange({ changeId: change.id }));
            setConflict(changedFields(change, changeFrom(latest.change)));
          } catch (refetchErr) {
            setError(describeChangeError(refetchErr));
          }
        } else if (kind === "approval-required") {
          setApproval((current) => ({ label, write: run, sent: current?.label === label ? current.sent : null, refused: !!stepUpCode }));
        } else {
          setError(describeChangeError(err));
        }
        return null;
      } finally {
        setBusy(null);
      }
    },
    [change, queryClient]
  );
  const onWrite = useCallback((label: string, run: (stepUpCode?: string) => Promise<ChangeReply>) => write(label, run), [write]);

  if (query.isLoading) {
    return (
      <Card padding="none" aria-label="Loading" aria-busy="true">
        <SkeletonLoader variant="table-row" count={4} />
      </Card>
    );
  }
  if (query.error || !change) {
    return (
      <EmptyState
        title={changeErrorKind(query.error) === "not-available" ? "Feature flags aren't available here yet" : "Couldn't open this flag"}
        description={query.error ? describeChangeError(query.error) : "This flag no longer exists."}
      />
    );
  }

  const envName = envs.find((e) => e.id === change.environmentId)?.name ?? change.environmentId;
  const declaration = change.declaration;
  const declared = declarations.declares(change.environmentId, change.key);
  const unreadable = !declaration && declared === null && !declarations.loading;
  const sites = links?.sites ?? [];
  // Results are about comparing versions; a plain flag has none to show.
  const compares = change.mode === "experiment" || change.currentRun?.kind === "experiment" || !!change.metric;

  return (
    <div className="min-w-0 space-y-4" data-testid="console-experiment">
      <Link href={backHref} className="no-color inline-flex items-center gap-1 text-ui text-ink-muted hover:text-ink hover:underline" data-testid="change-back">
        <ArrowLeft className="size-4" aria-hidden="true" />
        All flags
      </Link>
      <PageHeader
        title={<span className="font-mono">{change.key}</span>}
        titleAccessory={<Tag>{stateLabel(change)}</Tag>}
        subtitle={change.description || undefined}
        meta={
          <>
            <span className="font-medium text-ink" data-testid="change-who">
              {deliveryPhrase(change)}
            </span>
            <span className="inline-flex items-center gap-1.5" data-testid="change-env">
              <span>Environment</span>
              {links?.envHref ? (
                <Link href={links.envHref} className={META_LINK}>
                  {envName}
                </Link>
              ) : (
                <span className="text-ink">{envName}</span>
              )}
            </span>
            {links?.release && (
              <span className="inline-flex items-center gap-1.5" data-testid="change-release">
                <span>Release</span>
                <Link href={links.release.href} className={`${META_LINK} tabular-nums`}>
                  {links.release.version}
                </Link>
              </span>
            )}
            {change.currentRun && <span title={`Run ${change.currentRun.id}`}>{`Running for ${ageOf(change.currentRun.startedAt)}`}</span>}
            <span className="tabular-nums">{`Revision ${change.revision}`}</span>
          </>
        }
        className="pb-1"
        controls={
          <>
            {sites.map((site) => (
              <a
                key={site.name}
                href={site.url}
                target="_blank"
                rel="noopener noreferrer"
                className="no-color inline-flex h-8 items-center gap-1.5 rounded-md border border-border bg-surface px-3 text-sm font-medium text-ink hover:bg-ink/5"
                data-testid={`change-open-site-${site.name}`}
                title={`Open ${site.name} in ${envName} (${site.url}). You see the version you are assigned.`}
              >
                <ExternalLink className="size-4" aria-hidden="true" />
                {sites.length === 1 ? "Open site" : `Open ${site.name}`}
              </a>
            ))}
          </>
        }
        actions={
          isOff(change)
            ? []
            : [{ label: stopLabel(change.declaration), onClick: () => setStopping(true), variant: "danger", disabled: lock.readOnly, icon: <Octagon className="h-4 w-4" aria-hidden="true" /> }]
        }
      />

      {unreadable && (
        <AlertBanner
          variant="warning"
          title="Couldn't read the release"
          message={`What the release running in ${envName} declares couldn't be read, so this flag's versions aren't shown and nobody can be given one from here yet. Turn off still works and gives everyone the code's default.`}
        />
      )}
      {!declaration && declared === false && !declarations.loading && (
        <AlertBanner
          variant="info"
          title="Not declared yet"
          message={
            <>
              The release running in {envName} doesn't declare <code className="font-mono">{change.key}</code>. You can edit the draft and the preview list now; turning it on waits for a release whose changes.yaml declares it.
            </>
          }
        />
      )}

      {conflict && (
        <AlertBanner
          variant="warning"
          title="Someone changed this while you were looking"
          data-testid="change-conflict"
          dismissible
          onDismiss={() => setConflict(null)}
          message={
            <>
              Nothing was saved. This is the latest version; check it and try again.
              <ul className="mt-1 list-disc pl-5">
                {conflict.map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            </>
          }
        />
      )}

      {approval && (
        <ApprovalPanel
          envName={envName}
          approval={approval}
          busy={busy}
          onSend={async () => {
            try {
              const sent = approvalCodeFrom(await writes.requestChangeApproval({ changeId: change.id }, NO_REFETCH));
              setApproval((current) => (current ? { ...current, sent, refused: false } : current));
            } catch (err) {
              setError(describeChangeError(err));
            }
          }}
          onApprove={(code) => void write(approval.label, approval.write, code)}
          onCancel={() => setApproval(null)}
        />
      )}

      {error && <AlertBanner variant="error" message={error} role="alert" dismissible onDismiss={() => setError(null)} />}

      <WhoGetsIt change={change} unreadable={unreadable} envName={envName} initialWho={initialWho} busy={busy} onWrite={onWrite} onTurnOff={() => setStopping(true)} />
      {compares && <ChangeResults change={change} eventsHref={links?.eventsHref} />}
      {declaration && <Versions change={change} declaration={declaration} envName={envName} links={links} />}
      <PreviewEditor change={change} busy={busy} onWrite={onWrite} />
      <AutopilotOptIn change={change} busy={busy} onWrite={onWrite} />
      <ChangeDelivery change={change} envName={envName} siteHref={links?.siteHref} />
      <ChangeHistory changeId={change.id} keepsOn={defaultsOn(declaration)} />

      <ConfirmationDialog
        open={stopping}
        title={defaultsOn(declaration) ? `Return ${change.key} to its default in ${envName}?` : `Turn off ${change.key} in ${envName}?`}
        description="Everyone gets the default, previews included, and any open rollout or comparison ends. A website applies it on its next page load, a hosted backend within about two minutes. You can change it again later."
        confirmLabel={stopLabel(declaration)}
        variant="danger"
        loading={busy === "Turn off"}
        onCancel={() => setStopping(false)}
        onConfirm={async () => {
          setStopping(false);
          setApproval(null);
          // No revision: stopping never loses a race with another edit.
          await write("Turn off", () => writes.stopChange(stopChangeRequest(change.id), NO_REFETCH));
        }}
      />
    </div>
  );
}

/**
 * What the release declares the change can be, one row per version: its
 * value in full (the copy a string change renders, never truncated) and who
 * gets it now. The value column is left out when every value is its own name,
 * and the View column (each version's own page, from preview_url) when the
 * change declares no page to show.
 */
export function Versions({ change, declaration, envName, links }: { change: Change; declaration: ChangeDeclaration; envName: string; links?: ChangeLinks }) {
  const id = useId();
  const showValues = valuesWorthShowing(declaration);
  // A string's value is prose; a bool, number or JSON value is code.
  const valueClass = declaration.type === "string" ? "text-ink" : "font-mono text-code text-ink";
  const count = declaration.variants.length;
  const viewUrls = new Map(declaration.variants.map((v) => [v.name, versionPreviewUrl(declaration.previewUrl, v.name)]));
  const showView = [...viewUrls.values()].some(Boolean);
  return (
    <Card padding="none" aria-labelledby={`${id}-title`} data-testid="change-versions">
      <div className="space-y-1 px-5 pb-3 pt-5">
        <h2 id={`${id}-title`} className="text-section text-ink">
          Versions
        </h2>
        <p className="text-ui text-ink-muted">
          {`${count} ${count === 1 ? "version" : "versions"}${declaration.type ? ` of a ${declaration.type}` : ""}, declared by `}
          {links?.release ? (
            <Link href={links.release.href} className={META_LINK}>
              {links.release.version}
            </Link>
          ) : (
            "the release"
          )}
          {` running in ${envName}.`}
        </p>
      </div>
      <table className="w-full text-left text-ui" aria-label="Versions">
        <thead className="text-ui text-ink-muted">
          <tr className="border-y border-border-subtle">
            <th scope="col" className="px-5 py-2 font-medium">Version</th>
            {showValues && <th scope="col" className="px-5 py-2 font-medium">Value</th>}
            <th scope="col" className="px-5 py-2 font-medium">Who gets it now</th>
            {showView && (
              <th scope="col" className="px-5 py-2 font-medium">
                <span className="sr-only">Page</span>
              </th>
            )}
          </tr>
        </thead>
        <tbody>
          {declaration.variants.map((v) => {
            const audience = variantAudience(change, v.name);
            const viewUrl = viewUrls.get(v.name);
            return (
              <tr key={v.name} className="border-b border-border-subtle align-top last:border-0" data-testid={`version-${v.name}`}>
                <td className="whitespace-nowrap px-5 py-2.5">
                  <span className="font-mono font-medium text-ink">{v.name}</span>
                  {v.name === declaration.defaultVariant && (
                    <span className="ml-2 align-middle">
                      <Tag>Default</Tag>
                    </span>
                  )}
                </td>
                {showValues && <td className={`max-w-xl whitespace-pre-wrap break-words px-5 py-2.5 ${valueClass}`}>{variantValueText(v.valueJson) || <span className="text-ink-muted">(empty)</span>}</td>}
                <td className="px-5 py-2.5">{audience.length > 0 ? <span className="text-ink">{audience.join(" · ")}</span> : <span className="text-ink-muted">No one</span>}</td>
                {showView && (
                  <td className="whitespace-nowrap px-5 py-2.5 text-right">
                    {viewUrl && (
                      <a
                        href={viewUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        aria-label={`View ${v.name}`}
                        title={viewUrl}
                        className={`${META_LINK} no-color inline-flex items-center gap-1`}
                        data-testid={`version-view-${v.name}`}
                      >
                        View
                        <ExternalLink className="size-3.5" aria-hidden="true" />
                      </a>
                    )}
                  </td>
                )}
              </tr>
            );
          })}
        </tbody>
      </table>
    </Card>
  );
}

function ApprovalPanel({
  envName,
  approval,
  busy,
  onSend,
  onApprove,
  onCancel,
}: {
  envName: string;
  approval: PendingApproval;
  busy: string | null;
  onSend: () => Promise<void>;
  onApprove: (code: string) => void;
  onCancel: () => void;
}) {
  const [code, setCode] = useState("");
  const [sending, setSending] = useState(false);
  const verb = approval.label.charAt(0).toLowerCase() + approval.label.slice(1);
  return (
    <Card padding="md" className="space-y-3" role="region" aria-label="Approval needed" data-testid="change-approval">
      <div>
        <h2 className="text-section text-ink">Approval needed</h2>
        <p className="text-sm text-ink-muted">
          {envName} is a protected environment, so a person has to approve this: {verb}. We'll email you a one-time code to confirm it's you.
        </p>
      </div>
      {approval.sent ? (
        <form
          className="flex flex-wrap items-center gap-2"
          onSubmit={(event) => {
            event.preventDefault();
            if (code.trim()) onApprove(code.trim());
          }}
        >
          <p className="basis-full text-meta text-ink-muted">
            {`We sent a code${approval.sent.sentTo ? ` to ${approval.sent.sentTo}` : ""}. It works for 10 minutes, for this one action.`}
          </p>
          <input
            value={code}
            onChange={(event) => setCode(event.target.value)}
            inputMode="numeric"
            autoComplete="one-time-code"
            placeholder="Code"
            aria-label="Approval code"
            className={`${FIELD} w-32 font-mono tracking-widest`}
            data-testid="approval-code"
          />
          <Button type="submit" variant="primary" size="sm" disabled={!code.trim() || busy !== null} loading={busy === approval.label}>
            Approve and {verb}
          </Button>
          <Button type="button" variant="ghost" size="sm" onClick={onCancel}>
            Cancel
          </Button>
          {approval.refused && (
            <p role="alert" className="basis-full text-meta text-danger-ink">
              That code didn't work. Check it, or send a new one.
            </p>
          )}
        </form>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="primary"
            size="sm"
            loading={sending}
            onClick={async () => {
              setSending(true);
              try {
                await onSend();
              } finally {
                setSending(false);
              }
            }}
            data-testid="approval-send"
          >
            Send approval code
          </Button>
          <Button variant="ghost" size="sm" onClick={onCancel}>
            Cancel
          </Button>
        </div>
      )}
    </Card>
  );
}
