// Copyright (c) 2026 Reliant Labs

/**
 * Where the call's row (AwayCallBar) is mounted, so that a call can be hung up
 * whatever the page shows: its own error, or its loading screen.
 *
 * On the desktop the shell has a row for it under every page
 * (Layout/shell/AppShell `footer`). On a phone it is the top row of the
 * phone's shell, which is not there while the app checks who is signed in,
 * loads, or shows an error in its place: then the row lies over that screen.
 * Toasts start under either (lib/toast.tsx, by their `data-guide-clear`).
 */

import { useEffect, useLayoutEffect, useState } from "react";
import { create } from "zustand";

import { useSurface } from "../../lib/surfaceContext";
import { AwayCallBar } from "./AwayCallBar";

const usePhoneRows = create<{ count: number }>(() => ({ count: 0 }));

/** The phone shell's own row: over a screen that fills the window, under the menu. */
export function PhoneCallRow() {
  useLayoutEffect(() => {
    usePhoneRows.setState((s) => ({ count: s.count + 1 }));
    return () => usePhoneRows.setState((s) => ({ count: s.count - 1 }));
  }, []);
  return (
    <div data-guide-clear className="relative z-10 shrink-0">
      <AwayCallBar />
    </div>
  );
}

/** The row of every page, mounted at the root. */
export function RootCallRow() {
  const phone = useSurface() === "mobile";
  const missing = usePhoneRows((s) => s.count === 0);
  // Only after a commit without one: the phone's shell mounts its row in the same commit as this.
  const [alone, setAlone] = useState(false);
  useEffect(() => setAlone(missing), [missing]);
  // On its way to a desktop page, a phone still has its own.
  if (!phone) return missing ? <AwayCallBar /> : null;
  if (!missing || !alone) return null;
  return (
    <div data-guide-clear className="fixed inset-x-0 top-0 z-50 bg-background pt-[env(safe-area-inset-top)]" data-testid="voice-row-over-page">
      <AwayCallBar />
    </div>
  );
}
