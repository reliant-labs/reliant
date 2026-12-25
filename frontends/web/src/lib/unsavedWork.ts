// Copyright (c) 2026 Reliant Labs

/**
 * Whether this window holds work a navigation would lose or bury. Asked when
 * something outside the page (a clicked notification) wants to move it, never
 * when the person navigates themselves.
 *
 * It errs towards yes, whose cost is a second window. Three things count:
 *   - a page that says so (holdUnsavedWork), for edits no field shows;
 *   - an open dialog;
 *   - a field the person typed in that still holds something. A sent message
 *     leaves its composer empty, so it no longer counts.
 */

const holds = new Set<object>();
const edited = new Set<WeakRef<Element>>();
let listening = false;

/** Say this window has unsaved work, until the returned function is called. */
export function holdUnsavedWork(): () => void {
  const hold = {};
  holds.add(hold);
  return () => void holds.delete(hold);
}

/** Start noticing which fields are typed in. */
export function watchEditedFields(): void {
  if (listening || typeof document === "undefined") return;
  listening = true;
  document.addEventListener(
    "input",
    (event) => {
      const field = event.composedPath()[0];
      if (!(field instanceof Element)) return;
      for (const ref of edited) {
        const known = ref.deref();
        if (known === field) return;
        if (!known?.isConnected) edited.delete(ref);
      }
      edited.add(new WeakRef(field));
    },
    { capture: true, passive: true },
  );
}

function holdsText(field: Element): boolean {
  if (!field.isConnected) return false;
  // Monaco takes keys in a hidden field that stays empty; its text is elsewhere.
  if (field.closest(".monaco-editor")) return true;
  if (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) {
    // A search or filter box holds nothing to lose.
    if (field.type === "search" || field.closest('[role="search"]')) return false;
    return field.value.trim() !== "";
  }
  if (field instanceof HTMLSelectElement) return true;
  return (field.textContent ?? "").trim() !== "";
}

export function hasUnsavedWork(): boolean {
  if (holds.size > 0) return true;
  if (document.querySelector('[role="dialog"], [role="alertdialog"], dialog[open]')) return true;
  return [...edited].some((ref) => {
    const field = ref.deref();
    return field !== undefined && holdsText(field);
  });
}
