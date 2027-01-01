// Copyright (c) 2026 Reliant Labs

/**
 * Create or edit a messaging angle (CreateAngle / UpdateAngle).
 *
 * The form holds only what the person changed; everything else shows the angle
 * as it is now. So an edit sends only the changed fields, and when someone
 * else changed the angle meanwhile, their other fields stay, the person's
 * text stays, and the form names the fields both changed before a save
 * replaces them. A new angle's key is made from its name (angleKeyOf).
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { useState } from "react";

import Button from "@/components/forge-ui/button";
import Combobox from "@/components/forge-ui/combobox";
import Input from "@/components/forge-ui/input";
import Modal from "@/components/forge-ui/modal";
import Textarea from "@/components/forge-ui/textarea";
import { GtmClaimStatus } from "@/gen/reliant/v1/gtm_pb";
import { GtmAngleStatus, type GtmAngle } from "@/gen/reliant/v1/gtm_voice_pb";
import { gtmServiceKeys, useCreateAngle, useListClaims, useUpdateAngle } from "@/hooks/gtm-service-hooks_gen";

import { useGtmOrgId } from "../shared/GtmShell";
import { CLAIM_STATUS } from "../shared/ui";
import { useGtmEditError } from "../shared/writes";
import { angleKeyOf, lengthOf, linesOf, proofStatusOf } from "./voice";

/** The service's limits (internal/gtm/angles.go). */
const NAME_MAX = 200;
const AUDIENCE_MAX = 10000;
const LINES_MAX = 20;
const LINE_MAX = 500;
const PROOFS_MAX = 20;
/** The most facts the picker offers; the list's own page limit. */
const CLAIMS_PAGE = 500;

/** An angle as the form holds it: a list is one entry per line. */
interface Fields {
  name: string;
  audienceMd: string;
  keyPoints: string;
  dos: string;
  donts: string;
  claimIds: string[];
}
type Field = keyof Fields;

const LABEL: Record<Field, string> = { name: "Name", audienceMd: "Audience", keyPoints: "Key points", dos: "Do", donts: "Don't", claimIds: "Proof facts" };
const FIELDS = Object.keys(LABEL) as Field[];
const LISTS = ["keyPoints", "dos", "donts"] as const;

const fieldsOf = (a: GtmAngle | undefined): Fields => ({
  name: a?.name ?? "",
  audienceMd: a?.audienceMd ?? "",
  keyPoints: (a?.keyPoints ?? []).join("\n"),
  dos: (a?.dos ?? []).join("\n"),
  donts: (a?.donts ?? []).join("\n"),
  claimIds: (a?.proofs ?? []).map((p) => p.claimId),
});
const same = (a: Fields, b: Fields, f: Field) => String(a[f]) === String(b[f]);

export function AngleForm({ angle, taken, onClose }: { angle: GtmAngle | undefined; taken: readonly string[]; onClose: () => void }) {
  const orgId = useGtmOrgId();
  const client = useQueryClient();
  const claimsQ = useListClaims({ orgId, pageSize: CLAIMS_PAGE }, { enabled: !!orgId });
  const [opened] = useState(angle);
  const [edits, setEdits] = useState<Partial<Fields>>({});
  const [nameTaken, setNameTaken] = useState(false);
  const onEditError = useGtmEditError();
  const createA = useCreateAngle({
    onSuccess: onClose,
    onError: (error: unknown) => {
      if (error instanceof ConnectError && error.code === Code.AlreadyExists) {
        // Someone added one of that name since the list was read. The re-read names it, and the next save goes in beside it.
        setNameTaken(true);
        void client.invalidateQueries({ queryKey: gtmServiceKeys.all });
      } else onEditError(error);
    },
  });
  const updateA = useUpdateAngle({ onSuccess: onClose, onError: onEditError });
  const busy = createA.isPending || updateA.isPending;

  const was = fieldsOf(opened);
  const now = fieldsOf(angle);
  const value: Fields = { ...now, ...edits };
  const set = <F extends Field>(field: F, v: Fields[F]) => setEdits((cur) => ({ ...cur, [field]: v }));
  const changed = FIELDS.filter((f) => !same(value, now, f));
  const moved = !!angle && angle.revision !== opened?.revision && !busy;
  // Changed by both since the form opened: a save replaces theirs.
  const clashes = changed.filter((f) => !same(was, now, f));

  const problems = [
    !value.name.trim() && "Give it a name.",
    lengthOf(value.audienceMd) > AUDIENCE_MAX && `Audience is over ${AUDIENCE_MAX.toLocaleString()} characters.`,
    ...LISTS.map((f) => linesOf(value[f]).length > LINES_MAX && `${LABEL[f]}: at most ${LINES_MAX} lines.`),
    ...LISTS.map((f) => linesOf(value[f]).some((l) => lengthOf(l) > LINE_MAX) && `${LABEL[f]}: a line is over ${LINE_MAX} characters.`),
    value.claimIds.length > PROOFS_MAX && `At most ${PROOFS_MAX} proof facts.`,
  ].filter(Boolean) as string[];

  const add = (status: GtmAngleStatus) => {
    setNameTaken(false);
    createA.mutate({
      orgId,
      key: angleKeyOf(value.name, taken),
      name: value.name.trim(),
      audienceMd: value.audienceMd,
      keyPoints: linesOf(value.keyPoints),
      dos: linesOf(value.dos),
      donts: linesOf(value.donts),
      claimIds: value.claimIds,
      status,
    });
  };
  const save = (a: GtmAngle) => {
    const list = (f: (typeof LISTS)[number]) => (changed.includes(f) ? { values: linesOf(value[f]) } : undefined);
    updateA.mutate({
      orgId,
      id: a.id,
      expectedRevision: a.revision,
      name: changed.includes("name") ? value.name.trim() : undefined,
      audienceMd: changed.includes("audienceMd") ? value.audienceMd : undefined,
      keyPoints: list("keyPoints"),
      dos: list("dos"),
      donts: list("donts"),
      claimIds: changed.includes("claimIds") ? { values: value.claimIds } : undefined,
    });
  };

  // The facts to pick from. A retired one is offered only where it is already picked, as is one past the first page.
  const statusLabel = (s: GtmClaimStatus) => CLAIM_STATUS[s]?.label ?? "Unknown";
  const facts = new Map<string, { value: string; label: string; description: string }>();
  for (const p of [...(opened?.proofs ?? []), ...(angle?.proofs ?? [])]) facts.set(p.claimId, { value: p.claimId, label: p.text, description: statusLabel(proofStatusOf(p.status)) });
  for (const c of claimsQ.data?.claims ?? []) if (c.status !== GtmClaimStatus.RETIRED || facts.has(c.id)) facts.set(c.id, { value: c.id, label: c.text, description: statusLabel(c.status) });
  const factText = (id: string) => facts.get(id)?.label ?? "A fact";
  const theirs = (f: Field) => (f === "claimIds" ? now.claimIds.map(factText).join("\n") : now[f]).trim() || "(empty)";

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      sheetOnMobile
      closeOnOverlay={false}
      title={angle ? "Edit angle" : "New angle"}
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-3">
          <p className="text-meta text-ink-muted">{problems.join(" ")}</p>
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" size="sm" onClick={onClose} disabled={busy}>
              Cancel
            </Button>
            {angle ? (
              <Button variant="primary" size="sm" onClick={() => save(angle)} loading={busy} disabled={problems.length > 0 || changed.length === 0}>
                Save
              </Button>
            ) : (
              <>
                <Button variant="secondary" size="sm" onClick={() => add(GtmAngleStatus.DRAFT)} disabled={busy || problems.length > 0}>
                  Save as draft
                </Button>
                <Button variant="primary" size="sm" onClick={() => add(GtmAngleStatus.ACTIVE)} loading={busy} disabled={problems.length > 0}>
                  Save and make active
                </Button>
              </>
            )}
          </div>
        </div>
      }
    >
      <div className="space-y-4 text-ui" data-testid="gtm-angle-form">
        {moved && (
          <div className="space-y-1 rounded-md bg-warning-surface px-3 py-2 text-meta text-warning-ink" role="status" data-testid="gtm-angle-moved">
            <p>
              Someone else changed this angle while you were editing. Your text is kept.{" "}
              {clashes.length > 0 ? "Saving replaces theirs here, and Cancel keeps theirs:" : "Saving keeps their changes too."}
            </p>
            {clashes.map((f) => (
              <p key={f} className="max-h-32 overflow-y-auto whitespace-pre-wrap break-words">
                <span className="font-medium">{LABEL[f]} now:</span> {theirs(f)}
              </p>
            ))}
          </div>
        )}
        {nameTaken && (
          <p className="text-danger-ink" role="alert">
            Someone just added an angle with this name. Change the name, or save again to keep both.
          </p>
        )}
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Name</span>
          <Input value={value.name} onChange={(e) => set("name", e.target.value)} maxLength={NAME_MAX} placeholder="Fresh by the date on the bag" />
        </label>
        <label className="block space-y-1.5">
          <span className="font-medium text-ink">Audience</span>
          <Textarea value={value.audienceMd} onChange={(e) => set("audienceMd", e.target.value)} rows={3} resize="vertical" placeholder="Who it speaks to, and what they care about." />
        </label>
        <ListField label="Key points" hint="The points to make, one per line." value={value.keyPoints} onChange={(v) => set("keyPoints", v)} />
        <div className="grid gap-4 sm:grid-cols-2">
          <ListField label="Do" hint="One per line." value={value.dos} onChange={(v) => set("dos", v)} />
          <ListField label="Don't" hint="One per line." value={value.donts} onChange={(v) => set("donts", v)} />
        </div>
        <div className="space-y-1.5">
          <label className="block font-medium text-ink" htmlFor="gtm-angle-proofs">
            Proof facts
          </label>
          <Combobox
            id="gtm-angle-proofs"
            multiple
            options={[...facts.values()]}
            value={value.claimIds}
            onChange={(ids) => set("claimIds", ids)}
            loading={claimsQ.isPending}
            placeholder="Choose facts"
            searchPlaceholder="Search facts"
            emptyMessage={claimsQ.isError ? "Couldn't load your facts" : "No facts found"}
          />
          <p className="text-meta text-ink-muted">Facts that back this angle up, from Positioning &amp; facts.</p>
        </div>
      </div>
    </Modal>
  );
}

function ListField({ label, hint, value, onChange }: { label: string; hint: string; value: string; onChange: (v: string) => void }) {
  return (
    <label className="block space-y-1.5">
      <span className="font-medium text-ink">
        {label} <span className="font-normal text-ink-muted">{hint}</span>
      </span>
      <Textarea value={value} onChange={(e) => onChange(e.target.value)} rows={4} resize="vertical" aria-label={label} />
    </label>
  );
}
