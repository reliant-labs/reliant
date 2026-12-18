// Copyright (c) 2026 Reliant Labs

/**
 * What a run came to: its status, and for a run that succeeded in this call,
 * the app's response. The response is never stored, so this panel is the
 * only place it is seen; leaving the page drops it.
 *
 * Redaction. The app clears its `debug_redact` and
 * `(forge.v1.admin_field).redact` fields and the control plane clears them
 * again from the manifest's `x-forge-redact` paths, so they arrive empty or
 * absent. The panel reads the same paths from the response schema and shows
 * each as "Redacted", so a person never mistakes a withheld value for a
 * missing one.
 */

import { Fragment, useMemo } from "react";
import { Clock, EyeOff } from "lucide-react";

import Card from "@/components/forge-ui/card";
import type { AdminActionView, AdminInvokeResult } from "@/services/controlPlane/adminActions/adminActionsApi";

import { RunStatus } from "./AdminActionBits";
import { fieldKey, isRedactedPath, redactedPaths } from "./adminActionForm";
import { approvalProgress } from "./adminActionsModel";

export function AdminRunResult({ action, result, env }: { action: AdminActionView; result: AdminInvokeResult; env: string }) {
  const run = result.run;
  const redacted = useMemo(() => redactedPaths(action.responseSchema), [action.responseSchema]);
  const response = useMemo(() => parseResponse(result.responseJson), [result.responseJson]);
  return (
    <Card padding="none" data-testid="admin-run-result" aria-live="polite">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-border-subtle px-4 py-3">
        {run ? <RunStatus status={run.status} /> : <span className="text-ui text-ink">Sent</span>}
        {run?.dryRun && <span className="rounded-md border border-border px-1.5 py-0.5 text-meta text-ink-muted">Dry run</span>}
        {run && <span className="font-mono text-meta text-ink-muted" data-testid="admin-run-result-id">Run {run.id}</span>}
      </div>
      <div className="space-y-3 px-4 py-3 text-ui">
        {run?.status === "pending_approval" && (
          <p className="flex items-start gap-2 text-ink" data-testid="admin-run-result-pending">
            <Clock className="mt-0.5 h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
            <span>
              Waiting for approval{run.approval ? ` (${approvalProgress(run.approval)})` : ""}. It runs on {env} once approved; follow it in Runs.
            </span>
          </p>
        )}
        {run && (run.status === "failed" || run.status === "unreported") && (
          <p className="text-ink" data-testid="admin-run-result-error">
            {run.connectCode && <span className="font-mono text-danger-ink">{run.connectCode}: </span>}
            {run.errorMessage || "The app answered with an error."}
          </p>
        )}
        {run?.status === "succeeded" &&
          (response === undefined ? (
            <p className="text-ink-muted">The app answered with no fields.</p>
          ) : (
            <ResponseTree value={response} path={[]} redacted={redacted} />
          ))}
        {run?.status === "succeeded" && result.responseJson && (
          <p className="text-meta text-ink-muted">The response is shown once and never stored.</p>
        )}
      </div>
    </Card>
  );
}

function parseResponse(text: string): unknown {
  if (!text) return undefined;
  try {
    const value: unknown = JSON.parse(text);
    return value && typeof value === "object" && Object.keys(value).length === 0 ? undefined : value;
  } catch {
    return text;
  }
}

/** The redacted fields directly under `path`, by their schema names. */
function redactedChildren(redacted: readonly string[], path: readonly string[]): string[] {
  const prefix = path.map(fieldKey).join(".");
  return redacted
    .map((p) => p.split("."))
    .filter((parts) => parts.length === path.length + 1 && parts.slice(0, -1).map(fieldKey).join(".") === prefix)
    .map((parts) => parts[parts.length - 1]);
}

function Redacted() {
  return (
    <span className="inline-flex items-center gap-1 text-ink-muted" data-testid="admin-run-result-redacted">
      <EyeOff className="h-3.5 w-3.5" aria-hidden="true" />
      Redacted
    </span>
  );
}

function ResponseTree({ value, path, redacted }: { value: unknown; path: string[]; redacted: readonly string[] }) {
  if (Array.isArray(value)) {
    if (value.length === 0) return <span className="text-ink-muted">none</span>;
    return (
      <ol className="space-y-2">
        {value.map((item, index) => (
          <li key={index} className="border-l border-border-subtle pl-3">
            <ResponseTree value={item} path={path} redacted={redacted} />
          </li>
        ))}
      </ol>
    );
  }
  if (value && typeof value === "object") {
    const entries = Object.entries(value as Record<string, unknown>);
    const shown = new Set(entries.map(([key]) => fieldKey(key)));
    // A redacted field arrives cleared, often absent: list it anyway.
    const missing = redactedChildren(redacted, path).filter((name) => !shown.has(fieldKey(name)));
    return (
      <dl className="grid grid-cols-[minmax(8rem,max-content)_1fr] gap-x-4 gap-y-1.5" data-testid={path.length === 0 ? "admin-run-result-response" : undefined}>
        {entries.map(([key, child]) => (
          <Fragment key={key}>
            <dt className="font-mono text-code text-ink-muted">{key}</dt>
            <dd className="min-w-0 break-words text-ink" data-field={[...path, key].join(".")}>
              {isRedactedPath(redacted, [...path, key]) ? <Redacted /> : <ResponseTree value={child} path={[...path, key]} redacted={redacted} />}
            </dd>
          </Fragment>
        ))}
        {missing.map((name) => (
          <Fragment key={`redacted-${name}`}>
            <dt className="font-mono text-code text-ink-muted">{name}</dt>
            <dd data-field={[...path, name].join(".")}>
              <Redacted />
            </dd>
          </Fragment>
        ))}
      </dl>
    );
  }
  if (value === null || value === undefined || value === "") return <span className="text-ink-muted">empty</span>;
  return <span className="font-mono text-code">{String(value)}</span>;
}
