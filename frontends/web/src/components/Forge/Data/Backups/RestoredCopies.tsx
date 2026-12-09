// Copyright (c) 2026 Reliant Labs

/**
 * A database's RESTORED COPIES (restoreModel.ts), under its card: each copy
 * restored from it that is not part of the app yet, with its state, the
 * moment it was restored to and when it expires, and what can be done with
 * it:
 *
 *   Make it part of the app   the exact `forge db restore <env> --adopt
 *                             <name>` (and `--repoint`, to switch the app to
 *                             it), and the forge.ManagedDatabase declaration
 *                             it writes, to paste by hand. Adopting is always
 *                             a main.k change the user deploys: the platform
 *                             never swaps a database under the app.
 *   Keep 14 more days         ExtendRestoredDatabase (admin, no step-up: it
 *                             only keeps data longer), up to 60 days.
 *   Discard                   DiscardRestoredDatabase: typed-name confirm and
 *                             a step-up, like deleting an app; the source is
 *                             never touched.
 */

import { useState } from "react";
import { ChevronDown, ChevronRight, Trash2 } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { FormField } from "@/components/forge-ui/form";
import Input from "@/components/forge-ui/input";
import Label from "@/components/forge-ui/label";
import Modal from "@/components/forge-ui/modal";
import Status from "@/components/forge-ui/status";
import { StepUpPurpose } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import { useDiscardRestoredDatabase, useExtendRestoredDatabase } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import { orgRequest } from "@/lib/orgScope";
import { isStepUpRequired } from "@/services/forge/stepUp";

import { CopyButton, CopyCommand } from "../../Ml/Recommendations/CopyCommand";
import { refusalText, type OrgAuthority } from "../../orgAuthority";
import { StepUpPanel } from "../../Secrets/StepUpDialog";
import { isStepUpCancelled, useStepUpGate } from "../../Secrets/useStepUpGate";
import { RESTORE_STATE, RESTORED_COPY_NEEDS_ADMIN, adoptCommand, expiresInText, type RestoredCopy } from "./restoreModel";

export interface RestoredCopiesProps {
  copies: readonly RestoredCopy[];
  orgId: string | null;
  environment: string;
  environmentId: string;
  authority: OrgAuthority;
  now?: number;
}

export function RestoredCopies({ copies, orgId, environment, environmentId, authority, now = Date.now() }: RestoredCopiesProps) {
  if (copies.length === 0) return null;
  return (
    <section className="space-y-2" data-testid="restored-copies" aria-labelledby="restored-copies-head">
      <h3 id="restored-copies-head" className="text-ui font-medium text-ink">
        Restored copies
      </h3>
      <p className="text-meta text-ink-muted">Separate databases, not part of the app until you adopt one. Your app keeps using the original.</p>
      {/* An inset well, not a card in a card (web-styling, Elevation). */}
      <ul className="divide-y divide-border-subtle overflow-hidden rounded-xl border border-border/60 bg-surface-sunken">
        {copies.map((copy) => (
          <CopyRow key={copy.id} copy={copy} orgId={orgId} environment={environment} environmentId={environmentId} authority={authority} now={now} />
        ))}
      </ul>
    </section>
  );
}

function CopyRow({ copy, orgId, environment, environmentId, authority, now }: { copy: RestoredCopy; orgId: string | null; environment: string; environmentId: string; authority: OrgAuthority; now: number }) {
  const [adoptOpen, setAdoptOpen] = useState(false);
  const [discardOpen, setDiscardOpen] = useState(false);
  const extend = useExtendRestoredDatabase();
  const state = RESTORE_STATE[copy.state];
  const member = authority === "member";
  const expires = expiresInText(copy.expiresAt, now);
  const extendReason = member ? RESTORED_COPY_NEEDS_ADMIN : copy.extend.allowed ? undefined : copy.extend.reason;
  return (
    <li className="space-y-2 px-3 py-2.5" data-testid={`restored-copy-${copy.name}`} data-state={copy.state}>
      <div className="flex flex-wrap items-start gap-x-3 gap-y-2">
        <div className="min-w-0 flex-1 space-y-0.5">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <Status tone={state.tone} label={state.label} busy={state.busy} size="sm" />
            <span className="font-mono text-ui text-ink">{copy.name}</span>
          </div>
          <p className="text-meta text-ink-muted">
            {copy.restoredTo ? (
              <>
                Restored to <span title={copy.restoredTo}>{formatAbsoluteTime(copy.restoredTo)}</span>
              </>
            ) : (
              "Restored to the latest point"
            )}
            {expires && (
              <>
                {" · "}
                <span title={copy.expiresAt ? formatAbsoluteTime(copy.expiresAt) : undefined} data-testid="restored-copy-expires">
                  discarded {expires} unless adopted
                </span>
              </>
            )}
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center justify-end gap-2">
        {copy.state === "ready" && copy.adoptSnippet && (
          <Button
            variant="ghost"
            size="sm"
            leftIcon={adoptOpen ? <ChevronDown aria-hidden="true" /> : <ChevronRight aria-hidden="true" />}
            aria-expanded={adoptOpen}
            onClick={() => setAdoptOpen((was) => !was)}
            data-testid="restored-copy-adopt-toggle"
          >
            Make it part of the app
          </Button>
        )}
        {copy.state === "ready" && (
          <Button
            variant="outline"
            size="sm"
            disabled={!!extendReason}
            title={extendReason}
            loading={extend.isPending}
            onClick={() => extend.mutate(orgRequest({ id: copy.id }, orgId))}
            data-testid="restored-copy-extend"
          >
            Keep 14 more days
          </Button>
        )}
        {copy.canDiscard && (
          <Button
            variant="ghost"
            size="sm"
            leftIcon={<Trash2 aria-hidden="true" />}
            disabled={member}
            title={member ? RESTORED_COPY_NEEDS_ADMIN : undefined}
            onClick={() => setDiscardOpen(true)}
            data-testid="restored-copy-discard"
          >
            Discard
          </Button>
        )}
        </div>
      </div>
      {copy.state === "failed" && copy.failureReason && (
        <p className="break-words font-mono text-code text-danger-ink" data-testid="restored-copy-failure">
          {copy.failureReason}
        </p>
      )}
      {extend.error && (
        <p role="alert" className="text-meta text-danger-ink">
          {refusalText(extend.error, RESTORED_COPY_NEEDS_ADMIN)}
        </p>
      )}
      {adoptOpen && <AdoptInstructions copy={copy} environment={environment} />}
      <DiscardDialog open={discardOpen} onClose={() => setDiscardOpen(false)} copy={copy} orgId={orgId} environment={environment} environmentId={environmentId} />
    </li>
  );
}

/** How the copy becomes part of the app: a main.k change, written by forge or pasted, then deployed. */
function AdoptInstructions({ copy, environment }: { copy: RestoredCopy; environment: string }) {
  return (
    <div className="space-y-3 pt-1" data-testid="restored-copy-adopt">
      <p className="text-meta text-ink-muted">
        Adopting declares <span className="font-mono text-ink">{copy.name}</span> in {environment}&apos;s main.k; your next deploy makes it part of the
        app and it no longer expires. Nothing changes until you deploy.
      </p>
      <CopyCommand
        label={`Keep both: ${copy.source} stays what the app uses (copy rows back yourself)`}
        command={adoptCommand(environment, copy.name, false)}
        testId="restored-copy-adopt-command"
      />
      <CopyCommand
        label={`Switch the app to ${copy.name}: every reference to ${copy.source} points at it`}
        command={adoptCommand(environment, copy.name, true)}
        testId="restored-copy-repoint-command"
      />
      <figure className="min-w-0 space-y-1" data-testid="restored-copy-snippet">
        <figcaption className="flex items-center justify-between gap-2 text-meta font-medium text-ink-muted">
          Or add this to main.k by hand
          <CopyButton text={copy.adoptSnippet} label="Copy" />
        </figcaption>
        <pre className="overflow-x-auto whitespace-pre rounded-md border border-border/60 bg-surface px-3 py-2 font-mono text-code text-ink">{copy.adoptSnippet}</pre>
      </figure>
    </div>
  );
}

/** Discard: the name typed back, then a step-up (the copy's data goes with it). The AppDeletion pattern. */
function DiscardDialog({
  open,
  onClose,
  copy,
  orgId,
  environment,
  environmentId,
}: {
  open: boolean;
  onClose: () => void;
  copy: RestoredCopy;
  orgId: string | null;
  environment: string;
  environmentId: string;
}) {
  return open ? <DiscardDialogOpen onClose={onClose} copy={copy} orgId={orgId} environment={environment} environmentId={environmentId} /> : null;
}

function DiscardDialogOpen({ onClose, copy, orgId, environment, environmentId }: { onClose: () => void; copy: RestoredCopy; orgId: string | null; environment: string; environmentId: string }) {
  const gate = useStepUpGate(environmentId, { purpose: StepUpPurpose.DATABASE_RESTORE });
  const discard = useDiscardRestoredDatabase();
  const [typed, setTyped] = useState("");
  const [error, setError] = useState<unknown>(null);
  const matches = typed === copy.name;
  const pending = discard.isPending || gate.state.phase === "retrying";

  async function proceed() {
    if (!matches || pending) return;
    setError(null);
    try {
      await gate.run(() => discard.mutateAsync(orgRequest({ id: copy.id, confirmName: typed }, orgId)));
      onClose();
    } catch (err) {
      if (!isStepUpCancelled(err)) setError(err);
    }
  }

  const stepping = gate.isOpen;
  return (
    <Modal
      open
      onClose={() => {
        if (stepping) gate.cancel();
        else if (!pending) onClose();
      }}
      size="md"
      title={stepping ? "Confirm it's you" : `Discard ${copy.name}?`}
      closeOnOverlay={false}
      footer={
        stepping ? undefined : (
          <>
            <Button variant="outline" size="sm" onClick={onClose} disabled={pending}>
              Cancel
            </Button>
            <Button variant="danger" size="sm" disabled={!matches} loading={pending} onClick={() => void proceed()} data-testid="discard-proceed">
              Discard {copy.name}
            </Button>
          </>
        )
      }
    >
      {stepping && <StepUpPanel gate={gate} env={environment} />}
      <div className={stepping ? "hidden" : "space-y-4 text-ui text-ink"} data-testid="discard-dialog">
        <p className="text-ink-muted">
          Deletes <span className="font-mono text-ink">{copy.name}</span> and every row written to it since it was restored. It cannot be undone.{" "}
          <span className="font-mono text-ink">{copy.source}</span>, the database it was restored from, is not touched.
        </p>
        <FormField className="space-y-1.5">
          <Label>Type {copy.name} to confirm</Label>
          <Input
            value={typed}
            onChange={(event) => setTyped(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter") void proceed();
            }}
            autoComplete="off"
            spellCheck={false}
            className="font-mono"
            data-testid="discard-confirm-input"
          />
        </FormField>
        {error !== null && !isStepUpRequired(error) && (
          <p role="alert" className="text-ui text-danger-ink" data-testid="discard-error">
            {refusalText(error, RESTORED_COPY_NEEDS_ADMIN)}
          </p>
        )}
      </div>
    </Modal>
  );
}
