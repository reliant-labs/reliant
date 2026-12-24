/**
 * Adding Reliant to a phone's home screen: whether it is there already, and
 * the browser's own install dialog where it has one.
 *
 * Chromium announces that dialog once, with `beforeinstallprompt`, soon after
 * the page loads and long before anyone opens the nav. So main.tsx imports
 * this module for its listener, and the event is held here until it is used.
 * Safari has no such event: there the person adds it from the Share menu.
 */

import { useSyncExternalStore } from "react";
import { useMediaQuery } from "../hooks/useMediaQuery";

/** Chromium's event; not in TypeScript's DOM types. */
interface BeforeInstallPromptEvent extends Event {
  prompt(): Promise<unknown>;
}

let promptEvent: BeforeInstallPromptEvent | null = null;
let installed = false;
const listeners = new Set<() => void>();
const changed = () => listeners.forEach((listener) => listener());
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};

if (typeof window !== "undefined") {
  window.addEventListener("beforeinstallprompt", (event) => {
    // Holds the dialog for the nav's row instead of Chrome's own banner.
    event.preventDefault();
    promptEvent = event as BeforeInstallPromptEvent;
    // Chrome only offers an app that is not installed (it may have been removed since).
    installed = false;
    changed();
  });
  window.addEventListener("appinstalled", () => {
    promptEvent = null;
    installed = true;
    changed();
  });
}

/** Whether Reliant is on the home screen, as far as this page can tell: it runs from there, or was just added. */
export function useOnHomeScreen(): boolean {
  const standalone = useMediaQuery("(display-mode: standalone)");
  const justInstalled = useSyncExternalStore(subscribe, () => installed, () => false);
  return standalone || justInstalled || (navigator as Navigator & { standalone?: boolean }).standalone === true;
}

/**
 * Opens the browser's install dialog. False when there is none to open: the
 * browser has no such dialog, or this page's one use of it is spent.
 */
export async function openInstallPrompt(): Promise<boolean> {
  const event = promptEvent;
  if (!event) return false;
  promptEvent = null;
  try {
    await event.prompt();
    return true;
  } catch {
    return false;
  }
}
