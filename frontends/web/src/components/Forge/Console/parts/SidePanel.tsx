// Copyright (c) 2026 Reliant Labs

/**
 * SidePanel: a right-hand panel over the page for one selected row (a finding,
 * a result's row). The page beside it stays live, so another row can be picked
 * without closing it: it is not a modal, and has no scrim.
 *
 * Focus moves into it when it opens and when it turns to another row
 * (`subject`), and back to what opened it when it closes. Escape closes it
 * while focus is inside; a dialog opened over it takes the key first.
 */

import { useEffect, useRef, type KeyboardEvent, type ReactNode } from "react";
import { X } from "lucide-react";

export default function SidePanel({
  title,
  meta,
  onClose,
  children,
  subject,
  testId = "side-panel",
  width = "min(640px, 100vw)",
}: {
  title: ReactNode;
  meta?: ReactNode;
  onClose: () => void;
  children: ReactNode;
  /** What it shows, when it can turn to something else while open. */
  subject?: string;
  testId?: string;
  width?: string;
}) {
  const panel = useRef<HTMLElement>(null);
  const opener = useRef<Element | null>(null);
  useEffect(() => {
    if (!panel.current?.contains(document.activeElement)) opener.current = document.activeElement;
    panel.current?.focus({ preventScroll: true });
  }, [subject]);
  useEffect(
    () => () => {
      if (opener.current instanceof HTMLElement && opener.current.isConnected) opener.current.focus({ preventScroll: true });
    },
    []
  );
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key !== "Escape" || event.defaultPrevented) return;
    event.preventDefault();
    onClose();
  };
  return (
    <aside
      ref={panel}
      tabIndex={-1}
      onKeyDown={onKeyDown}
      className="fixed inset-y-0 right-0 z-40 flex flex-col border-l border-border bg-surface shadow-xl focus:outline-none"
      style={{ width }}
      role="dialog"
      aria-label={typeof title === "string" ? title : "Details"}
      data-testid={testId}
    >
      <div className="flex items-start justify-between gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0 space-y-0.5">
          <h2 className="text-section text-ink">{title}</h2>
          {meta && <div className="text-meta text-ink-muted">{meta}</div>}
        </div>
        <button type="button" onClick={onClose} className="rounded-md p-1 text-ink-muted hover:bg-ink/5 hover:text-ink" aria-label="Close">
          <X className="h-4 w-4" />
        </button>
      </div>
      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-4 py-4">{children}</div>
    </aside>
  );
}
