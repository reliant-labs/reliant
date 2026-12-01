// Copyright (c) 2026 Reliant Labs

/**
 * The public demo's own state, for this tab: whether the visitor has left the
 * welcome for the app, whether the "Try Reliant" card is folded, and which
 * account dialog the layer has open (a refused write's, from outside React).
 * The first two outlive a reload in sessionStorage; nothing is sent anywhere.
 */

import { create } from "zustand";

import type { AccountEntry } from "@/lib/demoLayer";

const WELCOMED_KEY = "reliant.demo.welcomed";
const CARD_FOLDED_KEY = "reliant.demo.cardFolded";

function readFlag(key: string): boolean {
  try {
    return window.sessionStorage.getItem(key) === "1";
  } catch {
    return false;
  }
}

function writeFlag(key: string, on: boolean): void {
  try {
    if (on) window.sessionStorage.setItem(key, "1");
    else window.sessionStorage.removeItem(key);
  } catch {
    // Storage blocked: the flag lasts for this page load.
  }
}

interface DemoLayerState {
  /** The visitor chose "Explore on your own": the home is the app's own. */
  welcomed: boolean;
  /** The card is a single "Try Reliant" pill. */
  cardFolded: boolean;
  /** The account dialog the layer itself has open, or null. */
  dialog: AccountEntry | null;
  setWelcomed: (welcomed: boolean) => void;
  setCardFolded: (folded: boolean) => void;
  openDialog: (entry: AccountEntry) => void;
  closeDialog: () => void;
}

export const useDemoLayerState = create<DemoLayerState>((set) => ({
  welcomed: readFlag(WELCOMED_KEY),
  cardFolded: readFlag(CARD_FOLDED_KEY),
  dialog: null,
  setWelcomed: (welcomed) => {
    writeFlag(WELCOMED_KEY, welcomed);
    set({ welcomed });
  },
  setCardFolded: (cardFolded) => {
    writeFlag(CARD_FOLDED_KEY, cardFolded);
    set({ cardFolded });
  },
  openDialog: (dialog) => set({ dialog }),
  closeDialog: () => set({ dialog: null }),
}));

/**
 * The writes a visitor makes on purpose, which the demo answers with its
 * sign-up dialog: starting or sending to a chat, running a workflow, a
 * deploy. Every other write the read-only fixture transport refuses stays
 * quiet, above all the ones the app makes by itself as pages open
 * (ProjectService/TouchProject when a project is opened), which a dialog would
 * turn into an interruption out of nowhere. The account dialogs (Add project,
 * New workspace, Create organization) are replaced before any write.
 */
export const INTENT_WRITES: ReadonlySet<string> = new Set([
  "reliant.v1.ChatService/StartChat",
  "reliant.v1.ChatService/SendMessage",
  "reliant.v1.ChatService/SendAgentMessage",
  "reliant.v1.ChatService/RunNow",
  "reliant.v1.RunService/StartRun",
  "reliant.v1.ScenarioService/RunScenario",
  "reliant.v1.ForgeService/StartDeploy",
  "reliant.v1.ForgeService/StartDeployPlan",
]);

/**
 * A write the read-only fixture transport refused (install.ts onRefused). The
 * dialog opens for an intended write (INTENT_WRITES) that follows the
 * visitor's own gesture (the browser's transient user activation); one
 * already open stays as it is.
 */
export function onWriteRefused(rpc: string, activation: { isActive: boolean } | undefined = typeof navigator !== "undefined" ? navigator.userActivation : undefined): void {
  if (!INTENT_WRITES.has(rpc) || !activation?.isActive) return;
  const state = useDemoLayerState.getState();
  if (state.dialog === null) state.openDialog("write");
}
