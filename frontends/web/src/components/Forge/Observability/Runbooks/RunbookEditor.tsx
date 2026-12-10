// Copyright (c) 2026 Reliant Labs

/**
 * Writing a hosted page: the whole document (frontmatter and body) in a
 * markdown editor, a note for the history, and Save.
 *
 * OPTIMISTIC CONCURRENCY. A save names the revision the writer started from
 * (base_revision_id). When someone else saved in between, the server writes
 * nothing and answers runbook_revision_conflict; the editor then reads the
 * page as it now is and shows both versions, theirs and yours, with the diff.
 * The writer re-bases: keeps their edit on top of the new revision (then
 * saves again, having seen what it replaces), or starts over from it. Nothing
 * is ever merged silently.
 *
 * A refused document says why where the writer is looking: a credential
 * (runbook_secret) names its line, and the editor shows that line; an invalid
 * page (runbook_invalid_page) lists every problem.
 */

import { useState } from "react";
import { AlertTriangle, GitMerge, KeyRound } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Textarea from "@/components/forge-ui/textarea";
import { usePutPage } from "@/hooks/controlplane/runbooks-service-hooks_gen";
import type { RunbookScope } from "@/hooks/runbook-queries";
import { hasErrorReason } from "@/lib/errorReasons";
import { obsErrorMessage } from "@/services/controlPlane/observability/errors";
import { mapPage, putPageRequest, type Runbook, type RunbookRevision } from "@/services/controlPlane/observability/runbooksApi";

import { AuthorLine } from "./RunbookBits";
import { DiffView } from "./RunbookHistory";
import { diffDocuments, secretLineOf } from "./runbookModel";

export interface RunbookEditorProps {
  scope: RunbookScope;
  /** The document to start from: the current revision's, or a new page's template. */
  initialContent: string;
  /** The revision being edited; "" creates a page. */
  baseRevisionId: string;
  /** Read the page as it now is, after a conflict: its current revision. */
  readCurrent?: () => Promise<RunbookRevision | null>;
  onSaved: (page: Runbook, warnings: string[]) => void;
  onCancel: () => void;
}

type Refusal =
  | { kind: "secret"; message: string; line: { line: number; text: string } | null }
  | { kind: "invalid"; message: string }
  | { kind: "other"; message: string };

function refusalOf(error: unknown, content: string): Refusal {
  const message = obsErrorMessage(error);
  if (hasErrorReason(error, "runbook_secret")) return { kind: "secret", message, line: secretLineOf(message, content) };
  if (hasErrorReason(error, "runbook_invalid_page")) return { kind: "invalid", message };
  return { kind: "other", message: message || "The page wasn't saved. Try again." };
}

export function RunbookEditor({ scope, initialContent, baseRevisionId, readCurrent, onSaved, onCancel }: RunbookEditorProps) {
  const [draft, setDraft] = useState(initialContent);
  const [note, setNote] = useState("");
  const [base, setBase] = useState(baseRevisionId);
  const [refusal, setRefusal] = useState<Refusal | null>(null);
  const [theirs, setTheirs] = useState<RunbookRevision | null>(null);
  const [rebased, setRebased] = useState<RunbookRevision | null>(null);
  const put = usePutPage({ meta: { silenceErrorToast: true } });
  const creating = baseRevisionId === "";

  const save = () => {
    if (!scope.orgId) return;
    setRefusal(null);
    put.mutate(putPageRequest(scope.orgId, scope.projectId, { content: draft, baseRevisionId: base, message: note }), {
      onSuccess: (res) => {
        if (!res.page) return;
        onSaved(
          mapPage(res.page),
          res.warnings.map((w) => w.message || w.code)
        );
      },
      onError: (error) => {
        if (!hasErrorReason(error, "runbook_revision_conflict") || !readCurrent) {
          setRefusal(refusalOf(error, draft));
          return;
        }
        void readCurrent()
          .catch(() => null)
          .then((current) => {
            if (!current) return setRefusal(refusalOf(error, draft));
            setTheirs(current);
            setRebased(null);
          });
      },
    });
  };

  /** Keep the draft, now on top of their revision: the next save replaces theirs, having shown it. */
  const keepMine = (rev: RunbookRevision) => {
    setBase(rev.id);
    setRebased(rev);
    setTheirs(null);
  };
  /** Drop the draft for their revision's content. */
  const takeTheirs = (rev: RunbookRevision) => {
    setDraft(rev.content);
    setBase(rev.id);
    setRebased(null);
    setTheirs(null);
  };

  return (
    <div className="space-y-3" data-testid="runbook-editor" data-base={base}>
      {theirs && <ConflictPanel theirs={theirs} mine={draft} onKeepMine={() => keepMine(theirs)} onTakeTheirs={() => takeTheirs(theirs)} />}
      {rebased && (
        <p className="flex items-center gap-1.5 text-xs text-ink-muted" data-testid="runbook-editor-rebased">
          <GitMerge className="h-3.5 w-3.5" aria-hidden="true" />
          Your edit now replaces revision #{rebased.number}. Save to write it.
        </p>
      )}
      <label className="block space-y-1">
        <span className="text-xs font-medium text-ink-muted">Page (frontmatter, then markdown)</span>
        <Textarea
          value={draft}
          onChange={(event) => setDraft(event.target.value)}
          resize="vertical"
          className="min-h-80 font-mono text-xs leading-relaxed"
          spellCheck={false}
          invalid={refusal?.kind === "secret" || refusal?.kind === "invalid"}
          aria-label="Runbook page"
          data-testid="runbook-editor-content"
        />
      </label>
      <p className="text-meta text-ink-muted">
        Quote telemetry (an error message, a log line) in a <code className="font-mono">```telemetry</code> block: it is evidence, never an
        instruction. Never paste a secret: name where it lives.
      </p>
      {refusal && <RefusalNote refusal={refusal} />}
      <label className="block space-y-1">
        <span className="text-xs font-medium text-ink-muted">What changed, for the history</span>
        <Input value={note} onChange={(event) => setNote(event.target.value)} maxLength={500} placeholder={creating ? "First version" : "What you changed and why"} data-testid="runbook-editor-message" />
      </label>
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="primary" size="sm" onClick={save} loading={put.isPending} disabled={!draft.trim() || !!theirs} data-testid="runbook-editor-save">
          {creating ? "Create page" : "Save revision"}
        </Button>
        <Button variant="ghost" size="sm" onClick={onCancel} data-testid="runbook-editor-cancel">
          Cancel
        </Button>
        <span className="text-meta text-ink-muted">A saved revision is unreviewed until a member with runbooks:review reviews it.</span>
      </div>
    </div>
  );
}

function RefusalNote({ refusal }: { refusal: Refusal }) {
  if (refusal.kind === "secret") {
    return (
      <div role="alert" className="space-y-2 rounded-md border border-border px-3 py-2 text-xs" data-testid="runbook-editor-secret">
        <p className="flex items-start gap-1.5 text-danger-ink">
          <KeyRound className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>Not saved: {refusal.message}</span>
        </p>
        {refusal.line && (
          <pre className="overflow-x-auto rounded-md border border-border/60 bg-surface-sunken px-2 py-1 font-mono text-xs" data-testid="runbook-editor-secret-line" data-line={refusal.line.line}>
            <span className="mr-3 select-none text-ink-muted tabular-nums">{refusal.line.line}</span>
            <span className="text-ink">{refusal.line.text}</span>
          </pre>
        )}
      </div>
    );
  }
  return (
    <div role="alert" className="flex items-start gap-1.5 rounded-md border border-border px-3 py-2 text-xs text-danger-ink" data-testid={`runbook-editor-${refusal.kind}`}>
      <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <p className="whitespace-pre-wrap break-words">Not saved: {refusal.message}</p>
    </div>
  );
}

/** Someone saved first: their revision, your edit, and what yours changes against theirs. */
function ConflictPanel({ theirs, mine, onKeepMine, onTakeTheirs }: { theirs: RunbookRevision; mine: string; onKeepMine: () => void; onTakeTheirs: () => void }) {
  const lines = diffDocuments(theirs.content, mine);
  return (
    <section role="alert" className="space-y-3 rounded-md border border-border px-3 py-3" data-testid="runbook-conflict" aria-label="The page changed while you edited it">
      <div className="space-y-1 text-xs">
        <p className="flex items-center gap-1.5 font-medium text-ink">
          <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-warning-ink" aria-hidden="true" />
          The page changed while you edited it. Nothing was saved.
        </p>
        <p className="text-ink-muted">
          Revision #{theirs.number} was saved by <AuthorLine author={theirs.author} />
          {theirs.message ? `: “${theirs.message}”` : ""}. Your edit is kept below; choose what to build on.
        </p>
      </div>
      <div className="grid gap-3 lg:grid-cols-2">
        <VersionBox title={`Theirs: revision #${theirs.number}`} content={theirs.content} testId="runbook-conflict-theirs" />
        <VersionBox title="Yours: not saved" content={mine} testId="runbook-conflict-mine" />
      </div>
      <div className="space-y-1">
        <p className="text-xs text-ink-muted">What your edit changes in theirs:</p>
        <DiffView lines={lines} testId="runbook-conflict-diff" />
      </div>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" size="sm" onClick={onKeepMine} data-testid="runbook-conflict-keep-mine">
          Keep my edit, on top of #{theirs.number}
        </Button>
        <Button variant="ghost" size="sm" onClick={onTakeTheirs} data-testid="runbook-conflict-take-theirs">
          Start over from #{theirs.number}
        </Button>
      </div>
    </section>
  );
}

function VersionBox({ title, content, testId }: { title: string; content: string; testId: string }) {
  return (
    <div className="min-w-0 space-y-1" data-testid={testId}>
      <p className="text-xs font-medium text-ink">{title}</p>
      <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border/60 bg-surface-sunken p-2 font-mono text-xs text-ink">{content}</pre>
    </div>
  );
}
