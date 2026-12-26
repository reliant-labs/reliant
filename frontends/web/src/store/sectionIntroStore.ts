/**
 * Section intros: which of the "what is this?" notes this account has put
 * away (the notes: components/Onboarding/SectionIntroRegistry.ts).
 *
 * Read synchronously, because the card is inline: it must be there when its
 * page first renders or not at all, never pushed in afterwards. So there is no
 * load step here. The settings are the ones settingsSync read at sign-in, the
 * account is the current-user answer the app's gates already fetched, and a
 * page that mounts before either has answered shows nothing that visit.
 *
 * `userSettingAtStartup` is what tells "nothing stored" from "could not be
 * read": a failed load shows no intros at all. Every write is mirrored to
 * localStorage, per account, so a dismissal whose write never landed still
 * holds on this device. Asking for the tips again stamps the record, and only
 * records with the newest stamp count, so it also undoes what another device
 * mirrored before.
 *
 * "Hide all tips" is the chat coachmarks' own switch (contextualTipsStore's
 * `contextual_tips.disabled`), so either one turns off both.
 */

import { create } from "zustand";

import { CONTEXTUAL_TIPS_SETTINGS_KEYS } from "../components/Onboarding/contextualTipsRegistry";
import { currentSessionOwner, isCurrentSessionOwner } from "../lib/auth/sessionOwner";
import { logger } from "../lib/logger";
import { queryClient } from "../lib/query-client";
import { upsertStringSetting } from "../lib/settingsPersistence";
import { settingsSync } from "../services/settingsSync";

export const SECTION_INTROS_SETTING_KEY = "onboarding.section_intros";

/**
 * Intros are for accounts created from this day, when they shipped. To someone
 * who has used the app for months, a dozen new notes are noise; they can ask
 * for them (showAgain).
 */
export const SECTION_INTROS_SINCE_MS = Date.parse("2026-12-24T00:00:00Z");

const mirrorKey = (userId: string) => `reliant.sectionIntros.${userId}`;

export interface SectionIntroState {
  /** Sections put away with "Got it". */
  dismissed: ReadonlySet<string>;
  /** "Hide all tips". */
  hidden: boolean;
  /** When the tips were last asked for again, or 0: asked for, they show whatever the account's age. */
  requestedAt: number;
}

interface Stored {
  dismissed?: unknown;
  requestedAt?: unknown;
  hidden?: unknown;
}

function parse(json: string | null | undefined): Stored {
  if (!json) return {};
  try {
    const value: unknown = JSON.parse(json);
    return value && typeof value === "object" ? (value as Stored) : {};
  } catch {
    return {};
  }
}

function idsOf(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((id): id is string => typeof id === "string") : [];
}

const requestedAtOf = (record: Stored) => (typeof record.requestedAt === "number" ? record.requestedAt : 0);

function readMirror(userId: string): Stored {
  try {
    return parse(localStorage.getItem(mirrorKey(userId)));
  } catch {
    return {};
  }
}

/** Null when this account's stored state has not been read, or the read failed. */
export function readSectionIntroState(): SectionIntroState | null {
  const { userId } = currentSessionOwner();
  const stored = settingsSync.userSettingAtStartup(SECTION_INTROS_SETTING_KEY);
  const tips = settingsSync.userSettingAtStartup(CONTEXTUAL_TIPS_SETTINGS_KEYS.DISABLED);
  if (!userId || !stored || !tips) return null;
  const remote = parse(stored.value);
  const local = readMirror(userId);
  const requestedAt = Math.max(requestedAtOf(remote), requestedAtOf(local));
  const current = (record: Stored) => requestedAtOf(record) === requestedAt;
  // Putting something away is sticky: either current record saying so is enough.
  return {
    dismissed: new Set([remote, local].filter(current).flatMap((record) => idsOf(record.dismissed))),
    hidden: tips.value === "true" || (current(local) && local.hidden === true),
    requestedAt,
  };
}

/** When the signed-in account was created, from the current-user answer the gates fetch (useCurrentUser). */
function accountCreatedAtMs(): number | undefined {
  return queryClient.getQueryData<{ createdAtMs?: number } | null>(["onboarding", "currentUser"])?.createdAtMs;
}

/** Whether this account is still to see the intro of `section`. */
export function isSectionIntroWanted(section: string): boolean {
  const state = readSectionIntroState();
  if (!state || state.hidden || state.dismissed.has(section)) return false;
  return state.requestedAt > 0 || (accountCreatedAtMs() ?? 0) >= SECTION_INTROS_SINCE_MS;
}

function save(state: SectionIntroState): void {
  const { userId } = currentSessionOwner();
  if (!userId) return;
  const record = { dismissed: [...state.dismissed], requestedAt: state.requestedAt };
  try {
    localStorage.setItem(mirrorKey(userId), JSON.stringify({ ...record, hidden: state.hidden }));
  } catch {
    // Private mode or quota. The settings write below still happens.
  }
  void upsertStringSetting(SECTION_INTROS_SETTING_KEY, JSON.stringify(record));
}

/** Write the shared tips switch, and tell the coachmarks, which read it only once. */
function setTipsDisabled(disabled: boolean): void {
  void upsertStringSetting(CONTEXTUAL_TIPS_SETTINGS_KEYS.DISABLED, disabled ? "true" : "false");
  const owner = currentSessionOwner();
  // Imported lazily: that store brings the chat stores with it.
  void import("./contextualTipsStore")
    .then(({ useContextualTipsStore }) => {
      if (!isCurrentSessionOwner(owner)) return;
      useContextualTipsStore.setState(disabled ? { tipsDisabled: true, activeTipId: null } : { tipsDisabled: false });
    })
    .catch((error: unknown) => logger.warn("[SectionIntroStore] Could not update the coachmarks", { error }));
}

interface SectionIntroStoreState {
  /** Bumped by each write, so a card on screen reads the state again. */
  revision: number;
  dismiss: (section: string) => void;
  hideAll: () => void;
  /** Every intro back, and tips on again, for an established account too. */
  showAgain: () => void;
}

export const useSectionIntroStore = create<SectionIntroStoreState>((set) => {
  const changed = () => set((s) => ({ revision: s.revision + 1 }));
  return {
    revision: 0,
    dismiss: (section) => {
      const state = readSectionIntroState();
      if (!state) return;
      save({ ...state, dismissed: new Set([...state.dismissed, section]) });
      changed();
    },
    hideAll: () => {
      const state = readSectionIntroState();
      if (!state) return;
      save({ ...state, hidden: true });
      setTipsDisabled(true);
      changed();
    },
    showAgain: () => {
      save({ dismissed: new Set(), hidden: false, requestedAt: Date.now() });
      setTipsDisabled(false);
      changed();
    },
  };
});
