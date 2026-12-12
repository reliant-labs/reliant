// Copyright (c) 2026 Reliant Labs

/**
 * The selected AI step's captured messages: prompts, completions and tool I/O,
 * read from GenAIContentService (its own store, its own grant,
 * obs:content:read per environment), never from span attributes, which may
 * carry content a misconfigured SDK sent and which the lens never renders.
 *
 * Every read is audited, so nothing is read when a trace opens: the read runs
 * once a GenAI step is selected, once per trace (useGenAIContent caches it),
 * and each step shows its own span's items.
 */

import type { ReactNode } from "react";
import { ChevronRight, Lock } from "lucide-react";
import { Code, ConnectError } from "@connectrpc/connect";

import Button from "@/components/forge-ui/button";
import { useGenAIContent } from "@/hooks/observability-queries";
import { errorScopes, hasErrorReason } from "@/lib/errorReasons";
import type { GenAIContentItem } from "@/services/controlPlane/observability/genaiContentApi";
import type { ObsScope, Span } from "@/services/controlPlane/observability/types";

import { STEP_KEYS } from "./genaiTrace";

const CONTENT_SCOPE = "obs:content:read";

/** Whether `span` is a GenAI step: only those have captured messages to read. */
export function isGenAISpan(span: Span): boolean {
  return !!span.attributes[STEP_KEYS.operation];
}

/**
 * The one environment the trace belongs to: the scope's only one, else the
 * root span's `reliant.env.id`. A content read names exactly one.
 */
export function contentEnvOf(scope: ObsScope, spans: Span[]): string | null {
  if (scope.envIds.length === 1) return scope.envIds[0]!;
  const root = spans.find((span) => !span.parentSpanId) ?? spans[0];
  return root?.resource["reliant.env.id"] || null;
}

/** A refusal for want of obs:content:read (not a missing membership, not a transport failure). */
function isMissingContentScope(error: unknown): boolean {
  if (!hasErrorReason(error, "scope_missing")) return false;
  const scopes = errorScopes(error);
  return scopes.length === 0 || scopes.includes(CONTENT_SCOPE);
}

export function GenAIMessages({ scope, spans, traceId, span }: { scope: ObsScope; spans: Span[]; traceId: string; span: Span }) {
  const envId = contentEnvOf(scope, spans);
  const content = useGenAIContent(envId ? { orgId: scope.orgId, envId, traceId } : null);
  const items = (content.data?.items ?? [])
    .filter((item) => item.spanId === span.spanId)
    .sort((a, b) => a.index - b.index || a.timeMs - b.timeMs);

  let body: ReactNode;
  if (!envId) {
    body = <Note testId="genai-messages-no-env">Content can&apos;t be read here: this trace&apos;s environment is unknown. Open it from one environment.</Note>;
  } else if (content.isPending) {
    body = <Note testId="genai-messages-loading">Loading captured messages…</Note>;
  } else if (content.error) {
    if (isMissingContentScope(content.error)) {
      body = (
        <p className="flex items-start gap-2 text-xs text-ink-muted" data-testid="genai-messages-denied">
          <Lock className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>You don&apos;t have permission to read this environment&apos;s captured content ({CONTENT_SCOPE}).</span>
        </p>
      );
    } else {
      const denied = content.error instanceof ConnectError && content.error.code === Code.PermissionDenied;
      body = (
        <div className="space-y-2" data-testid="genai-messages-error">
          <p className="text-xs text-danger-ink">
            {denied ? "You can't read this environment's captured content." : "Captured messages could not be loaded."}
          </p>
          {!denied && (
            <Button variant="outline" size="xs" onClick={() => void content.refetch()} loading={content.isFetching} data-testid="genai-messages-retry">
              Try again
            </Button>
          )}
        </div>
      );
    }
  } else if (content.data?.state === "capture-off") {
    body = (
      <Note testId="genai-messages-capture-off">
        Content not captured: this environment does not capture GenAI content (genai_content is off in its declaration, or the org&apos;s kill switch is on).
      </Note>
    );
  } else if (content.data?.state === "not-captured") {
    body = <Note testId="genai-messages-not-captured">Content not captured for this trace (not sampled, or past its retention).</Note>;
  } else if (content.data?.state !== "captured") {
    // An unspecified or newer state is never read as "captured but empty".
    body = <Note testId="genai-messages-unavailable">Captured content is unavailable for this trace.</Note>;
  } else if (items.length === 0 && content.data.truncated) {
    // The read stopped at its limit: other steps' content may have filled it,
    // so an absence here is unknown, never "nothing captured".
    body = (
      <Note testId="genai-messages-incomplete">
        This step&apos;s content is not in this read: the trace captured more than one read returns, and other steps filled it.
      </Note>
    );
  } else if (items.length === 0) {
    body = <Note testId="genai-messages-empty">No content was captured for this step.</Note>;
  } else {
    body = (
      <ul className="space-y-2">
        {items.map((item) => (
          <Message key={`${item.key}-${item.index}`} item={item} />
        ))}
      </ul>
    );
  }

  return (
    <section aria-label="Messages" className="space-y-2" data-testid="genai-messages">
      <h4 className="text-xs font-semibold text-ink-muted">Messages</h4>
      {body}
      {content.data?.truncated && <Note testId="genai-messages-truncated">More content was captured than one read returns.</Note>}
      <p className="text-xs text-ink-muted">Content reads are audited.</p>
    </section>
  );
}

function Message({ item }: { item: GenAIContentItem }) {
  const label = item.role || item.kind || "content";
  return (
    <li>
      <details className="group/msg" data-testid="genai-message" data-kind={item.kind}>
        <summary className="flex min-h-9 cursor-pointer list-none items-center gap-2 rounded-lg border border-border bg-surface px-3 text-sm text-ink hover:bg-ink/[0.03] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
          <ChevronRight className="h-4 w-4 shrink-0 text-ink-muted transition-transform group-open/msg:rotate-90" aria-hidden="true" />
          <span className="font-medium">{label}</span>
          {item.kind && item.kind !== label && <span className="text-xs text-ink-muted">{item.kind.replace(/_/g, " ")}</span>}
          {item.truncated && (
            <span className="ml-auto text-xs text-ink-muted" data-testid="genai-message-truncated">
              truncated
            </span>
          )}
        </summary>
        <pre className="mt-2 max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border/60 bg-surface-sunken px-3 py-2 font-mono text-xs text-ink">
          {item.body}
        </pre>
      </details>
    </li>
  );
}

function Note({ testId, children }: { testId: string; children: ReactNode }) {
  return (
    <p className="text-xs text-ink-muted" data-testid={testId}>
      {children}
    </p>
  );
}
