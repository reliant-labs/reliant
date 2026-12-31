// Copyright (c) 2026 Reliant Labs

/**
 * The messaging angles (ListAngles / UpdateAngle), in the order they want
 * attention: the drafts an agent wrote, which wait for a person, then what is
 * active, a person's own drafts, and the archived ones on request. Making one
 * active or archiving it is a person's act (internal/gtm/angles.go); each
 * card shows the whole angle, so "Make active" is pressed on what was read,
 * at the revision on screen. Editing is AngleForm.
 */

import { Pencil, Plus, UserRound } from "lucide-react";
import { useState } from "react";

import Badge from "@/components/forge-ui/badge";
import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import EmptyState from "@/components/forge-ui/empty_state";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Tag from "@/components/forge-ui/tag";
import { GtmAngleSource, GtmAngleStatus, type GtmAngle } from "@/gen/reliant/v1/gtm_voice_pb";
import { useListAngles, useUpdateAngle } from "@/hooks/gtm-service-hooks_gen";

import { usePersonNames } from "../Approvals/usePersonNames";
import { DraftedByAgentTag } from "../Positioning/PositioningHistory";
import { useGtmOrgId } from "../shared/GtmShell";
import { ClaimStatusBadge, formatDay } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";
import { AngleForm } from "./AngleForm";
import { LongText } from "./LongText";
import { proofStatusOf } from "./voice";

/** An agent's draft: it waits for a person to make it active, change it or archive it. */
const isWaiting = (a: GtmAngle) => a.status === GtmAngleStatus.DRAFT && a.source === GtmAngleSource.AGENT;

export function AnglesSection() {
  const orgId = useGtmOrgId();
  const q = useListAngles({ orgId }, { enabled: !!orgId });
  const personName = usePersonNames(orgId);
  // undefined: closed; null: a new angle; an id: editing that angle, read live from the list.
  const [editing, setEditing] = useState<string | null | undefined>(undefined);
  const [showArchived, setShowArchived] = useState(false);
  const angles = q.data?.angles;
  const all = angles ?? [];
  const editingAngle = typeof editing === "string" ? all.find((a) => a.id === editing) : undefined;
  const archived = all.filter((a) => a.status === GtmAngleStatus.ARCHIVED);
  const groups = [
    { title: "Waiting for you", note: "An agent drafted these. Your campaigns can use one once you make it active.", angles: all.filter(isWaiting) },
    { title: "Active", angles: all.filter((a) => a.status === GtmAngleStatus.ACTIVE) },
    { title: "Drafts", angles: all.filter((a) => a.status === GtmAngleStatus.DRAFT && !isWaiting(a)) },
    { title: "Archived", angles: showArchived ? archived : [] },
  ].filter((g) => g.angles.length > 0);

  return (
    <section aria-labelledby="gtm-angles" className="space-y-4" data-testid="gtm-angles">
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <div className="max-w-prose space-y-1">
          <h2 id="gtm-angles" className="text-section text-ink">
            Messaging angles
          </h2>
          <p className="text-ui text-ink-muted">
            An angle is what a campaign leads with: who it speaks to, the points to make, and the facts behind them. Pick one on a campaign&apos;s page. Agents can draft an angle; only a person makes it active.
          </p>
        </div>
        <Button variant="secondary" size="sm" leftIcon={<Plus />} onClick={() => setEditing(null)} disabled={!angles} aria-haspopup="dialog">
          New angle
        </Button>
      </div>
      {!angles ? (
        q.isError ? (
          <EmptyState title="Couldn't load your angles" description="Something went wrong reading them." actionLabel="Try again" onAction={() => void q.refetch()} />
        ) : (
          <SkeletonLoader variant="card" count={2} />
        )
      ) : all.length === 0 ? (
        <Card>
          <p className="max-w-prose text-ui text-ink-muted">No angles yet. Start with one: the customer you want, the point that wins them over, and what you never say to them.</p>
        </Card>
      ) : (
        <>
          {groups.map((g) => (
            <div key={g.title} role="group" aria-label={g.title} className="space-y-3">
              <div>
                <h3 className="text-ui font-semibold text-ink">
                  {g.title} <span className="font-normal tabular-nums text-ink-muted">{g.angles.length}</span>
                </h3>
                {g.note && <p className="text-meta text-ink-muted">{g.note}</p>}
              </div>
              {g.angles.map((a) => (
                <AngleCard key={a.id} angle={a} personName={personName} onEdit={() => setEditing(a.id)} />
              ))}
            </div>
          ))}
          {archived.length > 0 && (
            <Button variant="ghost" size="sm" aria-expanded={showArchived} onClick={() => setShowArchived(!showArchived)}>
              {showArchived ? "Hide archived" : `Show archived (${archived.length})`}
            </Button>
          )}
        </>
      )}
      {(editing === null || editingAngle) && <AngleForm key={editing ?? "new"} angle={editingAngle} taken={all.map((a) => a.key)} onClose={() => setEditing(undefined)} />}
    </section>
  );
}

function StatusBadge({ angle }: { angle: GtmAngle }) {
  if (angle.status === GtmAngleStatus.ACTIVE) return <Badge label="Active" variant="success" size="sm" />;
  if (angle.status === GtmAngleStatus.ARCHIVED) return <Badge label="Archived" variant="neutral" size="sm" />;
  return <Badge label="Draft" variant={isWaiting(angle) ? "warning" : "neutral"} size="sm" />;
}

function AngleCard({ angle, personName, onEdit }: { angle: GtmAngle; personName: (id: string) => string; onEdit: () => void }) {
  const orgId = useGtmOrgId();
  const onError = useGtmWriteError();
  const update = useUpdateAngle({ onError });
  const [archiving, setArchiving] = useState(false);
  const setStatus = (status: GtmAngleStatus) => update.mutate({ orgId, id: angle.id, expectedRevision: angle.revision, status });
  const pending = update.isPending ? update.variables?.status : undefined;
  const active = angle.status === GtmAngleStatus.ACTIVE;
  const archived = angle.status === GtmAngleStatus.ARCHIVED;
  // A draft's last change may be an agent's, and the record does not say which; past that only a person changes it.
  const changedBy = angle.status !== GtmAngleStatus.DRAFT && angle.updatedBy ? ` by ${personName(angle.updatedBy)},` : "";
  const lists = [
    { label: "Key points", lines: angle.keyPoints },
    { label: "Do", lines: angle.dos },
    { label: "Don't", lines: angle.donts },
  ].filter((l) => l.lines.length > 0);

  return (
    <Card role="article" aria-label={angle.name} data-testid="gtm-angle">
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <h4 className="min-w-0 break-words text-ui font-semibold text-ink">{angle.name}</h4>
            <StatusBadge angle={angle} />
            {angle.source === GtmAngleSource.AGENT ? <DraftedByAgentTag /> : <Tag icon={<UserRound className="size-3" aria-hidden="true" />}>Drafted by a person</Tag>}
          </div>
          <p className="text-meta text-ink-muted">
            Last changed{changedBy} {formatDay(angle.updatedAt)}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-1" role="group" aria-label={`Actions: ${angle.name}`}>
          {!active && (
            <Button variant="outline" size="sm" loading={pending === GtmAngleStatus.ACTIVE} disabled={update.isPending} onClick={() => setStatus(GtmAngleStatus.ACTIVE)} aria-label={`Make active: ${angle.name}`}>
              Make active
            </Button>
          )}
          <Button variant="ghost" size="sm" leftIcon={<Pencil />} onClick={onEdit} disabled={update.isPending} aria-haspopup="dialog" aria-label={`Edit: ${angle.name}`}>
            Edit
          </Button>
          {!archived && (
            <Button variant="ghost" size="sm" loading={pending === GtmAngleStatus.ARCHIVED} disabled={update.isPending} onClick={() => setArchiving(true)} aria-haspopup="dialog" aria-label={`Archive: ${angle.name}`}>
              Archive
            </Button>
          )}
        </div>
      </div>
      <div className="mt-4 space-y-4">
        {angle.audienceMd.trim() && (
          <div>
            <h5 className="text-meta text-ink-muted">Audience</h5>
            <LongText text={angle.audienceMd} label={`Audience of ${angle.name}`} />
          </div>
        )}
        {lists.length > 0 && (
          <div className="grid gap-x-6 gap-y-4 sm:grid-cols-2 lg:grid-cols-3">
            {lists.map((l) => (
              <div key={l.label} className="min-w-0">
                <h5 className="text-meta text-ink-muted">{l.label}</h5>
                <ul className="mt-0.5 list-disc space-y-0.5 pl-4 text-ui text-ink">
                  {l.lines.map((line, i) => (
                    <li key={i} className="break-words">
                      {line}
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        )}
        {angle.proofs.length > 0 && (
          <div>
            <h5 className="text-meta text-ink-muted">Proof facts</h5>
            <ul className="mt-1 space-y-1.5 text-ui text-ink">
              {angle.proofs.map((p) => (
                <li key={p.claimId} className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <span className="min-w-0 break-words">{p.text}</span>
                  <ClaimStatusBadge status={proofStatusOf(p.status)} />
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
      <ConfirmationDialog
        open={archiving}
        variant="warning"
        title={`Archive “${angle.name}”?`}
        description={active ? "A campaign that uses it writes its next drafts without an angle until you pick another. You can make it active again later." : "You can make it active later."}
        confirmLabel="Archive"
        onCancel={() => setArchiving(false)}
        onConfirm={() => {
          setArchiving(false);
          setStatus(GtmAngleStatus.ARCHIVED);
        }}
      />
    </Card>
  );
}
