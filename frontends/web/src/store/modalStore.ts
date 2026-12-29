/**
 * Modal Store
 *
 * Forge "Phase 1" single source of truth for modal visibility.
 *
 * Replaces a handful of per-modal `show*` flags scattered across other stores
 * (onboardingChecklistStore, apiKeySetupStore, …) so that exactly ONE modal can
 * ever be active, and all mounts live in a single `ModalLayer` component that
 * sits as a sibling of every ModernApp branch return.
 */

import { create } from "zustand";

export type ModalId =
  | "api-key-setup"
  | "upgrade-required"
  | "app-out-of-date";

export interface AppOutOfDateData {
  // The `<service>/<method>` the server did not serve (api/versionSkew.ts).
  // Not shown to the user; kept for the support conversation. Absent when the
  // prompt came from the server's minimum rather than a failed call.
  procedure?: string;
  // The server requires a newer build (an `upgrade_required` refusal, or this
  // build below the served minimum). The prompt cannot be dismissed, and no
  // other modal replaces it: every call this build makes is refused.
  forced?: boolean;
  // The oldest version the server serves, when it named one.
  minVersion?: string;
  // Where to get the latest version, when the server named one.
  upgradeUrl?: string;
}

/** A forced out-of-date prompt is up: nothing may close or replace it. */
function isForcedUpgrade(state: Pick<ModalState, "activeModal" | "data">): boolean {
  return state.activeModal === "app-out-of-date" && !!(state.data as AppOutOfDateData | undefined)?.forced;
}

export interface UpgradeRequiredData {
  // Machine-readable reason (lib/errorReasons.ts ENTITLEMENT_REASONS). The
  // modal uses it to pick its copy and its CTA, which always routes to
  // billing; unrecognized values fall back to a generic "quota exceeded"
  // message.
  reason: string;
  // Human-readable message from the backend (Connect error message). Shown
  // verbatim under the title as the explanation.
  message: string;
  // Re-issue the request that was refused (api/upgradeInterceptor). After a
  // payment the modal offers it behind one explicit button; after an account
  // link it runs on its own. Absent when the caller retries by itself (chat)
  // and for account_required, whose request the person sends again.
  retry?: () => Promise<unknown>;
  // The button that runs `retry`, e.g. "Start my machine". Default "Try again".
  retryLabel?: string;
}

/** Which provider the API-key setup dialog opens on; omitted: its own default. */
export interface ApiKeySetupData {
  provider?: "claude" | "codex" | "antigravity" | "copilot" | "anthropic" | "openai" | "gemini" | "vertexai" | "openrouter";
}

export interface ModalData {
  "api-key-setup": ApiKeySetupData | undefined;
  "upgrade-required": UpgradeRequiredData;
  "app-out-of-date": AppOutOfDateData;
}

interface ModalState {
  activeModal: ModalId | null;
  data: ModalData[keyof ModalData] | undefined;
  openModal<K extends ModalId>(id: K, data?: ModalData[K]): void;
  closeModal(): void;
}

export const useModalStore = create<ModalState>((set, get) => ({
  activeModal: null,
  data: undefined,
  openModal: (id, data) => {
    if (isForcedUpgrade(get())) return;
    set({ activeModal: id, data });
  },
  closeModal: () => {
    if (isForcedUpgrade(get())) return;
    set({ activeModal: null, data: undefined });
  },
}));
