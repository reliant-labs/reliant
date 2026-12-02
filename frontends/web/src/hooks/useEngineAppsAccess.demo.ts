// Copyright (c) 2026 Reliant Labs

/**
 * hooks/useEngineAppsAccess.ts in the forge demo's bundle (a demo twin,
 * vite-plugin-demo-bundle.ts): the demo has no sign-in and no Settings, so
 * Engine apps are never enabled there and nothing is asked.
 */

import type * as Real from "./useEngineAppsAccess";

const DISABLED: Real.EngineAppsAccess = {
  enabled: false,
  loading: false,
  orgId: null,
  orgName: null,
  available: false,
  isAdmin: false,
  entitled: false,
};

export const useEngineAppsAccess: typeof Real.useEngineAppsAccess = () => DISABLED;
