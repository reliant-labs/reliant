// Copyright (c) 2026 Reliant Labs

/**
 * What an admin reviews before a workflow may use a connection: the exact
 * definition a grant would bind to (PreviewWorkflowDigest), with every step
 * that names the connection, and the hosts each step's URLs name, picked out.
 * The grant dialog and an access request's Approve both show it, so an admin
 * only ever approves what they saw.
 *
 * A host a step names that is not in the connection's allowed hosts is marked:
 * the credential is never sent there, so that step fails at run time.
 */

import { useMemo } from "react";

import { connectionErrorMessage } from "@/hooks/connection-queries";
import { shortDigest, type ConnectionReference, type DigestPreview } from "@/hooks/connection-access-queries";
import { cn } from "@/lib/utils";

const KIND_LABELS: Record<string, string> = {
  "http/request@1": "HTTP request",
  http_request: "HTTP request",
  call_llm: "LLM call",
  workflow: "Sub-workflow",
};

function kindLabel(kind: string): string {
  return KIND_LABELS[kind] ?? (kind || "Step");
}

/** The lines (1-based) of each referenced step: its first line and the indented block under it. */
export function highlightedLines(yaml: string, references: readonly ConnectionReference[]): Map<number, ConnectionReference> {
  const lines = yaml.split("\n");
  const indent = (line: string) => line.length - line.trimStart().length;
  const out = new Map<number, ConnectionReference>();
  for (const ref of references) {
    if (ref.line <= 0 || ref.line > lines.length) continue;
    const start = ref.line - 1;
    const base = indent(lines[start]);
    let end = start;
    for (let i = start + 1; i < lines.length; i++) {
      if (lines[i].trim() === "") continue;
      if (indent(lines[i]) <= base) break;
      end = i;
    }
    for (let i = start; i <= end; i++) if (!out.has(i + 1)) out.set(i + 1, ref);
  }
  return out;
}

export function WorkflowDigestReview({
  preview,
  isLoading,
  error,
  connectionName,
  allowedHosts,
}: {
  preview: DigestPreview | undefined;
  isLoading: boolean;
  error: unknown;
  connectionName: string;
  allowedHosts: readonly string[];
}) {
  const marked = useMemo(() => (preview ? highlightedLines(preview.yaml, preview.references) : new Map<number, ConnectionReference>()), [preview]);
  const starts = useMemo(() => new Map((preview?.references ?? []).filter((r) => r.line > 0).map((r) => [r.line, r])), [preview]);

  if (isLoading) {
    return (
      <p className="text-ui text-muted-foreground" aria-busy="true">
        Reading the workflow&apos;s current definition…
      </p>
    );
  }
  if (error) {
    return (
      <p role="alert" className="text-ui text-destructive-ink">
        Could not read the workflow: {connectionErrorMessage(error)}
      </p>
    );
  }
  if (!preview) return null;

  const allowed = new Set(allowedHosts);
  const lines = preview.yaml.split("\n");
  return (
    <div className="space-y-4" data-testid="digest-review">
      <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-ui">
        <dt className="text-muted-foreground">Workflow</dt>
        <dd className="min-w-0 truncate font-medium text-foreground">{preview.displayName || "Unnamed workflow"}</dd>
        <dt className="text-muted-foreground">Version</dt>
        <dd className="min-w-0">
          {preview.digest ? (
            <code className="font-mono text-code text-foreground" title={preview.digest} data-testid="digest-version">
              {shortDigest(preview.digest)}
            </code>
          ) : (
            <span className="text-muted-foreground">None</span>
          )}
        </dd>
      </dl>

      {preview.unavailableReason && (
        <p role="alert" className="rounded-md border border-border px-3 py-2 text-ui text-foreground" data-testid="digest-unavailable">
          {preview.unavailableReason === "dynamic_ref"
            ? "This workflow runs sub-workflows chosen at run time, so nobody can review what it would send. It cannot be granted a connection."
            : `This workflow cannot be granted a connection (${preview.unavailableReason}).`}
        </p>
      )}

      <section aria-labelledby="digest-review-steps" className="space-y-2">
        <h3 id="digest-review-steps" className="text-ui font-medium text-foreground">
          Steps that use {connectionName}
        </h3>
        {preview.references.length === 0 ? (
          <p className="text-ui text-muted-foreground">
            No step names {connectionName}. A grant still lets any step of this version use it.
          </p>
        ) : (
          <ul className="space-y-1.5" aria-label={`Steps that use ${connectionName}`}>
            {preview.references.map((ref) => (
              <li key={`${ref.workflowRef}/${ref.nodeId}`} className="flex flex-wrap items-center gap-x-2 gap-y-1 text-ui" data-testid={`digest-ref-${ref.nodeId}`}>
                <code className="font-mono text-code text-foreground">{ref.nodeId}</code>
                <span className="text-muted-foreground">{kindLabel(ref.nodeKind)}</span>
                {ref.workflowRef && ref.line === 0 && <span className="text-meta text-muted-foreground">in {ref.workflowRef}</span>}
                {ref.line > 0 && <span className="text-meta text-muted-foreground">line {ref.line}</span>}
                <span className="flex flex-wrap gap-1">
                  {ref.urlHosts.length === 0 ? (
                    <span className="text-meta text-muted-foreground">URL built at run time</span>
                  ) : (
                    ref.urlHosts.map((host) => (
                      <HostChip key={host} host={host} allowed={allowed.size === 0 || allowed.has(host)} />
                    ))
                  )}
                </span>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section aria-labelledby="digest-review-yaml" className="space-y-2">
        <h3 id="digest-review-yaml" className="text-ui font-medium text-foreground">
          Definition
        </h3>
        <div className="max-h-96 overflow-auto rounded-md border border-border bg-background" tabIndex={0} aria-label="Workflow definition">
          <pre className="min-w-max py-2 font-mono text-code" data-testid="digest-yaml">
            {lines.map((line, i) => {
              const ref = marked.get(i + 1);
              const start = starts.get(i + 1);
              return (
                <div
                  key={i}
                  className={cn("flex gap-3 pr-4", ref && "bg-primary/10")}
                  data-highlighted={ref ? "true" : undefined}
                >
                  <span className={cn("w-10 shrink-0 select-none pr-1 text-right tabular-nums", ref ? "text-primary-ink" : "text-muted-foreground")} aria-hidden="true">
                    {i + 1}
                  </span>
                  <span className="whitespace-pre text-foreground">{line || " "}</span>
                  {start && (
                    <span className="ml-2 select-none text-meta text-primary-ink">
                      uses {connectionName}
                      {start.urlHosts.length > 0 ? ` → ${start.urlHosts.join(", ")}` : ""}
                    </span>
                  )}
                </div>
              );
            })}
          </pre>
        </div>
      </section>
    </div>
  );
}

function HostChip({ host, allowed }: { host: string; allowed: boolean }) {
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-mono text-meta",
        allowed ? "border-border text-foreground" : "border-warning-border text-warning-ink",
      )}
      title={allowed ? undefined : "Not one of this connection's allowed hosts: the credential is never sent there"}
    >
      {host}
      {!allowed && <span className="font-sans">· not allowed</span>}
    </span>
  );
}
