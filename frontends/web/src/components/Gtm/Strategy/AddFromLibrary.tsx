// Copyright (c) 2026 Reliant Labs

/**
 * Adding a strategy library entry as one of the org's strategies, wherever
 * the library shows: the library page, the strip on an empty Strategies page.
 *
 *   - "Add as strategy" opens a short dialog: the entry's tailor questions,
 *     each answered optionally (at most 2000 characters, the service's
 *     limit), and an optional first DRAFT campaign. It is UseLibraryStrategy:
 *     a PROPOSED strategy from a person, citing the entry (library_key).
 *   - An entry the org already has a strategy from (any status) is not added
 *     twice: its button reads "Added" and opens that strategy instead.
 *   - Adding is a person's click, never automatic.
 */

import { create } from "@bufbuild/protobuf";
import { BookOpen, Check, Plus } from "lucide-react";
import { useMemo, useState } from "react";

import Button from "@/components/forge-ui/button";
import Input from "@/components/forge-ui/input";
import Link from "@/components/forge-ui/link";
import Modal from "@/components/forge-ui/modal";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import Textarea from "@/components/forge-ui/textarea";
import ToggleSwitch from "@/components/forge-ui/toggle_switch";
import { GtmTailorAnswerSchema, type GtmStrategyLibraryEntry } from "@/gen/reliant/v1/gtm_pb";
import { useListStrategies, useListStrategyLibrary, useUseLibraryStrategy } from "@/hooks/gtm-service-hooks_gen";
import { gtmLibraryPath } from "@/lib/paths";

import { useGtmOrgId } from "../shared/GtmShell";
import { CARD, CategoryLabel, categoryLabel, Fields } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

/** The longest tailor answer the service takes (GtmTailorAnswer.answer). */
export const TAILOR_ANSWER_MAX = 2000;

/** How many entries the empty Strategies page offers. */
export const FIRST_RUN_SIZE = 12;

/** The org's strategies by the library entry each came from: an entry here is already added. */
export function useAddedFromLibrary(): Map<string, string> {
  const orgId = useGtmOrgId();
  const q = useListStrategies({ orgId, pageSize: 200 }, { enabled: !!orgId });
  return useMemo(() => {
    const added = new Map<string, string>();
    for (const s of q.data?.strategies ?? []) if (s.libraryKey && !added.has(s.libraryKey)) added.set(s.libraryKey, s.id);
    return added;
  }, [q.data]);
}

/** "Add as strategy", or "Added" (opening the strategy) when the org already has one from this entry. */
export function AddAsStrategyButton({
  entry,
  addedId,
  onAdd,
  onOpen,
  size = "sm",
}: {
  entry: GtmStrategyLibraryEntry;
  addedId: string | undefined;
  onAdd: () => void;
  onOpen: (strategyId: string) => void;
  size?: "xs" | "sm";
}) {
  if (addedId) {
    return (
      <Button variant="ghost" size={size} leftIcon={<Check />} onClick={() => onOpen(addedId)} aria-label={`Added: ${entry.name}. Open the strategy`}>
        Added
      </Button>
    );
  }
  return (
    <Button variant="outline" size={size} leftIcon={<Plus />} onClick={onAdd} aria-haspopup="dialog" aria-label={`Add as strategy: ${entry.name}`}>
      Add as strategy
    </Button>
  );
}

/** "Add as strategy": the entry's tailor questions, an optional first campaign, then UseLibraryStrategy. */
export function AddFromLibraryDialog({ entry, onClose, onAdded }: { entry: GtmStrategyLibraryEntry; onClose: () => void; onAdded: (strategyId: string) => void }) {
  const orgId = useGtmOrgId();
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [withCampaign, setWithCampaign] = useState(false);
  const [campaignName, setCampaignName] = useState(entry.name);
  const onError = useGtmWriteError();
  const use = useUseLibraryStrategy({
    onSuccess: (r) => {
      onClose();
      if (r.strategy) onAdded(r.strategy.id);
    },
    onError,
  });
  const add = () =>
    use.mutate({
      orgId,
      libraryKey: entry.key,
      // Only the answered questions: an unanswered one is asked again on the strategy's page.
      tailorAnswers: entry.tailorQuestions
        .map((question) => ({ question, answer: (answers[question] ?? "").trim() }))
        .filter((a) => a.answer !== "")
        .map((a) => create(GtmTailorAnswerSchema, a)),
      createFirstCampaign: withCampaign,
      ...(withCampaign ? { campaignName: campaignName.trim() } : {}),
    });

  return (
    <Modal
      open
      onClose={onClose}
      size="lg"
      sheetOnMobile
      title="Add as strategy"
      description={entry.name}
      footer={
        <div className="flex w-full justify-end gap-2">
          <Button variant="secondary" size="sm" onClick={onClose} disabled={use.isPending}>
            Cancel
          </Button>
          <Button variant="primary" size="sm" loading={use.isPending} disabled={withCampaign && !campaignName.trim()} onClick={add}>
            Add as strategy
          </Button>
        </div>
      }
    >
      <div className="space-y-5 text-sm" data-testid="gtm-add-from-library">
        <Fields fields={[{ label: "Category", value: categoryLabel(entry.category) }, ...(entry.kpis.length ? [{ label: "Measure", value: entry.kpis.join(", ") }] : [])]} />
        {entry.tailorQuestions.length > 0 && (
          <fieldset className="space-y-3">
            <legend className="font-medium text-ink">Tailor it to your business</legend>
            <p className="text-xs text-ink-muted">Optional. Answer what you can now; the rest stays on the strategy's page.</p>
            {entry.tailorQuestions.map((q, i) => (
              <div key={q} className="space-y-1">
                <label htmlFor={`gtm-add-tailor-${i}`} className="block text-ink">
                  {q}
                </label>
                <Textarea
                  id={`gtm-add-tailor-${i}`}
                  value={answers[q] ?? ""}
                  onChange={(e) => setAnswers((cur) => ({ ...cur, [q]: e.target.value }))}
                  rows={2}
                  resize="vertical"
                  maxLength={TAILOR_ANSWER_MAX}
                />
              </div>
            ))}
          </fieldset>
        )}
        <div className="rounded-lg border border-border p-3">
          <ToggleSwitch checked={withCampaign} onChange={setWithCampaign} label="Also create a first campaign" />
          {withCampaign && (
            <div className="mt-3 space-y-2">
              <label htmlFor="gtm-first-campaign" className="block font-medium text-ink">
                Campaign name
              </label>
              <Input id="gtm-first-campaign" value={campaignName} onChange={(e) => setCampaignName(e.target.value)} />
              <p className="text-xs text-ink-muted">It is planned on your active channels that fit this entry.</p>
            </div>
          )}
        </div>
        <p className="text-xs text-ink-muted">It starts as a proposal, from you. Nothing is published or sent.</p>
      </div>
    </Modal>
  );
}

/**
 * The empty Strategies page's spread of the library: up to 12 entries that
 * fit the business, across categories (ListStrategyLibrary diverse +
 * fits_my_business), each with "Add as strategy".
 */
export function LibraryStrip({ onAdded }: { onAdded: (strategyId: string) => void }) {
  const orgId = useGtmOrgId();
  const q = useListStrategyLibrary({ orgId, diverse: true, fitsMyBusiness: true, pageSize: FIRST_RUN_SIZE }, { enabled: !!orgId });
  const added = useAddedFromLibrary();
  const [adding, setAdding] = useState<GtmStrategyLibraryEntry | null>(null);
  const entries = q.data?.entries ?? [];

  return (
    <section aria-labelledby="gtm-library-strip" className="space-y-3" data-testid="gtm-library-strip">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="gtm-library-strip" className="text-base font-semibold text-ink">
          Start from a proven play
        </h2>
        <Link href={gtmLibraryPath()} className="inline-flex items-center gap-1.5 rounded-sm text-sm font-medium text-ink underline underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <BookOpen className="size-3.5" aria-hidden="true" />
          Browse the strategy library
        </Link>
      </div>
      {q.isPending ? (
        <SkeletonLoader variant="card" count={3} />
      ) : q.isError ? (
        <div className="flex flex-wrap items-center gap-2 text-sm text-ink-muted" role="alert">
          The library could not be read.
          <Button variant="ghost" size="xs" onClick={() => void q.refetch()}>
            Try again
          </Button>
        </div>
      ) : entries.length === 0 ? (
        <p className="text-sm text-ink-muted">Nothing in the library fits yet. Browse it all, or ask the agent.</p>
      ) : (
        <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {entries.map((e) => (
            <li key={e.key}>
              <article
                className={CARD}
                aria-label={e.name}
                data-testid="gtm-library-strip-card"
              >
                <CategoryLabel category={e.category} />
                <h3 className="mt-2 text-sm font-semibold text-ink">{e.name}</h3>
                {e.summaryMd && <p className="mt-1 line-clamp-2 text-sm text-ink-muted">{e.summaryMd.trim().split(/\r?\n/)[0]}</p>}
                <div className="mt-auto flex justify-end pt-3">
                  <AddAsStrategyButton entry={e} addedId={added.get(e.key)} onAdd={() => setAdding(e)} onOpen={onAdded} size="xs" />
                </div>
              </article>
            </li>
          ))}
        </ul>
      )}
      {adding && <AddFromLibraryDialog entry={adding} onClose={() => setAdding(null)} onAdded={onAdded} />}
    </section>
  );
}
