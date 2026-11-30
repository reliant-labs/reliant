// Copyright (c) 2026 Reliant Labs

/**
 * A spread of the idea bank, for a person to start My ideas from: up to 12
 * entries across categories that fit the business (ListStrategyLibrary,
 * diverse + fits_my_business), each a compact card with "Add to my ideas".
 *
 * Adding is a person's click, never automatic: CreateIdea with the entry's
 * name as the title, its summary as the why, its key (library_key) and its
 * suggested workflow, and no tailor answers (the idea's page asks the entry's
 * questions). It lands Proposed, from a person, and the page opens it.
 */

import { useNavigate } from "@tanstack/react-router";
import { BookOpen, Plus } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { GtmIdeaKind, type GtmStrategyLibraryEntry } from "@/gen/reliant/v1/gtm_pb";
import { useCreateIdea, useListStrategyLibrary } from "@/hooks/gtm-service-hooks_gen";
import { gtmIdeaPath, gtmLibraryPath } from "@/lib/paths";

import { useGtmOrgId } from "../shared/GtmShell";
import { categoryLabel } from "../shared/ui";
import { useGtmWriteError } from "../shared/writes";

/** How many bank entries the strip shows. */
export const BANK_STRIP_SIZE = 12;

/** The first line of an entry's summary, for a compact card. */
export function oneLine(md: string): string {
  return md.trim().split(/\r?\n/)[0] ?? "";
}

export function IdeaBankStrip() {
  const orgId = useGtmOrgId();
  const navigate = useNavigate();
  const bankQ = useListStrategyLibrary({ orgId, diverse: true, fitsMyBusiness: true, pageSize: BANK_STRIP_SIZE }, { enabled: !!orgId });
  const onError = useGtmWriteError();
  const add = useCreateIdea({
    onSuccess: (r) => {
      if (r.idea) void navigate({ to: gtmIdeaPath(r.idea.id) } as never);
    },
    onError,
  });
  const adding = add.isPending ? add.variables?.libraryKey : undefined;
  const addEntry = (e: GtmStrategyLibraryEntry) =>
    add.mutate({ orgId, kind: GtmIdeaKind.GTM, title: e.name, bodyMd: e.summaryMd.trim(), libraryKey: e.key, suggestedWorkflowMd: e.suggestedWorkflowMd });
  const entries = bankQ.data?.entries ?? [];

  return (
    <section aria-labelledby="gtm-idea-bank-strip" className="space-y-3" data-testid="gtm-idea-bank-strip">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 id="gtm-idea-bank-strip" className="text-sm font-medium text-ink">
          From the idea bank
        </h2>
        <Link href={gtmLibraryPath()} className="inline-flex items-center gap-1 text-sm text-ink underline underline-offset-2">
          <BookOpen className="size-3.5" aria-hidden="true" />
          Browse the whole idea bank
        </Link>
      </div>
      {bankQ.isPending ? (
        <SkeletonLoader variant="card" count={2} />
      ) : bankQ.isError ? (
        <p className="text-sm text-ink-muted">
          The idea bank could not be read.{" "}
          <button type="button" className="underline underline-offset-2" onClick={() => void bankQ.refetch()}>
            Try again
          </button>
        </p>
      ) : entries.length === 0 ? (
        <p className="text-sm text-ink-muted">Nothing in the idea bank fits yet.</p>
      ) : (
        <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">
          {entries.map((e) => (
            <li key={e.key}>
              <article className="flex h-full flex-col rounded-lg border border-border bg-surface p-3" aria-label={e.name} data-testid="gtm-idea-bank-card">
                <span className="text-xs text-ink-muted">{categoryLabel(e.category)}</span>
                <h3 className="mt-0.5 text-sm font-semibold text-ink">{e.name}</h3>
                {e.summaryMd && <p className="mt-1 line-clamp-2 text-sm text-ink-muted">{oneLine(e.summaryMd)}</p>}
                <div className="mt-auto flex justify-end pt-3">
                  <Button
                    variant="outline"
                    size="xs"
                    leftIcon={<Plus />}
                    onClick={() => addEntry(e)}
                    loading={adding === e.key}
                    disabled={add.isPending}
                    aria-label={`Add to my ideas: ${e.name}`}
                  >
                    Add to my ideas
                  </Button>
                </div>
              </article>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
