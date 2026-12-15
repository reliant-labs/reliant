// Copyright (c) 2026 Reliant Labs

/**
 * The Runbooks pages' own states beyond the shared ones (ObsStates): a
 * control plane without RunbooksService, and a page that is not there. A
 * failed read otherwise is ObsError, as everywhere in Observability.
 */

import { BookOpen, SearchX } from "lucide-react";
import { Code, ConnectError } from "@connectrpc/connect";

import Button from "@/components/forge-ui/button";

import { ObsError, StateFrame } from "../ObsStates";

/** What a failed runbooks read means to the reader. */
export function runbooksErrorKind(error: unknown): "not-configured" | "not-found" | "other" {
  if (!(error instanceof ConnectError)) return "other";
  if (error.code === Code.Unimplemented) return "not-configured";
  if (error.code === Code.Unavailable && /not configured/i.test(error.rawMessage)) return "not-configured";
  if (error.code === Code.NotFound) return "not-found";
  return "other";
}

/** Unimplemented, or Unavailable "not configured": this control plane has no RunbooksService (yet). */
export function RunbooksNotConfigured() {
  return (
    <StateFrame icon={<BookOpen className="h-4 w-4" />} title="Runbooks aren't available on this control plane yet" testId="runbooks-not-configured">
      <p>
        It doesn&apos;t serve runbook pages yet. The repo&apos;s <code className="font-mono text-ink">docs/runbooks/</code> are still read by{" "}
        <code className="font-mono text-ink">forge runbook</code> and your agents; hosted pages appear here once the control plane runs the runbooks
        service.
      </p>
    </StateFrame>
  );
}

export function RunbookNotFound({ name, onBack }: { name: string; onBack: () => void }) {
  return (
    <StateFrame
      icon={<SearchX className="h-4 w-4" />}
      title={`There's no runbook page named ${name}`}
      testId="runbook-not-found"
      actions={
        <Button variant="outline" size="sm" onClick={onBack} data-testid="runbook-not-found-back">
          Back to Runbooks
        </Button>
      }
    >
      <p>It may have been archived, or it belongs to another project or organization.</p>
    </StateFrame>
  );
}

/** A failed read: one of the two states above, or the area's error. */
export function RunbooksError({ error, subject, onRetry, retrying }: { error: unknown; subject: string; onRetry?: () => void; retrying?: boolean }) {
  if (runbooksErrorKind(error) === "not-configured") return <RunbooksNotConfigured />;
  return <ObsError error={error} subject={subject} onRetry={onRetry} retrying={retrying} />;
}
