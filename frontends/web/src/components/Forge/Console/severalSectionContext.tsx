// Copyright (c) 2026 Reliant Labs

/**
 * Which project's section of a page across several projects a component is
 * in (severalProjectSections.tsx), and the page header that knows it. Its own
 * module, light on imports, so a page's frame (consolePageFrame.tsx) and the
 * page components the previews mount can read it without loading the
 * sections' hooks.
 */

import { Children, createContext, Fragment, isValidElement, useContext, type ReactElement, type ReactNode } from "react";

import Link from "@/components/forge-ui/link";
import PageHeader, { type PageHeaderAction, type PageHeaderProps } from "@/components/forge-ui/page_header";
import Status from "@/components/forge-ui/status";

import type { SeveralApp } from "./severalProjects";

export const InProjectSection = createContext<SeveralApp | null>(null);

/** The project whose section this is, or null outside a section. */
export function useInProjectSection(): SeveralApp | null {
  return useContext(InProjectSection);
}

export interface ConsolePageHeaderProps extends PageHeaderProps {
  /** The status fact: how many things need attention. Drawn after the facts as an amber dot and the count in ink; nothing at 0. */
  attention?: number;
  /** Compact only: the rows under the title row, in order (a group page's app filter, then its notes). */
  below?: ReactNode;
  testId?: string;
}

/**
 * A console page's PageHeader: THE CONSOLE PAGE HEADER, one recipe for a
 * one-app page and a page across a group's apps (BlendHeader), so both title
 * alike (dev-docs/design/group-console.md):
 *
 *   row 1   the h1 (forge-ui PageHeader, compact); the facts joined by `·` in
 *           `text-ui text-ink-muted`; the status fact (`attention`); the
 *           controls and actions on the right;
 *   row 2   the subtitle sentence, or a group page's app filter (`below`);
 *   row 3   a group page's notes (`below`).
 *
 * The header owns the space under it (16px, the one-app console's), so every page's body starts at
 * the same distance below it.
 *
 * `meta` is the facts: a fragment's children are each one fact, and a fact
 * that renders nothing (a note that only shows when the data is stale) takes
 * no separator. The status is never a tinted word: the dot carries the
 * colour, the words stay ink.
 *
 * In one project's section of a page across several, the page's title and
 * sentence are above every section already, so the section keeps only its
 * facts, controls and actions (and nothing when it has none).
 */
export function ConsolePageHeader({ attention, below, testId, ...props }: ConsolePageHeaderProps) {
  const section = useInProjectSection();
  const status = attention ? <AttentionFact count={attention} /> : null;
  if (!section) {
    if (props.density !== "compact") return <PageHeader {...props} />;
    // `className` is not applied: the header owns the space under it, so every page's body starts the
    // same distance below its header whatever the page's own stack is. Its mb-4 wins over a parent's
    // space-y-* (Tailwind 4 spaces a stack with a zero-specificity margin on each child, which a
    // class beats); the rows are spaced by gap for the same reason (PageHeader sets its own mb-0).
    const { subtitle, className: _ignored, ...row } = props;
    const facts = [...factsOf(props.meta), status].filter((fact) => fact !== null && fact !== undefined && fact !== false && fact !== "");
    return (
      <div className="mb-4 flex flex-col gap-2" data-testid={testId} data-console-header="">
        <PageHeader {...row} meta={facts.length > 0 ? <HeaderFacts facts={facts} /> : undefined} className="mb-0" />
        {subtitle ? <p className="text-ui text-ink-muted">{subtitle}</p> : null}
        {below}
      </div>
    );
  }
  const { titleAccessory, meta, controls, actions = [] } = props;
  if (!titleAccessory && !meta && !status && !controls && actions.length === 0) return null;
  // No heading: the page's title is the one h1, and the section's project its h2.
  return (
    <div className="flex min-h-8 flex-wrap items-center justify-between gap-x-4 gap-y-2" data-testid="several-section-header">
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-sm text-ink-muted">
        {titleAccessory}
        {meta}
        {status}
      </div>
      {(controls || actions.length > 0) && (
        // min-w-0, not shrink-0: wraps on a phone rather than running off the edge (forge-ui page_header's compact row).
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          {controls}
          {actions.map((action, index) => (
            <SectionAction key={index} action={action} />
          ))}
        </div>
      )}
    </div>
  );
}

/** Each fact of `meta`: a fragment's children (nested fragments too), or `meta` itself; falsy ones dropped. */
export function factsOf(meta: ReactNode): ReactNode[] {
  return Children.toArray(meta).flatMap((fact) =>
    isValidElement(fact) && fact.type === Fragment ? factsOf((fact as ReactElement<{ children?: ReactNode }>).props.children) : [fact],
  );
}

/**
 * The facts line: each fact in its own span, a `·` before every one that
 * follows a shown fact. A fact whose component renders nothing leaves an
 * empty span, which is hidden and takes no separator (CSS `:empty`, so the
 * rule needs no knowledge of what each component renders).
 */
function HeaderFacts({ facts }: { facts: ReactNode[] }) {
  return (
    <span
      className="inline-flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1 text-ui text-ink-muted [&>:empty]:hidden [&>:not(:empty)~:not(:empty)]:before:mr-1.5 [&>:not(:empty)~:not(:empty)]:before:text-ink-subtle [&>:not(:empty)~:not(:empty)]:before:content-['·']"
      data-testid="console-header-facts"
    >
      {facts.map((fact, index) => (
        <span key={index} className="inline-flex items-center">
          {fact}
        </span>
      ))}
    </span>
  );
}

/** The header's status fact: an amber dot, then "N need(s) attention" in ink. */
export function AttentionFact({ count }: { count: number }) {
  return (
    <span className="inline-flex items-center gap-1.5 text-ink" data-testid="header-attention">
      <Status tone="warning" />
      {count} need{count === 1 ? "s" : ""} attention
    </span>
  );
}

const ACTION_VARIANT: Record<NonNullable<PageHeaderAction["variant"]>, string> = {
  primary: "border border-accent bg-accent text-on-accent hover:bg-accent-hover",
  secondary: "border border-border bg-surface text-ink hover:bg-ink/5",
  danger: "border border-border bg-surface text-danger-ink hover:bg-danger-surface",
};

/** A header action, drawn as PageHeader draws its own. */
function SectionAction({ action }: { action: PageHeaderAction }) {
  const cls = `inline-flex h-8 items-center gap-1.5 whitespace-nowrap rounded-md px-3 text-sm font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50 ${ACTION_VARIANT[action.variant ?? "secondary"]}`;
  if (action.href) {
    return (
      <Link href={action.href} className={cls}>
        {action.icon}
        {action.label}
      </Link>
    );
  }
  return (
    <button type="button" onClick={action.onClick} disabled={action.disabled} className={cls}>
      {action.icon}
      {action.label}
    </button>
  );
}
