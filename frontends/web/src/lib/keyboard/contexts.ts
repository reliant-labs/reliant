/**
 * Focus contexts.
 *
 * A context names "where the user is" — which pane or surface has focus. Every
 * shortcut declares the context it belongs to, and at dispatch time only
 * shortcuts whose context is active can fire.
 *
 * Contexts are ordered innermost-first. Resolution walks that order and the
 * first shortcut whose chord matches wins, so an inner context (the Monaco
 * editor) can shadow a binding from an outer one (global) without either side
 * knowing about the other. This replaces the hand-written "is Monaco focused?"
 * branches that used to live in the dispatcher.
 *
 * ── What still belongs OUTSIDE this system ──────────────────────────────────
 *
 * Not every keydown listener is a shortcut, and forcing them all through the
 * registry would make things worse. A direct listener is correct when:
 *
 *   1. It is the semantics of a control, not a command — Enter to send,
 *      Shift+Enter for a newline, xterm's key handling, a dropdown's arrow
 *      navigation. These belong to the component that owns the control.
 *   2. Its trigger condition is weaker than any focus context — e.g. FileTree's
 *      PageUp/PageDown, which must work while the tree is visible but unfocused.
 *
 * The dispatcher runs on every authenticated desktop route (the keyboard host
 * in components/Shortcuts), not only in the workspace — so a direct listener
 * on the workflow builder or a settings page is held to the same rule as one
 * in ModernApp. A key whose handler is not registered on the current route is
 * left alone, which is what keeps the builder's own Escape and undo working.
 *
 * The rule that keeps this honest: a direct listener must not claim a chord
 * that config/shortcuts.yaml binds. `bindings.test.ts` enforces the inverse —
 * no shortcut may claim a chord these listeners own — so the two sets stay
 * disjoint and neither can silently swallow the other.
 */

import { hasOpenEscapeLayer } from "../../hooks/useEscapeLayer";

export const CONTEXTS = [
  // Innermost: transient surfaces that fully capture input while open.
  "modal",
  "slash-menu",
  // A voice call in the composer on screen, which Escape may end.
  "voice-call",
  // A composer is recording what someone says.
  "dictation",
  // Editing surfaces.
  "monaco",
  "terminal",
  "chat-input",
  // Structural panes.
  "file-tree",
  "workflow-canvas",
  "right-sidebar",
  // What is on screen rather than where focus is: a workspace conversation.
  "chat-view",
  // Outermost: always active, lowest precedence.
  "global",
] as const;

export type ShortcutContext = (typeof CONTEXTS)[number];

/** Precedence index — lower means more specific, and wins. */
const CONTEXT_RANK = new Map<string, number>(
  CONTEXTS.map((context, index) => [context, index]),
);

export function contextRank(context: string): number {
  return CONTEXT_RANK.get(context) ?? CONTEXTS.length;
}

/** Sort contexts innermost-first. */
export function sortByPrecedence(contexts: readonly string[]): string[] {
  return [...contexts].sort((a, b) => contextRank(a) - contextRank(b));
}

/**
 * Contexts that represent a text-entry surface.
 *
 * A shortcut without modifiers would otherwise swallow ordinary typing, so
 * bare-key bindings are suppressed while one of these is active unless the
 * shortcut opts in via `allowInInput`.
 */
export const TEXT_ENTRY_CONTEXTS: ReadonlySet<string> = new Set([
  "chat-input",
  "terminal",
  "monaco",
]);

export function isTextEntryContext(context: string): boolean {
  return TEXT_ENTRY_CONTEXTS.has(context);
}

/**
 * Detect the contexts currently active from the DOM.
 *
 * This is deliberately DOM-derived rather than React state: focus moves through
 * portals, xterm's hidden textarea, and Monaco's internal inputs, none of which
 * reliably round-trip through a store. `global` is always included as the
 * fallback.
 */
export function detectActiveContexts(
  target: Element | null = typeof document !== "undefined"
    ? document.activeElement
    : null,
): ShortcutContext[] {
  const active: ShortcutContext[] = [];

  if (typeof document !== "undefined") {
    // Modal state is a document-level fact, not a focus fact: a modal can be
    // open while focus is still settling into it.
    // `data-modal-open` is reliant's own overlays' marker; `aria-modal` is
    // every real dialog's, forge-ui/modal included.
    if (document.querySelector('[data-modal-open="true"], [aria-modal="true"]')) {
      active.push("modal");
    }
    if (document.querySelector('[data-slash-menu-open="true"]')) {
      active.push("slash-menu");
    }
    if (escapeHangsUp(target)) active.push("voice-call");
    if (document.querySelector('[data-dictating="true"]')) active.push("dictation");
    if (chatOnScreen()) active.push("chat-view");
  }

  if (target) {
    if (target.closest(".monaco-editor")) active.push("monaco");
    if (target.closest(".xterm")) active.push("terminal");
    if (target.closest('[data-context="chat-input"]')) active.push("chat-input");
    if (target.closest(".file-tree-container")) active.push("file-tree");
    if (target.closest('[data-context="workflow-canvas"]')) {
      active.push("workflow-canvas");
    }
    if (target.closest('[data-context="right-sidebar"]')) {
      active.push("right-sidebar");
    }
  }

  active.push("global");
  return sortByPrecedence(active) as ShortcutContext[];
}

/**
 * Whether Escape may end the voice call: its composer is on screen with
 * nothing typed, nothing is open that Escape would close, and the person is
 * not in another field (a terminal, an editor, a search box).
 */
function escapeHangsUp(target: Element | null): boolean {
  const bar = document.querySelector('[data-on-call="true"]');
  if (!bar || hasOpenEscapeLayer()) return false;
  const composer = bar.closest("[data-composer]");
  if (composer?.querySelector("textarea")?.value) return false;
  return !isEditableTarget(target) || !!composer?.contains(target);
}

/**
 * True while the workspace shows a conversation — what Cmd+F searches.
 *
 * A document-level fact like `modal`: the conversation is what the user is
 * looking at whether focus is in the composer, the transcript or a sidebar.
 * The marker sits on the workspace's open chat only (ChatInterface, not the
 * empty new-chat view), and a hidden one (display: none) does not count.
 */
export function chatOnScreen(): boolean {
  if (typeof document === "undefined") return false;
  const view = document.querySelector('[data-context="chat-view"]');
  if (!view) return false;
  // Not in jsdom, which renders nothing; presence is the best it can say.
  return typeof view.checkVisibility === "function" ? view.checkVisibility() : true;
}

/**
 * True when focus is in a raw text-entry element.
 *
 * Used by the dispatcher to keep bare keys and selection chords with a field
 * no context models — a search box inside a settings panel is still typing.
 */
export function isEditableTarget(target: Element | null): boolean {
  if (!target) return false;
  const el = target as HTMLElement;
  return (
    el.tagName === "INPUT" ||
    el.tagName === "TEXTAREA" ||
    el.isContentEditable ||
    el.closest('input, textarea, [contenteditable="true"]') !== null
  );
}
