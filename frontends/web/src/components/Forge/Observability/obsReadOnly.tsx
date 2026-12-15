// Copyright (c) 2025 Reliant Labs

/**
 * Whether the console in view may change anything. The demo console
 * (Forge/Demo) provides `{ readOnly: true, reason }`; everywhere else the
 * default holds and the server's answer decides.
 *
 * Controls that write read it and render disabled with the reason as their
 * title, so a visitor sees "Read-only demo" on hover instead of clicking and
 * meeting an error. The transport underneath refuses writes regardless
 * (the shop fixture pack's read-only guard, fixtures/shop SHOP_SERVE).
 */

import { createContext, useContext, type ReactNode } from "react";

export interface ObsReadOnly {
  readOnly: boolean;
  /** Why, for a disabled control's title. */
  reason?: string;
  /**
   * Set where the shell's own controls that need a real account have nothing
   * to act on: switching or creating an org, choosing several projects, adding
   * a project or an app. They stay on screen, disabled, with this as their
   * title. Only the public demo's root sets it (Forge/Demo/demoPath.ts
   * DEMO_UNAVAILABLE); a read-only sample scope does not, so the signed-in
   * app's chrome is unchanged around it.
   */
  unavailableReason?: string;
}

const ObsReadOnlyContext = createContext<ObsReadOnly>({ readOnly: false });

export function ObsReadOnlyProvider({ value, children }: { value: ObsReadOnly; children: ReactNode }) {
  return <ObsReadOnlyContext.Provider value={value}>{children}</ObsReadOnlyContext.Provider>;
}

export function useObsReadOnly(): ObsReadOnly {
  return useContext(ObsReadOnlyContext);
}
