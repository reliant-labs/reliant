// Copyright (c) 2026 Reliant Labs

import { Component, type ReactNode } from "react";

import { logger } from "@/lib/logger";

/**
 * The response is shown once and never stored, so a result the view cannot
 * draw must still be readable: it falls back to the text the app answered.
 */
export class ResultBoundary extends Component<{ text: string; children: ReactNode }, { failed: boolean }> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(error: Error) {
    logger.error("The admin action result could not be laid out:", error);
  }

  render() {
    if (!this.state.failed) return this.props.children;
    return <ResultText text={this.props.text} />;
  }
}

/** The response as the app answered it. */
export function ResultText({ text }: { text: string }) {
  return (
    <div className="space-y-2" data-testid="admin-run-result-text">
      <p className="text-meta text-ink-muted">This response couldn&apos;t be laid out, so it is shown as the app sent it.</p>
      <pre className="max-h-[32rem] overflow-auto whitespace-pre-wrap break-all rounded-lg border border-border bg-surface-sunken p-3 font-mono text-code text-ink">{text}</pre>
    </div>
  );
}
