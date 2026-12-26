/**
 * The "what is this?" card at the top of a section, the first time someone
 * opens it (SectionIntroRegistry.ts holds the words).
 *
 * Inline, never a popover: it covers nothing and takes no focus. Whether it
 * shows is decided when the page mounts, so it can leave under the reader's
 * hand ("Got it") but never arrives late and pushes the page down.
 */

import { useEffect, useId, useState } from "react";
import { useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import { trackEvent } from "@/lib/analytics";
import { isFixtureMode } from "@/lib/fixturesConfig";
import { LearnLink } from "@/lib/learnLinks";
import { isPhoneViewport } from "@/lib/phoneShape";
import { isSectionIntroWanted, useSectionIntroStore } from "@/store/sectionIntroStore";

import { SECTION_INTROS, type SectionIntroEntry, type SectionIntroId } from "./SectionIntroRegistry";

/** Never on a phone, nor on fixture data (the public demo, previews). */
function isDue(section: SectionIntroId): boolean {
  return !isFixtureMode() && !isPhoneViewport() && isSectionIntroWanted(section);
}

/** The section's intro, or nothing. `section` undefined is a page without one. */
export function SectionIntro({ section }: { section: SectionIntroId | undefined }) {
  const revision = useSectionIntroStore((s) => s.revision);
  // Keyed: a frame that stays mounted across sections decides again for each,
  // and so does the page on screen when the tips are asked for again (Help).
  return section ? <AtMount key={`${section}:${revision}`} section={section} /> : null;
}

function AtMount({ section }: { section: SectionIntroId }) {
  const [due] = useState(() => isDue(section));
  return due ? <IntroCard section={section} /> : null;
}

function IntroCard({ section }: { section: SectionIntroId }) {
  const titleId = useId();
  const dismiss = useSectionIntroStore((s) => s.dismiss);
  const hideAll = useSectionIntroStore((s) => s.hideAll);

  // A tour talks over the page itself. A page it opened stays quiet after it ends, too.
  const tourOpen = (useSearch({ strict: false }) as { tour?: unknown }).tour !== undefined;
  const [mountedInTour] = useState(tourOpen);
  const visible = !tourOpen && !mountedInTour && isDue(section);

  useEffect(() => {
    if (visible) trackEvent("section_intro_shown", { section });
  }, [visible, section]);

  if (!visible) return null;
  const { title, body, learn, action }: SectionIntroEntry = SECTION_INTROS[section];

  return (
    <aside
      aria-labelledby={titleId}
      className="mb-4 rounded-xl border border-border bg-card px-4 py-3"
      data-testid="section-intro"
      data-section={section}
    >
      <p id={titleId} className="text-ui font-medium text-foreground">
        {title}
      </p>
      <p className="mt-0.5 max-w-3xl text-ui text-muted-foreground">{body}</p>
      <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-2">
        <Button
          variant="outline"
          size="sm"
          onClick={() => {
            trackEvent("section_intro_dismissed", { section });
            dismiss(section);
          }}
        >
          Got it
        </Button>
        {action && (
          <Link href={action.href()} className="text-meta text-primary-ink hover:underline">
            {action.label}
          </Link>
        )}
        <LearnLink section={learn} />
        <Button
          variant="ghost"
          size="sm"
          className="ml-auto"
          onClick={() => {
            trackEvent("section_intros_hidden", { section });
            hideAll();
          }}
        >
          Hide all tips
        </Button>
      </div>
    </aside>
  );
}
