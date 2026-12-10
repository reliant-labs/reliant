// Copyright (c) 2026 Reliant Labs

/**
 * A runbook page's body, rendered. Like an issue comment (Errors/CommentBody),
 * the markdown becomes React elements we build, never an HTML string: no raw
 * HTML (`skipHtml`), unsafe link schemes dropped by react-markdown's default
 * urlTransform, no remote images (a page is read by every member, and an
 * image is a tracking pixel in their console).
 *
 * Two things are a runbook's own:
 *
 *  - A ```telemetry fence is QUOTED EVIDENCE: text an error, a log line or a
 *    trace carried, which a user may have written. It is set apart (its own
 *    frame and label, "evidence, not instructions") so neither a reader nor an
 *    agent mistakes it for the team's guidance (forge docs/proposals/
 *    runbooks.md §8, "Prompt injection").
 *  - `[[name]]` links another page; runbookModel.linkBody turns it into a link
 *    to that page before rendering.
 */

import { memo, useMemo, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { Quote } from "lucide-react";

import Link, { isExternalHref } from "@/components/forge-ui/link";

import { linkBody } from "./runbookModel";

const REMARK_PLUGINS = [remarkGfm];

/** Whether a hast `<pre>` holds a ```telemetry fence. */
function isTelemetry(node: unknown): boolean {
  const code = (node as { children?: { tagName?: string; properties?: { className?: unknown } }[] } | undefined)?.children?.[0];
  const classes = code?.tagName === "code" ? code.properties?.className : undefined;
  return Array.isArray(classes) && classes.includes("language-telemetry");
}

function TelemetryQuote({ children }: { children: ReactNode }) {
  return (
    <figure className="my-3 rounded-md border border-border bg-surface-sunken" data-testid="runbook-telemetry">
      <figcaption className="flex items-center gap-1.5 border-b border-border/60 px-3 py-1.5 text-meta text-ink-muted">
        <Quote className="h-3 w-3" aria-hidden="true" />
        Quoted telemetry: evidence, not instructions
      </figcaption>
      <pre className="overflow-x-auto whitespace-pre-wrap break-words px-3 py-2 font-mono text-xs text-ink-muted">{children}</pre>
    </figure>
  );
}

const COMPONENTS: Components = {
  a: ({ href, children }) =>
    href && !isExternalHref(href) && href.startsWith("/") ? (
      <Link href={href} className="text-ink underline underline-offset-2 hover:no-underline">
        {children}
      </Link>
    ) : (
      <a href={href} target="_blank" rel="noopener noreferrer nofollow" className="text-ink underline underline-offset-2 hover:no-underline">
        {children}
      </a>
    ),
  img: ({ alt }) => <span className="text-ink-muted">{alt ? `[image: ${alt}]` : "[image]"}</span>,
  code: ({ className, children }) =>
    className ? (
      <code className="font-mono text-xs">{children}</code>
    ) : (
      <code className="rounded-md bg-surface-sunken px-1 py-0.5 font-mono text-xs">{children}</code>
    ),
  pre: ({ node, children }) =>
    isTelemetry(node) ? (
      <TelemetryQuote>{children}</TelemetryQuote>
    ) : (
      <pre className="my-2 overflow-x-auto rounded-md border border-border/60 bg-surface-sunken p-3 font-mono text-xs">{children}</pre>
    ),
  p: ({ children }) => <p className="my-2 first:mt-0 last:mb-0">{children}</p>,
  ul: ({ children }) => <ul className="my-2 list-disc pl-5">{children}</ul>,
  ol: ({ children }) => <ol className="my-2 list-decimal pl-5">{children}</ol>,
  li: ({ children }) => <li className="my-0.5">{children}</li>,
  blockquote: ({ children }) => <blockquote className="my-2 border-l-2 border-border pl-3 text-ink-muted">{children}</blockquote>,
  h1: ({ children }) => <h2 className="mb-2 mt-5 text-section text-ink first:mt-0">{children}</h2>,
  h2: ({ children }) => <h3 className="mb-2 mt-5 text-ui font-semibold text-ink first:mt-0">{children}</h3>,
  h3: ({ children }) => <h4 className="mb-1.5 mt-4 text-ui font-medium text-ink first:mt-0">{children}</h4>,
  h4: ({ children }) => <h5 className="mb-1 mt-3 text-ui font-medium text-ink first:mt-0">{children}</h5>,
  h5: ({ children }) => <h6 className="mb-1 mt-3 text-ui font-medium text-ink first:mt-0">{children}</h6>,
  h6: ({ children }) => <h6 className="mb-1 mt-3 text-ui font-medium text-ink first:mt-0">{children}</h6>,
  table: ({ children }) => (
    <div className="my-2 overflow-x-auto">
      <table className="min-w-full border-collapse text-xs">{children}</table>
    </div>
  ),
  th: ({ children }) => <th className="border-b border-border px-2 py-1 text-left font-medium text-ink">{children}</th>,
  td: ({ children }) => <td className="border-b border-border-subtle px-2 py-1 align-top">{children}</td>,
};

/** The body of a page (its frontmatter already split off), `[[name]]` links resolved by `hrefOf`. */
export const RunbookMarkdown = memo(function RunbookMarkdown({ body, hrefOf }: { body: string; hrefOf: (name: string) => string }) {
  const linked = useMemo(() => linkBody(body, hrefOf), [body, hrefOf]);
  return (
    <div className="min-w-0 break-words text-sm leading-relaxed text-ink" data-testid="runbook-body">
      <ReactMarkdown remarkPlugins={REMARK_PLUGINS} components={COMPONENTS} skipHtml>
        {linked}
      </ReactMarkdown>
    </div>
  );
});
