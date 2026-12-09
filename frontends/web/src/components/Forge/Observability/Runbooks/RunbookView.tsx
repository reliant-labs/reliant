// Copyright (c) 2026 Reliant Labs

/**
 * One runbook page: its rendered body, its trust, who wrote the revision on
 * screen and from what, its bindings and links, its history with diffs, and
 * what a member can do to it:
 *
 *   Review   vouch for exactly the revision on screen (the review pins its
 *            content hash). Needs runbooks:review; offered disabled, with the
 *            reason, to a member without it.
 *   Edit     a new revision, on top of the one edited (RunbookEditor).
 *   Revert   make an earlier revision's content current again (History).
 *   Archive  hide the page and free its name; its revisions are kept.
 *
 * A repo page (docs/runbooks/, from the running release) is read-only here:
 * its PR is its review and its history. Routing-free: RunbooksPages.tsx hands
 * it the scope, the revision in the URL and the hrefs.
 */

import { useState, type ReactNode } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { AlertTriangle, Archive, ArrowLeft, Bot, CheckCircle2, Pencil } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import Modal from "@/components/forge-ui/modal";
import Tag from "@/components/forge-ui/tag";
import Textarea from "@/components/forge-ui/textarea";
import { useArchivePage, useRevertPage, useReviewRevision } from "@/hooks/controlplane/runbooks-service-hooks_gen";
import { useRunbook, useRunbookReviewAccess, useRunbookRevisions, type ReviewAccess, type RunbookScope } from "@/hooks/runbook-queries";
import { errorScopes, hasErrorReason } from "@/lib/errorReasons";
import { obsErrorMessage } from "@/services/controlPlane/observability/errors";
import {
  archivePageRequest,
  revertPageRequest,
  reviewRevisionRequest,
  type Runbook,
  type RunbookRevision,
} from "@/services/controlPlane/observability/runbooksApi";

import { formatAgo, formatWhen } from "../format";
import { ObsLoadingRows } from "../ObsStates";
import { useObsReadOnly } from "../obsReadOnly";
import { useRepoRunbooks } from "./repoRunbooks";
import { AuthorLine, BindingChips, SourcesList, StoreTag, TrustBadge, type RunbookHrefs } from "./RunbookBits";
import { RunbookEditor } from "./RunbookEditor";
import { RunbookHistory } from "./RunbookHistory";
import { RunbookMarkdown } from "./RunbookMarkdown";
import { KIND_NOUN, splitDocument, trustOf } from "./runbookModel";
import { RunbookNotFound, RunbooksError, runbooksErrorKind } from "./RunbookStates";

export interface RunbookViewProps {
  scope: RunbookScope;
  name: string;
  /** An earlier revision to read; absent, the current one. */
  revisionId?: string;
  hrefs: RunbookHrefs;
  /** Read another revision (undefined: the current one). */
  onRevision: (revisionId: string | undefined) => void;
  onBack: () => void;
  /** The page was archived: leave it. */
  onArchived: () => void;
}

/** Why Review is unavailable, in the words the button's note shows. */
const REVIEW_NEEDS = "Reviewing needs the runbooks:review permission in this organization; an organization admin can grant it.";

export function RunbookView(props: RunbookViewProps) {
  const { scope, name, revisionId, onBack } = props;
  const page = useRunbook(scope, name, revisionId);
  const repo = useRepoRunbooks(scope);
  const back = (
    <Button variant="ghost" size="sm" leftIcon={<ArrowLeft className="h-3.5 w-3.5" />} onClick={onBack} data-testid="runbook-back">
      Back to Runbooks
    </Button>
  );
  if (page.isLoading) {
    return (
      <div className="space-y-3" data-testid="runbook" data-state="loading">
        {back}
        <Card padding="none">
          <ObsLoadingRows rows={6} testId="runbook-loading" />
        </Card>
      </div>
    );
  }
  const repoPage = repo.pages.find((p) => p.name === name);
  if (repoPage && (!page.data || runbooksErrorKind(page.error) === "not-found")) {
    return <PageBody {...props} page={repoPage} back={back} />;
  }
  if (page.error || !page.data) {
    return (
      <div className="space-y-3" data-testid="runbook" data-state="error">
        {back}
        {runbooksErrorKind(page.error) === "not-found" || (!page.error && !page.data) ? (
          <RunbookNotFound name={name} onBack={onBack} />
        ) : (
          <RunbooksError error={page.error} subject="this runbook page" onRetry={() => void page.refetch()} retrying={page.isFetching} />
        )}
      </div>
    );
  }
  return <PageBody {...props} page={page.data} back={back} />;
}

function PageBody({ scope, name, revisionId, hrefs, onRevision, onArchived, page, back }: RunbookViewProps & { page: Runbook; back: ReactNode }) {
  const hosted = page.store === "hosted";
  const archived = page.archivedMs > 0;
  // Sample data (the public demo, the forge tour's sample app) is read, never written.
  const { readOnly } = useObsReadOnly();
  const revisions = useRunbookRevisions(scope, name, hosted);
  // The current revision, whichever one is on screen: what an edit or a revert builds on.
  const latest = useRunbook(scope, hosted ? name : "");
  const reviewAccess = useRunbookReviewAccess(scope.orgId);
  const [editing, setEditing] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [reverting, setReverting] = useState<{ target: RunbookRevision; baseRevisionId: string } | null>(null);
  const [archiving, setArchiving] = useState(false);
  const [reviewDenied, setReviewDenied] = useState<string | null>(null);

  const shown = page.revision;
  const currentId = latest.data?.revision?.id ?? revisions.data?.[0]?.id ?? (revisionId ? "" : (shown?.id ?? ""));
  const isCurrent = !revisionId || revisionId === currentId;
  const trust = trustOf(page);
  const { body } = splitDocument(shown?.content ?? "");

  const review = useReviewRevision({ meta: { silenceErrorToast: true } });
  const revert = useRevertPage({ meta: { silenceErrorToast: true } });
  const archive = useArchivePage({ meta: { silenceErrorToast: true } });

  /** The page as it now is: its current revision, read again (the conflict's "theirs"). */
  const readCurrent = async (): Promise<RunbookRevision | null> => {
    const [read] = await Promise.all([latest.refetch(), revisions.refetch()]);
    return read.data?.revision ?? null;
  };

  const onReview = () => {
    if (!scope.orgId || !shown) return;
    setActionError(null);
    review.mutate(reviewRevisionRequest(scope.orgId, shown), {
      onSuccess: () => setNotice(`Revision #${shown.number} is reviewed: agents now read it as the team's knowledge.`),
      onError: (error) => {
        if (hasErrorReason(error, "scope_missing") || (error instanceof ConnectError && error.code === Code.PermissionDenied)) {
          setReviewDenied(obsErrorMessage(error) || (errorScopes(error).length ? `Missing ${errorScopes(error).join(", ")}.` : REVIEW_NEEDS));
        } else if (hasErrorReason(error, "runbook_hash_mismatch")) {
          setActionError("This revision isn't the content you read any more. Reload the page and read it again before reviewing.");
          void readCurrent();
        } else setActionError(obsErrorMessage(error) || "The review wasn't recorded. Try again.");
      },
    });
  };

  const onRevert = () => {
    if (!scope.orgId || !reverting) return;
    const { target, baseRevisionId } = reverting;
    revert.mutate(revertPageRequest(scope.orgId, scope.projectId, { name, revisionId: target.id, baseRevisionId, message: `Revert to #${target.number}` }), {
      onSuccess: () => {
        setReverting(null);
        setNotice(`Reverted to revision #${target.number}${target.trust === "reviewed" ? ", with its review" : ""}.`);
        onRevision(undefined);
      },
      onError: (error) => {
        setReverting(null);
        if (hasErrorReason(error, "runbook_revision_conflict")) {
          setActionError("The page changed since you opened it, so nothing was reverted. Its history is up to date now; check it and revert again.");
          void readCurrent();
        } else setActionError(obsErrorMessage(error) || "The page wasn't reverted. Try again.");
      },
    });
  };

  return (
    <div className="space-y-4" data-testid="runbook" data-state="ready" data-store={page.store} data-trust={trust}>
      {back}
      <header className="space-y-2" data-testid="runbook-header">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="min-w-0 break-all font-mono text-section text-ink">{page.name}</h2>
          <Tag>{KIND_NOUN[page.kind]}</Tag>
          <StoreTag store={page.store} />
          <TrustBadge trust={shown?.trust ?? trust} testId="runbook-trust" />
          {archived && <Tag tone="warning">archived</Tag>}
        </div>
        {page.description && <p className="text-sm text-ink-muted">{page.description}</p>}
        <BindingChips page={page} max={12} />
      </header>

      {hosted && !archived && !editing && !readOnly && (
        <Actions
          isCurrent={isCurrent}
          unreviewed={shown?.trust !== "reviewed"}
          access={reviewDenied ? "no" : reviewAccess}
          deniedReason={reviewDenied}
          reviewing={review.isPending}
          onReview={onReview}
          onEdit={() => {
            setNotice(null);
            setActionError(null);
            setEditing(true);
          }}
          onArchive={() => setArchiving(true)}
        />
      )}
      {!hosted && (
        <p className="text-xs text-ink-muted" data-testid="runbook-repo-note">
          This page is in the repo (<code className="font-mono">docs/runbooks/</code>): change it in a pull request. The pull request that merged it is its
          review.
        </p>
      )}
      {archived && (
        <p className="text-xs text-ink-muted" data-testid="runbook-archived-note">
          Archived {formatAgo(page.archivedMs)}
          {page.archiveNote ? `: ${page.archiveNote}` : ""}. It is no longer listed or resolved.
        </p>
      )}
      {notice && (
        <p role="status" className="flex items-center gap-1.5 text-xs text-ink" data-testid="runbook-notice">
          <CheckCircle2 className="h-3.5 w-3.5 text-success" aria-hidden="true" />
          {notice}
        </p>
      )}
      {actionError && (
        <p role="alert" className="text-xs text-danger-ink" data-testid="runbook-action-error">
          {actionError}
        </p>
      )}
      {!isCurrent && shown && (
        <div className="flex flex-wrap items-center gap-2 rounded-md border border-border px-3 py-2 text-xs" data-testid="runbook-old-revision">
          <span className="text-ink">You&apos;re reading revision #{shown.number}, not the current one.</span>
          <Button variant="ghost" size="xs" onClick={() => onRevision(undefined)} data-testid="runbook-read-current">
            Read the current revision
          </Button>
        </div>
      )}

      <div className="grid gap-4 lg:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
        <div className="min-w-0 space-y-4">
          <Card padding="none">
            {editing && shown ? (
              <div className="p-4">
                <RunbookEditor
                  scope={scope}
                  initialContent={shown.content}
                  baseRevisionId={currentId || shown.id}
                  readCurrent={readCurrent}
                  onCancel={() => setEditing(false)}
                  onSaved={(saved, warnings) => {
                    setEditing(false);
                    onRevision(undefined);
                    setNotice(`Saved revision #${saved.revision?.number ?? ""}. It is unreviewed until someone with runbooks:review reviews it.${warnings.length ? ` ${warnings.join(" ")}` : ""}`);
                  }}
                />
              </div>
            ) : (
              <div className="px-5 py-4">
                {shown?.trust !== "reviewed" && hosted && <UnreviewedNote revision={shown} />}
                {body.trim() ? <RunbookMarkdown body={body} hrefOf={hrefs.page} /> : <p className="text-sm text-ink-muted">This page has no body.</p>}
              </div>
            )}
          </Card>
        </div>
        <div className="min-w-0 space-y-4">
          {shown && hosted && (
            <Card padding="none" data-testid="runbook-provenance">
              <Section title={`Revision #${shown.number}`} />
              <div className="space-y-3 px-4 py-3 text-xs">
                <p className="text-ink-muted">
                  Written by <span className="text-ink"><AuthorLine author={shown.author} /></span>{" "}
                  <span title={formatWhen(shown.createdMs)}>{formatAgo(shown.createdMs)}</span>
                </p>
                {shown.message && <p className="break-words text-ink">{shown.message}</p>}
                {shown.review ? (
                  <p className="text-ink-muted" data-testid="runbook-review">
                    Reviewed by <span className="text-ink">{shown.review.reviewerEmail || shown.review.reviewerUserId}</span>{" "}
                    <span title={formatWhen(shown.review.reviewedMs)}>{formatAgo(shown.review.reviewedMs)}</span>, pinning{" "}
                    <span className="font-mono" title={shown.review.contentHash}>
                      {shortHash(shown.review.contentHash)}
                    </span>
                  </p>
                ) : (
                  <p className="text-ink-muted">Not reviewed.</p>
                )}
                <div className="space-y-1">
                  <p className="font-medium text-ink">Sources</p>
                  <SourcesList sources={shown.sources} hrefs={hrefs} />
                </div>
              </div>
            </Card>
          )}
          {page.links.length > 0 && (
            <Card padding="none" data-testid="runbook-links">
              <Section title="Linked pages" />
              <ul className="space-y-1 px-4 py-3">
                {page.links.map((link) => (
                  <li key={link}>
                    <Link href={hrefs.page(link)} className="font-mono text-xs text-ink underline-offset-2 hover:underline">
                      {link}
                    </Link>
                  </li>
                ))}
              </ul>
            </Card>
          )}
          {hosted && (
            <Card padding="none" data-testid="runbook-history-card">
              <Section title="History" />
              <RunbookHistory
                revisions={revisions.data}
                loading={revisions.isLoading}
                error={!!revisions.error && !revisions.data}
                currentId={currentId}
                hasNextPage={revisions.hasNextPage}
                shownId={shown?.id ?? ""}
                onRead={(id) => onRevision(id === currentId ? undefined : id)}
                onRevert={archived || readOnly || !currentId ? undefined : (target) => setReverting({ target, baseRevisionId: currentId })}
              />
              {revisions.isFetchNextPageError && <p role="alert">More history could not be loaded. Try again.</p>}
              {revisions.hasNextPage && <Button onClick={() => void revisions.fetchNextPage()} disabled={revisions.isFetchingNextPage}>{revisions.isFetchNextPageError ? "Retry loading history" : "Load more history"}</Button>}
            </Card>
          )}
        </div>
      </div>

      <ConfirmationDialog
        open={!!reverting}
        onCancel={() => setReverting(null)}
        onConfirm={onRevert}
        loading={revert.isPending}
        variant="warning"
        title={`Revert ${page.name} to revision #${reverting?.target.number ?? ""}?`}
        description={
          reverting?.target.trust === "reviewed"
            ? "This writes a new revision with that content. It was reviewed, so the new revision carries its review."
            : "This writes a new revision with that content. It was not reviewed, so the page becomes unreviewed."
        }
        confirmLabel="Revert"
      />
      <ArchiveDialog
        open={archiving}
        name={page.name}
        pending={archive.isPending}
        onCancel={() => setArchiving(false)}
        onArchive={(note) => {
          if (!scope.orgId) return;
          archive.mutate(archivePageRequest(scope.orgId, scope.projectId, page.name, note), {
            onSuccess: () => {
              setArchiving(false);
              onArchived();
            },
            onError: (error) => {
              setArchiving(false);
              setActionError(obsErrorMessage(error) || "The page wasn't archived. Try again.");
            },
          });
        }}
      />
    </div>
  );
}

function Actions({
  isCurrent,
  unreviewed,
  access,
  deniedReason,
  reviewing,
  onReview,
  onEdit,
  onArchive,
}: {
  isCurrent: boolean;
  unreviewed: boolean;
  access: ReviewAccess;
  deniedReason: string | null;
  reviewing: boolean;
  onReview: () => void;
  onEdit: () => void;
  onArchive: () => void;
}) {
  const canReview = access !== "no";
  return (
    <div className="space-y-1" data-testid="runbook-actions">
      <div className="flex flex-wrap items-center gap-2">
        {isCurrent && unreviewed && (
          <Button
            variant="primary"
            size="sm"
            leftIcon={<CheckCircle2 className="h-3.5 w-3.5" />}
            onClick={onReview}
            loading={reviewing}
            disabled={!canReview}
            title={canReview ? "Vouch for exactly this revision: any later edit is unreviewed again" : REVIEW_NEEDS}
            aria-describedby={canReview ? undefined : "runbook-review-denied"}
            data-testid="runbook-review"
          >
            Review
          </Button>
        )}
        {isCurrent && (
          <Button variant="outline" size="sm" leftIcon={<Pencil className="h-3.5 w-3.5" />} onClick={onEdit} data-testid="runbook-edit">
            Edit
          </Button>
        )}
        <Button variant="ghost" size="sm" leftIcon={<Archive className="h-3.5 w-3.5" />} onClick={onArchive} data-testid="runbook-archive">
          Archive
        </Button>
      </div>
      {isCurrent && unreviewed && !canReview && (
        <p id="runbook-review-denied" className="text-xs text-ink-muted" data-testid="runbook-review-denied">
          {deniedReason ?? REVIEW_NEEDS}
        </p>
      )}
    </div>
  );
}

/** What an unreviewed page is: evidence to verify, written by whom. */
function UnreviewedNote({ revision }: { revision: RunbookRevision | null }) {
  const agent = revision?.author?.kind === "agent";
  return (
    <p className="mb-3 flex items-start gap-1.5 rounded-md border border-border px-3 py-2 text-xs text-ink" data-testid="runbook-unreviewed-note">
      {agent ? (
        <Bot className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning-ink" aria-hidden="true" />
      ) : (
        <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning-ink" aria-hidden="true" />
      )}
      <span>
        Unreviewed{agent ? ", written by an agent" : ""}: verify it against its sources before acting on it. Agents are told the same.
      </span>
    </p>
  );
}

function ArchiveDialog({ open, name, pending, onCancel, onArchive }: { open: boolean; name: string; pending: boolean; onCancel: () => void; onArchive: (note: string) => void }) {
  const [note, setNote] = useState("");
  return (
    <Modal
      open={open}
      onClose={onCancel}
      title={`Archive ${name}?`}
      description="It stops being listed and resolved, and its name is free again. Its revisions are kept."
      footer={
        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={onCancel}>
            Cancel
          </Button>
          <Button variant="danger" size="sm" loading={pending} onClick={() => onArchive(note)} data-testid="runbook-archive-confirm">
            Archive
          </Button>
        </div>
      }
    >
      <label className="block space-y-1">
        <span className="text-xs font-medium text-ink-muted">Why, or where it went (optional)</span>
        <Textarea value={note} onChange={(event) => setNote(event.target.value)} maxLength={500} placeholder="promoted to docs/runbooks/alerts/error-rate.md" data-testid="runbook-archive-note" />
      </label>
    </Modal>
  );
}

function Section({ title }: { title: string }) {
  return (
    <div className="border-b border-border/60 px-4 py-3">
      <h3 className="text-sm font-medium text-ink">{title}</h3>
    </div>
  );
}

/** "sha256:4f2a91…": enough of a hash to recognise. */
function shortHash(hash: string): string {
  const [algo, hex] = hash.includes(":") ? hash.split(":", 2) : ["", hash];
  return `${algo ? `${algo}:` : ""}${hex.slice(0, 12)}…`;
}
