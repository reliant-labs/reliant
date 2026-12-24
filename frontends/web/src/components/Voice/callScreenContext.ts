// Copyright (c) 2026 Reliant Labs

/**
 * Whether the page around a composer is the call screen (CallScreen.tsx),
 * which shows the call and its buttons itself: the composer's own call bar and
 * Call again button step aside. Its own module: they and the screen would
 * otherwise import each other.
 */

import { createContext, useContext } from "react";

export const CallScreenContext = createContext(false);

export const useOnCallScreen = (): boolean => useContext(CallScreenContext);
