// Copyright (c) 2026 Reliant Labs

/**
 * The style guides (GetStyleGuides / UpdateStyleGuide): the org's own voice,
 * then a guide per channel and per type of writing. They are listed in the
 * order a draft's brief puts them (internal/gtm/brief.go), broadest first, so
 * "lower on the page wins" is the rule. Only a person writes one.
 *
 * An angle's own guide (scope ANGLE) is not offered here: an angle has its
 * do's and don'ts for that. One that exists is still listed, because drafts
 * follow it.
 */

import { create } from "@bufbuild/protobuf";
import { useQueryClient } from "@tanstack/react-query";
import { Pencil } from "lucide-react";
import { useId, useState } from "react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Textarea from "@/components/forge-ui/textarea";
import { GtmChannelStatus, GtmItemFormat } from "@/gen/reliant/v1/gtm_pb";
import { GetStyleGuidesResponseSchema, GtmStyleScope, type GetStyleGuidesResponse, type GtmStyleGuide } from "@/gen/reliant/v1/gtm_voice_pb";
import { gtmServiceQueries, useGetStyleGuides, useListAngles, useListChannels, useUpdateStyleGuide } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";

import { usePersonNames } from "../Approvals/usePersonNames";
import { useGtmOrgId } from "../shared/GtmShell";
import { formatDay, formatLabel, ITEM_FORMATS } from "../shared/ui";
import { useGtmEditError } from "../shared/writes";
import { LongText } from "./LongText";
import { formatRef, GUIDE_MAX, isWritten, lengthOf } from "./voice";

/** What a type of writing covers, where its name alone does not say. */
const FORMAT_HINT: Partial<Record<GtmItemFormat, string>> = {
  [GtmItemFormat.SHORT_POST]: "social, forum and community posts",
  [GtmItemFormat.LONG_POST]: "blog posts and articles",
  [GtmItemFormat.COLD_OUTREACH]: "first emails to people who don't know you",
  [GtmItemFormat.MEDIA_PITCH]: "pitches to journalists, podcasts and newsletters",
};

const VOICE_PLACEHOLDER = "Warm and plain. Short sentences, one idea each.\nSay “people”, not “users”. Never say “revolutionary”.\nA line we like: “Pick a day, and we bring it to you.”";

/** One thing a guide can be for: a channel, a type of writing. */
interface GuideTarget {
  ref: string;
  label: string;
  hint?: string;
}

export function StyleGuidesSection() {
  const orgId = useGtmOrgId();
  const guidesQ = useGetStyleGuides({ orgId }, { enabled: !!orgId });
  const channelsQ = useListChannels({ orgId }, { enabled: !!orgId });
  const anglesQ = useListAngles({ orgId }, { enabled: !!orgId });
  const personName = usePersonNames(orgId);
  const [voiceOpen, setVoiceOpen] = useState(false);

  // What is on screen stays while a re-read fails: someone may be typing in it.
  const guides = guidesQ.data?.guides;
  const of = (scope: GtmStyleScope) => (guides ?? []).filter((g) => g.scope === scope);
  const formats: GuideTarget[] = ITEM_FORMATS.map((f) => ({ ref: formatRef(f), label: formatLabel(f), hint: FORMAT_HINT[f] }));
  const channels = channelsQ.data?.channels ?? [];
  const byAngle = of(GtmStyleScope.ANGLE);

  return (
    <section aria-labelledby="gtm-style-guides" className="space-y-4">
      <div className="max-w-prose space-y-1">
        <h2 id="gtm-style-guides" className="text-section text-ink">
          Style guides
        </h2>
        <p className="text-ui text-ink-muted">
          Write them in your own words. A more specific guide wins over a general one: a channel&apos;s over your voice, and a type of writing&apos;s over both. A change applies from the next draft; drafts already written stay as they
          are.
        </p>
      </div>
      {!guides ? (
        guidesQ.isError ? (
          <EmptyState title="Couldn't load your style guides" description="Something went wrong reading them." actionLabel="Try again" onAction={() => void guidesQ.refetch()} />
        ) : (
          <SkeletonLoader variant="card" count={2} />
        )
      ) : (
        <>
          <Card data-testid="gtm-voice-org">
            <GuideEntry
              scope={GtmStyleScope.ORG}
              target={{ ref: "", label: "Your voice", hint: "every draft" }}
              guide={of(GtmStyleScope.ORG)[0]}
              personName={personName}
              editing={voiceOpen}
              onEdit={() => setVoiceOpen(true)}
              onClose={() => setVoiceOpen(false)}
            />
          </Card>
          <GuideGroup
            title="By channel"
            description="For one place you publish, such as LinkedIn or your newsletter."
            empty={
              channelsQ.isError ? (
                "Couldn't load your channels, so a guide can't be added for one right now."
              ) : channelsQ.isSuccess && channels.length === 0 ? (
                <>
                  No channels yet. Add one on{" "}
                  <Link href={gtmPath("channels")} className="font-medium text-ink underline underline-offset-2">
                    Channels
                  </Link>{" "}
                  first.
                </>
              ) : (
                "None yet. Every channel follows your voice."
              )
            }
            scope={GtmStyleScope.CHANNEL}
            guides={of(GtmStyleScope.CHANNEL)}
            targets={channels.map((c) => ({ ref: c.id, label: c.name }))}
            addable={channels.filter((c) => c.status !== GtmChannelStatus.ARCHIVED).map((c) => c.id)}
            unknownLabel="A channel"
            addLabel="Channel"
            personName={personName}
          />
          <GuideGroup
            title="By type of writing"
            description="For one kind of piece, wherever it goes out."
            empty="None yet. To change how your blog posts sound, add a guide for Long post."
            scope={GtmStyleScope.FORMAT}
            guides={of(GtmStyleScope.FORMAT)}
            targets={formats}
            addable={formats.map((f) => f.ref)}
            unknownLabel="Another type of writing"
            addLabel="Type of writing"
            personName={personName}
          />
          <GuideGroup
            title="By messaging angle"
            description="For drafts written under one angle. These win over every other guide."
            empty=""
            hideWhenEmpty
            scope={GtmStyleScope.ANGLE}
            guides={byAngle}
            targets={(anglesQ.data?.angles ?? []).map((a) => ({ ref: a.id, label: a.name }))}
            addable={[]}
            unknownLabel="An angle"
            addLabel="Angle"
            personName={personName}
          />
        </>
      )}
    </section>
  );
}

/**
 * One scope's guides: the ones written, and a way to add one for a target
 * that has none. A guide being edited stays listed whatever a re-read says
 * (someone else cleared it), so what was typed is never dropped.
 */
function GuideGroup({
  title,
  description,
  empty,
  hideWhenEmpty = false,
  scope,
  guides,
  targets,
  addable,
  unknownLabel,
  addLabel,
  personName,
}: {
  title: string;
  description: string;
  empty: React.ReactNode;
  hideWhenEmpty?: boolean;
  scope: GtmStyleScope;
  guides: GtmStyleGuide[];
  targets: GuideTarget[];
  /** The refs a guide can be added for. */
  addable: string[];
  /** The name of a guide whose target cannot be read. */
  unknownLabel: string;
  addLabel: string;
  personName: (id: string) => string;
}) {
  const id = useId();
  const [open, setOpen] = useState<string[]>([]);
  const [choice, setChoice] = useState("");
  const guideOf = (ref: string) => guides.find((g) => g.scopeRef === ref);
  const known = new Map(targets.map((t) => [t.ref, t]));
  const listed = (ref: string) => open.includes(ref) || isWritten(guideOf(ref));
  // In the targets' order; one whose target is gone comes last.
  const refs = [...new Set([...targets.map((t) => t.ref), ...guides.map((g) => g.scopeRef), ...open])].filter(listed);
  const free = targets.filter((t) => addable.includes(t.ref) && !listed(t.ref));
  const chosen = free.some((t) => t.ref === choice) ? choice : "";

  // Keep the group mounted so a re-read cannot discard an open editor.
  if (hideWhenEmpty && refs.length === 0) return null;

  return (
    <Card role="group" aria-labelledby={id} data-testid={`gtm-voice-${GtmStyleScope[scope].toLowerCase()}`}>
      <h3 id={id} className="text-ui font-semibold text-ink">
        {title}
      </h3>
      <p className="mt-0.5 text-ui text-ink-muted">{description}</p>
      {refs.length > 0 ? (
        <div className="mt-4 divide-y divide-border/60">
          {refs.map((ref) => (
            <div key={ref} className="py-4 first:pt-0 last:pb-0">
              <GuideEntry
                scope={scope}
                target={known.get(ref) ?? { ref, label: unknownLabel }}
                guide={guideOf(ref)}
                personName={personName}
                editing={open.includes(ref)}
                onEdit={() => setOpen((cur) => [...cur, ref])}
                onClose={() => setOpen((cur) => cur.filter((r) => r !== ref))}
              />
            </div>
          ))}
        </div>
      ) : (
        <p className="mt-4 text-ui text-ink-muted">{empty}</p>
      )}
      {free.length > 0 && (
        <div className="mt-4 flex flex-wrap items-center gap-2 border-t border-border/60 pt-4">
          <select
            className="h-8 w-full min-w-0 rounded-md border border-border-strong bg-surface px-2.5 text-ui text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:w-80"
            value={chosen}
            onChange={(e) => setChoice(e.target.value)}
            aria-label={addLabel}
          >
            <option value="">Choose a {addLabel.toLowerCase()}</option>
            {free.map((t) => (
              <option key={t.ref} value={t.ref}>
                {t.hint ? `${t.label} (${t.hint})` : t.label}
              </option>
            ))}
          </select>
          <Button
            variant="secondary"
            size="sm"
            disabled={!chosen}
            aria-label={`Add guide: ${title}`}
            onClick={() => {
              setOpen((cur) => [...cur, chosen]);
              setChoice("");
            }}
          >
            Add guide
          </Button>
        </div>
      )}
    </Card>
  );
}

/** One guide, read or edited. None yet is revision 0: the first save creates it. */
function GuideEntry({
  scope,
  target,
  guide,
  personName,
  editing,
  onEdit,
  onClose,
}: {
  scope: GtmStyleScope;
  target: GuideTarget;
  guide: GtmStyleGuide | undefined;
  personName: (id: string) => string;
  editing: boolean;
  onEdit: () => void;
  onClose: () => void;
}) {
  const orgId = useGtmOrgId();
  const onError = useGtmEditError();
  const client = useQueryClient();
  const update = useUpdateStyleGuide({
    onSuccess: ({ guide: saved }) => {
      // Listed at once: a new guide would otherwise leave the page until the re-read brings it.
      if (saved)
        client.setQueryData<GetStyleGuidesResponse>(
          gtmServiceQueries.getStyleGuides({ orgId }).queryKey,
          (cur) => cur && create(GetStyleGuidesResponseSchema, { guides: [...cur.guides.filter((g) => g.scope !== scope || g.scopeRef !== target.ref), saved] }),
        );
      onClose();
    },
    onError,
  });
  // The revision being cleared: the one the person was looking at when they asked.
  const [clearing, setClearing] = useState<number | null>(null);
  const written = isWritten(guide);
  const save = (guideMd: string, expectedRevision: number) => update.mutate({ orgId, scope, scopeRef: target.ref, expectedRevision, guideMd });
  const org = scope === GtmStyleScope.ORG;
  const Heading = org ? "h3" : "h4";

  return (
    <div data-testid="gtm-style-guide">
      <div className="flex flex-wrap items-start justify-between gap-x-3 gap-y-2">
        <div className="min-w-0">
          <Heading className="text-ui font-semibold text-ink">
            {target.label}
            {target.hint && <span className="font-normal text-ink-muted"> · {target.hint}</span>}
          </Heading>
          {written && guide?.updatedBy && (
            <p className="mt-0.5 text-meta text-ink-muted">
              Last edited by {personName(guide.updatedBy)}, {formatDay(guide.updatedAt)}
            </p>
          )}
        </div>
        {!editing && written && (
          <div className="flex items-center gap-1">
            <Button variant="ghost" size="sm" onClick={() => setClearing(guide?.revision ?? 0)} aria-haspopup="dialog" aria-label={`Clear: ${target.label}`}>
              Clear
            </Button>
            <Button variant="ghost" size="sm" leftIcon={<Pencil />} onClick={onEdit} aria-label={`Edit: ${target.label}`}>
              Edit
            </Button>
          </div>
        )}
      </div>
      <div className="mt-3">
        {editing ? (
          <GuideEditor
            label={target.label}
            placeholder={org ? VOICE_PLACEHOLDER : undefined}
            guide={guide}
            saving={update.isPending}
            onSave={(text) => save(text, guide?.revision ?? 0)}
            onCancel={onClose}
          />
        ) : written ? (
          <LongText text={guide!.guideMd} label={target.label} />
        ) : (
          <div className="space-y-3">
            <p className="max-w-prose text-ui text-ink-muted">
              Not written yet. Say how your company sounds: the tone, words to use or avoid, and a line or two you like.
            </p>
            <Button variant="primary" size="sm" onClick={onEdit}>
              Write your voice
            </Button>
          </div>
        )}
      </div>
      <ConfirmationDialog
        open={clearing !== null}
        variant="warning"
        title={`Clear the guide for ${org ? "your voice" : target.label}?`}
        description="Agents stop following it from the next draft. The text is not kept, so copy it first if you may want it back."
        confirmLabel="Clear guide"
        onCancel={() => setClearing(null)}
        onConfirm={() => {
          save("", clearing ?? 0);
          setClearing(null);
        }}
      />
    </div>
  );
}

/**
 * The text being written. It is the person's until they save or cancel: when
 * the guide moves under it, it says so with what the guide reads now, and the
 * next save replaces that.
 */
function GuideEditor({
  label,
  placeholder,
  guide,
  saving,
  onSave,
  onCancel,
}: {
  label: string;
  placeholder?: string;
  guide: GtmStyleGuide | undefined;
  saving: boolean;
  onSave: (text: string) => void;
  onCancel: () => void;
}) {
  const [text, setText] = useState(guide?.guideMd ?? "");
  const [from] = useState(guide?.revision ?? 0);
  const now = guide?.guideMd ?? "";
  const length = lengthOf(text);
  const over = length > GUIDE_MAX;
  // Nothing to save: the same text, or an empty guide where there is none.
  const unchanged = text === now || (!text.trim() && !now.trim());
  return (
    <div className="space-y-2">
      {from !== (guide?.revision ?? 0) && !saving && (
        <div className="rounded-md bg-warning-surface px-3 py-2 text-meta text-warning-ink" role="status" data-testid="gtm-guide-moved">
          <p>Someone else changed this guide while you were editing. Your text is kept: saving replaces theirs, and Cancel keeps theirs. It now reads:</p>
          <p className="mt-1 max-h-40 overflow-y-auto whitespace-pre-wrap break-words">{now.trim() || "(empty)"}</p>
        </div>
      )}
      <Textarea value={text} onChange={(e) => setText(e.target.value)} rows={10} resize="vertical" aria-label={label} placeholder={placeholder} invalid={over} autoFocus />
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className={`text-meta tabular-nums ${over ? "text-danger-ink" : "text-ink-muted"}`}>
          {length.toLocaleString()} of {GUIDE_MAX.toLocaleString()} characters
        </p>
        <div className="flex gap-2">
          <Button variant="secondary" size="sm" onClick={onCancel} disabled={saving}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" loading={saving} disabled={over || unchanged} onClick={() => onSave(text)}>
            Save
          </Button>
        </div>
      </div>
    </div>
  );
}
