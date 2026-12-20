// Copyright (c) 2026 Reliant Labs

/**
 * One status incident: its components (with a person's overrides), and every
 * update, newest first: drafts, published,
 * hidden and discarded ones, each visibly what it is, with who wrote it
 * (a person or an agent: private, the console's only).
 *
 * What the reader may do follows GetStatusPage's answer, never a guess:
 *   can_draft    draft an update, resolve (a RESOLVED draft), edit or discard a draft
 *   can_publish  publish a draft (with a preview of exactly what goes public),
 *                override a component, hide a published update
 * The demo console (obsReadOnly) shows the controls disabled, with its reason.
 *
 * Every write names the incident's revision (`newerIncident`: the write's own
 * answer, until the refetch catches up), and a conflict says so and shows the
 * refetched incident (hooks/status-queries.ts useStatusWrite).
 */

import { useState } from "react";
import { ArrowLeft, Bot, User } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import Link from "@/components/forge-ui/link";
import Tag from "@/components/forge-ui/tag";
import {
  StatusComponentState,
  type StatusIncident,
  type StatusPageComponent,
  type StatusUpdate,
} from "@/gen/controlplane/services/status/v1/status_pb";
import { useStatusWrite } from "@/hooks/status-queries";

import { FIELD } from "../../controlStyles";
import { useObsReadOnly } from "../obsReadOnly";
import { ComponentStateLabel, FormError, IncidentStep, PhaseTag, UpdateBody, When } from "./StatusBits";
import { HideDialog, PublishDialog, UpdateDialog, type UpdateDialogMode } from "./StatusDialogs";
import { authorLabel, COMPONENT_STATES, componentNames, draftsOf, IMPACT_LABELS, isResolved, newerIncident, OVERRIDE_STATES, STATUS_LABELS, tsMs, updatePhase } from "./statusModel";

export interface IncidentDetailProps {
  incident: StatusIncident;
  components: readonly StatusPageComponent[];
  canDraft: boolean;
  canPublish: boolean;
  backHref: string;
}

export function IncidentDetail({ incident: read, components, canDraft, canPublish, backHref }: IncidentDetailProps) {
  const [written, setWritten] = useState<StatusIncident>();
  const incident = newerIncident(read, written) ?? read;
  const { readOnly, reason } = useObsReadOnly();
  const draftable = canDraft && !readOnly;
  const publishable = canPublish && !readOnly;
  const lockTitle = readOnly ? reason : undefined;

  const [editing, setEditing] = useState<UpdateDialogMode | null>(null);
  const [publishing, setPublishing] = useState<StatusUpdate | null>(null);
  const [hiding, setHiding] = useState<StatusUpdate | null>(null);
  const [discarding, setDiscarding] = useState<StatusUpdate | null>(null);
  const write = useStatusWrite();
  const [notice, setNotice] = useState<string | null>(null);

  const done = (next: StatusIncident, message?: string) => {
    setWritten(next);
    setEditing(null);
    setPublishing(null);
    setHiding(null);
    setDiscarding(null);
    setNotice(message ?? null);
  };

  const discard = async () => {
    if (!discarding) return;
    const res = await write.run((calls) => calls.discardStatusDraft({ incidentId: incident.id, expectedRevision: incident.revision, updateId: discarding.id }));
    setDiscarding(null);
    if (res?.incident) done(res.incident, "Draft discarded. It stays in the incident's history.");
  };

  const override = async (componentId: string, state: StatusComponentState) => {
    const res = await write.run((calls) => calls.setComponentOverride({ incidentId: incident.id, expectedRevision: incident.revision, componentId, state }));
    if (res?.incident) done(res.incident, state === StatusComponentState.UNSPECIFIED ? "Override cleared: the page shows what the probes measure." : "Override set.");
  };

  const names = componentNames(components);
  const measured = new Map(components.map((component) => [component.id, component.measuredState]));
  const unlisted = components.filter((component) => !incident.components.some((c) => c.componentId === component.id));
  const drafts = draftsOf(incident);
  const updates = [...incident.updates].reverse();
  const resolved = isResolved(incident);

  return (
    <div className="space-y-4" data-testid="status-incident-detail">
      <Link href={backHref} className="inline-flex items-center gap-1 text-ui text-ink-muted hover:text-ink">
        <ArrowLeft className="h-3.5 w-3.5" aria-hidden="true" />
        All incidents
      </Link>

      <Card padding="md">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 space-y-1">
            <h2 className="text-section text-ink">{incident.title}</h2>
            <div className="flex flex-wrap items-center gap-2 text-meta text-ink-muted">
              <IncidentStep incident={incident} />
              <Tag>{IMPACT_LABELS[incident.impact]} impact</Tag>
              <Tag>{incident.public ? "On the public page" : "Not public"}</Tag>
              <When ms={tsMs(incident.startedAt)} label="Started" />
              {resolved && <When ms={tsMs(incident.resolvedAt)} label="· Resolved" />}
            </div>
            <p className="text-meta text-ink-muted">
              Opened by {incident.createdByKind === "agent" ? "an agent" : "a person"}
              {incident.createdBy ? ` (${incident.createdBy})` : ""}
              {incident.alertFingerprint ? ` from alert ${incident.alertFingerprint}` : ""}
            </p>
          </div>
          {canDraft && (
            <div className="flex flex-wrap gap-2">
              <Button variant="secondary" size="sm" disabled={!draftable} title={lockTitle} onClick={() => setEditing({ kind: "new" })} data-testid="status-draft-update">
                {resolved ? "Add a closing note" : "Draft an update"}
              </Button>
              {!resolved && (
                <Button variant="secondary" size="sm" disabled={!draftable} title={lockTitle} onClick={() => setEditing({ kind: "resolve" })} data-testid="status-resolve">
                  Resolve
                </Button>
              )}
            </div>
          )}
        </div>

        {notice && (
          <p role="status" className="mt-3 text-meta text-ink-muted" data-testid="status-write-notice">
            {notice}
          </p>
        )}
        <div className="mt-3">
          <FormError message={write.error} />
        </div>
        {drafts.length > 0 && !canPublish && (
          <p className="mt-3 text-meta text-ink-muted" data-testid="status-awaiting-publish">
            {drafts.length === 1 ? "A draft is" : `${drafts.length} drafts are`} waiting for a person who may publish (status:publish) to publish {drafts.length === 1 ? "it" : "them"} from the console.
          </p>
        )}
      </Card>

      <Card padding="none">
        <div className="border-b border-border-subtle px-4 py-3">
          <h3 className="text-ui font-medium text-ink">Components</h3>
          <p className="text-meta text-ink-muted">An override replaces what the probes measure on the public page, labelled, while this incident is published and not resolved.</p>
        </div>
        <table className="w-full text-ui" aria-label="Affected components">
          <thead>
            <tr className="text-left text-meta text-ink-muted">
              <th className="px-4 py-2 font-medium">Component</th>
              <th className="px-4 py-2 font-medium">Measured</th>
              <th className="px-4 py-2 font-medium">Override</th>
            </tr>
          </thead>
          <tbody>
            {incident.components.map((component) => (
              <tr key={component.componentId} className="border-t border-border-subtle" data-testid={`status-incident-component-${component.componentId}`}>
                <td className="px-4 py-2 text-ink">{names.get(component.componentId) ?? component.componentId}</td>
                <td className="px-4 py-2">
                  <ComponentStateLabel state={measured.get(component.componentId) ?? StatusComponentState.UNSPECIFIED} />
                </td>
                <td className="px-4 py-2">
                  {canPublish ? (
                    <select
                      aria-label={`Override ${names.get(component.componentId) ?? component.componentId}`}
                      value={component.overrideState}
                      disabled={!publishable || write.pending}
                      title={lockTitle}
                      onChange={(event) => void override(component.componentId, Number(event.target.value) as StatusComponentState)}
                      className={FIELD}
                    >
                      <option value={StatusComponentState.UNSPECIFIED}>None (as measured)</option>
                      {OVERRIDE_STATES.map((state) => (
                        <option key={state} value={state}>
                          {COMPONENT_STATES[state].label}
                        </option>
                      ))}
                    </select>
                  ) : component.overrideState !== StatusComponentState.UNSPECIFIED ? (
                    <ComponentStateLabel state={component.overrideState} />
                  ) : (
                    <span className="text-ink-muted">None</span>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {canPublish && unlisted.length > 0 && (
          <div className="border-t border-border-subtle px-4 py-3">
            <select
              aria-label="Override another component"
              value=""
              disabled={!publishable || write.pending}
              title={lockTitle}
              onChange={(event) => event.target.value && void override(event.target.value, StatusComponentState.DEGRADED)}
              className={FIELD}
            >
              <option value="">Add a component as degraded…</option>
              {unlisted.map((component) => (
                <option key={component.id} value={component.id}>
                  {component.name}
                </option>
              ))}
            </select>
          </div>
        )}
      </Card>

      <section aria-label="Updates" className="space-y-2">
        <h3 className="text-ui font-medium text-ink">Updates</h3>
        <ol className="space-y-2">
          {updates.map((update) => (
            <UpdateRow
              key={update.id}
              update={update}
              canDraft={canDraft}
              canPublish={canPublish}
              locked={readOnly || write.pending}
              lockTitle={lockTitle}
              onEdit={() => setEditing({ kind: "edit", update })}
              onDiscard={() => setDiscarding(update)}
              onPublish={() => setPublishing(update)}
              onHide={() => setHiding(update)}
            />
          ))}
        </ol>
      </section>

      <UpdateDialog mode={editing} onClose={() => setEditing(null)} incident={incident} onSaved={(next) => done(next, "Draft saved. Nothing is public until it is published.")} />
      <PublishDialog
        update={publishing}
        onClose={() => setPublishing(null)}
        incident={incident}
        components={components}
        onPublished={(next) => done(next, "Published. The status page shows it within about a minute.")}
      />
      <HideDialog update={hiding} onClose={() => setHiding(null)} incident={incident} onHidden={(next) => done(next, "Hidden. It leaves the status page within about a minute.")} />
      <ConfirmationDialog
        open={!!discarding}
        title="Discard this draft?"
        description="It is never published, and stays in the incident's history as discarded."
        confirmLabel="Discard draft"
        variant="danger"
        loading={write.pending}
        onConfirm={() => void discard()}
        onCancel={() => setDiscarding(null)}
      />
    </div>
  );
}

interface UpdateRowProps {
  update: StatusUpdate;
  canDraft: boolean;
  canPublish: boolean;
  locked: boolean;
  lockTitle?: string;
  onEdit: () => void;
  onDiscard: () => void;
  onPublish: () => void;
  onHide: () => void;
}

function UpdateRow({ update, canDraft, canPublish, locked, lockTitle, onEdit, onDiscard, onPublish, onHide }: UpdateRowProps) {
  const phase = updatePhase(update);
  const author = authorLabel(update);
  const AuthorIcon = update.authorKind === "agent" ? Bot : User;
  const quiet = phase === "discarded" || phase === "hidden";
  return (
    <li
      className={`rounded-xl border p-3 ${phase === "draft" ? "border-dashed border-border-strong" : "border-border"} ${quiet ? "bg-surface-sunken" : "bg-surface"}`}
      data-testid={`status-update-${update.id}`}
      data-phase={phase}
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className={`text-ui font-medium ${quiet ? "text-ink-muted" : "text-ink"}`}>{STATUS_LABELS[update.status]}</span>
        <PhaseTag phase={phase} />
        <span className="inline-flex items-center gap-1 text-meta text-ink-muted" data-testid="status-update-author">
          <AuthorIcon className="h-3 w-3" aria-hidden="true" />
          {author.kind} · {author.who}
        </span>
        <When ms={tsMs(update.publishedAt) ?? tsMs(update.updatedAt) ?? tsMs(update.createdAt)} />
      </div>
      <div className={`mt-2 ${phase === "discarded" ? "line-through decoration-ink-muted/60" : ""}`}>
        <UpdateBody body={update.body} muted={quiet} />
      </div>
      {phase === "hidden" && (
        <p className="mt-2 text-meta text-warning-ink" data-testid="status-update-hidden-reason">
          Hidden from the public page by {update.hiddenBy || "a person"}: {update.hiddenReason}
        </p>
      )}
      {phase === "discarded" && <p className="mt-2 text-meta text-ink-muted">Discarded{update.discardedBy ? ` by ${update.discardedBy}` : ""}; never published.</p>}
      {(phase === "draft" || phase === "published") && (canDraft || canPublish) && (
        <div className="mt-3 flex flex-wrap gap-2">
          {phase === "draft" && canPublish && (
            <Button variant="primary" size="sm" disabled={locked} title={lockTitle} onClick={onPublish} data-testid="status-publish">
              Publish…
            </Button>
          )}
          {phase === "draft" && canDraft && (
            <>
              <Button variant="ghost" size="sm" disabled={locked} title={lockTitle} onClick={onEdit} data-testid="status-edit-draft">
                Edit
              </Button>
              <Button variant="ghost" size="sm" disabled={locked} title={lockTitle} onClick={onDiscard} data-testid="status-discard">
                Discard
              </Button>
            </>
          )}
          {phase === "published" && canPublish && (
            <Button variant="ghost" size="sm" disabled={locked} title={lockTitle} onClick={onHide} data-testid="status-hide">
              Hide…
            </Button>
          )}
        </div>
      )}
    </li>
  );
}
