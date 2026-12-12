// Copyright (c) 2026 Reliant Labs

/**
 * A DECK item's preview in the item drawer: GtmService RenderDeck turns the
 * markdown (saved, or the text being edited) into one self-contained HTML
 * slide deck, shown in a sandboxed frame. The frame may run the deck's own
 * script (arrow keys, notes on N, print on P) but is never same-origin with
 * the app, and the page's own CSP allows no other script, connection or
 * frame. "Present" puts the frame full screen; the deck's print button (or
 * P) prints one slide per page, which is how a deck becomes a PDF (there is
 * no server PDF yet).
 *
 * Sharing a deck by link is the share-link page's job (GTM share links,
 * #4426): it should render through the same RenderDeck renderer with
 * speaker notes left out (omit_notes).
 */

import { Maximize2 } from "lucide-react";
import { useRef } from "react";

import Button from "@/components/forge-ui/button";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useRenderDeck } from "@/hooks/gtm-service-hooks_gen";

/** What the deck's frame may do: run its own script, open links in a new tab, and print. Never allow-same-origin. */
export const DECK_SANDBOX = "allow-scripts allow-modals allow-popups allow-popups-to-escape-sandbox";

export function DeckPreview({ orgId, title, bodyMd }: { orgId: string; title: string; bodyMd: string }) {
  const frame = useRef<HTMLIFrameElement>(null);
  const empty = bodyMd.trim() === "";
  const render = useRenderDeck({ orgId, title, bodyMd }, { enabled: !!orgId && !empty, staleTime: 0 });
  const slides = render.data?.slideCount ?? 0;

  return (
    <section aria-labelledby="gtm-deck-preview" data-testid="gtm-deck-preview">
      <div className="mb-2 flex items-center justify-between gap-2">
        <h3 id="gtm-deck-preview" className="text-sm font-medium text-ink">
          Deck preview {slides > 0 && <span className="font-normal text-ink-muted">· {slides} slides</span>}
        </h3>
        {render.data && (
          <Button variant="ghost" size="xs" leftIcon={<Maximize2 />} onClick={() => void frame.current?.requestFullscreen?.()}>
            Present
          </Button>
        )}
      </div>
      {empty ? (
        <p className="text-ink-muted">Nothing to show yet: write slides separated by a line that is exactly ---.</p>
      ) : render.isPending ? (
        <SkeletonLoader variant="card" />
      ) : render.isError ? (
        <p className="text-ink-muted" data-testid="gtm-deck-preview-error">
          {render.error.rawMessage || "The deck could not be rendered."}
        </p>
      ) : (
        <>
          <iframe
            ref={frame}
            title={`Deck preview: ${title}`}
            srcDoc={render.data.html}
            sandbox={DECK_SANDBOX}
            allowFullScreen
            referrerPolicy="no-referrer"
            className="aspect-video w-full rounded-md border border-border bg-background"
          />
          <p className="mt-1.5 text-xs text-ink-muted">Click the deck, then use the arrow keys. N shows the speaker notes; P prints it, one slide per page (save as PDF from the print dialog).</p>
        </>
      )}
    </section>
  );
}
