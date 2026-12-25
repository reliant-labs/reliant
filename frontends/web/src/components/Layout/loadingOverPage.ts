// Copyright (c) 2026 Reliant Labs

/**
 * Whether the loading screen (LoadingSpinner) fills the window. The page under
 * it may still be there: what a person must reach all the same, such as Hang
 * up during a call (Voice/AwayCallBar.tsx), then has to be drawn over it.
 */

import { useLayoutEffect } from "react";
import { create } from "zustand";

const useCount = create<{ count: number }>(() => ({ count: 0 }));

export const useLoadingOverPage = (): boolean => useCount((s) => s.count > 0);

/** Called by the loading screen itself. */
export function useCoversPage(): void {
  useLayoutEffect(() => {
    useCount.setState((s) => ({ count: s.count + 1 }));
    return () => useCount.setState((s) => ({ count: s.count - 1 }));
  }, []);
}
