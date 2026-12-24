// Copyright (c) 2026 Reliant Labs

/**
 * What each app has, one line per app, each linking to that app's own page:
 * the body of a blended page with nothing to blend (Data with no managed
 * database, Storage with no bucket, Domains with none), under its empty
 * state. The page is still worth its click: it says where each app's things
 * are, and goes there.
 *
 * Across several apps the lines are rows of one section, each led by its
 * AppTag; with one app shown (blendTagged false) the one line stands alone,
 * since a one-row table would only repeat the header's app.
 */

import type { ReactNode } from "react";
import { ArrowRight } from "lucide-react";

import ConsoleSection from "../parts/ConsoleSection";
import type { SeveralApp } from "../severalProjects";
import { AppTag } from "./AppTag";
import { OneAppLink } from "./oneApp";

export interface AppLine {
  app: SeveralApp;
  /** What the app has here, in a few words: "1 key-value store in prod". */
  facts: ReactNode;
}

const LINK =
  "no-color inline-flex shrink-0 items-center gap-1 rounded-md text-ui font-medium text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

export function BlendAppLines({
  title,
  lines,
  href,
  linkLabel,
  testId,
}: {
  /** The section's heading: "In each app". */
  title: string;
  lines: readonly AppLine[];
  /** The app's own page. */
  href: (app: SeveralApp) => string;
  /** The link's words, the page's name: "Data page". */
  linkLabel: string;
  testId: string;
}) {
  if (lines.length === 0) return null;
  const link = (app: SeveralApp) => (
    <OneAppLink
      href={href(app)}
      className={LINK}
      aria-label={`Open ${app.name}'s ${linkLabel}`}
      data-testid={`${testId}-link-${app.app}`}
    >
      {linkLabel}
      <ArrowRight className="h-3.5 w-3.5" aria-hidden="true" />
    </OneAppLink>
  );
  if (lines.length === 1) {
    const { app, facts } = lines[0];
    return (
      <p
        className="flex flex-wrap items-center gap-x-3 gap-y-1 text-ui text-ink-muted"
        data-testid={testId}
      >
        <span data-testid={`${testId}-${app.app}`}>{facts}</span>
        {link(app)}
      </p>
    );
  }
  return (
    <ConsoleSection title={title} flush testId={testId}>
      <ul>
        {lines.map(({ app, facts }) => (
          <li
            key={app.key}
            className="flex h-[var(--table-row-h)] min-w-0 items-center gap-4 border-t border-border-subtle px-4"
            data-testid={`${testId}-${app.app}`}
          >
            {/* A fixed slot, so every app's words start at one edge whatever its name. */}
            <span className="flex w-40 shrink-0">
              <AppTag app={app} className="max-w-full" />
            </span>
            <span className="min-w-0 flex-1 truncate text-ui text-ink-muted">
              {facts}
            </span>
            {link(app)}
          </li>
        ))}
      </ul>
    </ConsoleSection>
  );
}
